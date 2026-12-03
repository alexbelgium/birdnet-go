package classifier

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	audioresampler "github.com/tphakala/go-audio-resampler"

	"github.com/tphakala/birdnet-go/internal/conf"
	"github.com/tphakala/birdnet-go/internal/datastore"
	"github.com/tphakala/birdnet-go/internal/inference"
	"github.com/tphakala/birdnet-go/internal/inference/onnx"
	"github.com/tphakala/birdnet-go/internal/logger"
)

// The BatSpot m03 call detector is the first stage of the published BatSpot
// pipeline: a binary noise/target ResNet18 that marks 20 ms windows holding a
// bat call before m09 names the species. It was trained with the stock
// ANIMAL-SPOT frontend at 192 kHz (m09 uses the 250 kHz fork), so it needs
// its own resampling and frequency crop.
const (
	batSpotDetectorFile        = "batspot_m03.onnx"
	batSpotDetectorSHA256      = "921642617587343d7872d4d96e984cdce6e27ac54fcececfcb4cdd193fd7d650"
	batSpotDetectorSizeBytes   = 44678924
	batSpotDetectorVersion     = "m03"
	batSpotDetectorSampleRate  = 192_000
	batSpotDetectorCallSamples = 3840 // 20 ms at 192 kHz
	// batSpotDetectorHopSamples is the 10 ms prediction hop of BatSpot's m03
	// config_predict.
	batSpotDetectorHopSamples = 1920
	batSpotDetectorMinHz      = 1_000
	batSpotDetectorMaxHz      = 95_000
	batSpotDetectorClasses    = 2
	batSpotDetectorTarget     = 1
	// batSpotDetectorThreshold is the target probability BatSpot's m03
	// config_predict uses to mark a window as a call.
	batSpotDetectorThreshold = 0.5
	// batSpotDetectorBatch rows are scored per ONNX call, loudest windows
	// first, so a clip with a clear call usually stops after one call.
	batSpotDetectorBatch = 4
	// batSpotDetectorThreads keeps the dry run to one core: it runs outside the
	// shared inference lock, beside the live models.
	batSpotDetectorThreads = 1
	// batSpotDryRunSlots bounds the clips waiting for the detector. A clip
	// arriving while every slot is busy is skipped and counted, never queued
	// without bound and never waited for.
	batSpotDryRunSlots = 2
	// batSpotDryRunRetry is how long the dry run waits before trying to load
	// a detector that failed to load, for example before it was installed.
	batSpotDryRunRetry = time.Minute
	// batSpotDryRunLogMessage is the message of every comparison record, so
	// the records can be filtered out of logs/classifier.log.
	batSpotDryRunLogMessage = "BatSpot cascade dry-run"
)

var batSpotDetectorFrontend = batSpotFrontendSpec{
	callSamples: batSpotDetectorCallSamples,
	frames:      1 + (batSpotDetectorCallSamples-batSpotFFTSize)/batSpotSTFTHop,
	firstBin:    batSpotFFTSize * batSpotDetectorMinHz / batSpotDetectorSampleRate,
	endBin:      (batSpotFFTSize*batSpotDetectorMaxHz + batSpotDetectorSampleRate - 1) / batSpotDetectorSampleRate,
}

// batSpotDetector runs m03 over a 192 kHz clip. It is not safe for
// concurrent use.
type batSpotDetector struct {
	model    batSpotRunner
	frontend *batSpotFrontend
	input    []float32
	logits   []float32
	order    []batSpotCandidate
}

// batSpotDetection is m03's verdict on one clip.
type batSpotDetection struct {
	// pass is true when a window reached batSpotDetectorThreshold.
	pass bool
	// maxProb is the highest target probability among the scanned windows.
	maxProb float32
	// bestStart is the 192 kHz sample offset of the maxProb window.
	bestStart int
	// scanned and total count the scored windows and the clip's windows.
	scanned, total int
}

func newBatSpotDetector(modelPath, runtimePath string) (*batSpotDetector, error) {
	frontend, err := newBatSpotFrontendFor(batSpotDetectorFrontend)
	if err != nil {
		return nil, err
	}
	if err := inference.InitONNXRuntime(runtimePath); err != nil {
		return nil, err
	}
	dims := []int64{1, int64(batSpotDetectorFrontend.frames), batSpotFrequencyBins}
	model, err := onnx.NewBatchedTensorModel(modelPath, batSpotInputName, batSpotOutputName, dims, batSpotDetectorClasses, batSpotDetectorThreads)
	if err != nil {
		return nil, err
	}
	return newBatSpotDetectorWith(model, frontend), nil
}

func newBatSpotDetectorWith(model batSpotRunner, frontend *batSpotFrontend) *batSpotDetector {
	return &batSpotDetector{
		model:    model,
		frontend: frontend,
		input:    make([]float32, batSpotDetectorBatch*frontend.spec.inputSize()),
		logits:   make([]float32, batSpotDetectorBatch*batSpotDetectorClasses),
	}
}

// detect scores the clip's 20 ms windows on BatSpot's 10 ms grid, loudest
// in-band window first, and stops at the first batch that holds a call. A clip
// without a call scores every window that is not digital silence, as
// BatSpot's detector does.
func (d *batSpotDetector) detect(ctx context.Context, pcm []float32) (batSpotDetection, error) {
	spec := d.frontend.spec
	result := batSpotDetection{bestStart: -1}
	if len(pcm) < spec.callSamples {
		return result, nil
	}
	result.total = 1 + (len(pcm)-spec.callSamples)/batSpotDetectorHopSamples
	d.order = d.order[:0]
	for i := range result.total {
		start := i * batSpotDetectorHopSamples
		// m03 scores an all-zero window as a call (P = 0.99), so digital
		// silence is never scored, as in the m09 gate.
		window := pcm[start:][:spec.callSamples]
		if slices.ContainsFunc(window, func(sample float32) bool { return sample != 0 }) {
			d.order = append(d.order, batSpotCandidate{start: start, power: d.frontend.bandPower(window)})
		}
	}
	slices.SortFunc(d.order, func(a, b batSpotCandidate) int {
		if order := cmp.Compare(b.power, a.power); order != 0 {
			return order
		}
		return cmp.Compare(a.start, b.start)
	})

	rowSize := spec.inputSize()
	for batch := range slices.Chunk(d.order, batSpotDetectorBatch) {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		for i, candidate := range batch {
			d.frontend.window(d.input[i*rowSize:][:rowSize], pcm[candidate.start:][:spec.callSamples])
		}
		logits := d.logits[:len(batch)*batSpotDetectorClasses]
		if err := d.model.Run(d.input[:len(batch)*rowSize], logits); err != nil {
			return result, err
		}
		if idx := firstNonFinite(logits); idx != noNonFiniteScore {
			return result, fmt.Errorf("BatSpot m03 returned a non-finite logit at %d of %d", idx, len(logits))
		}
		for i, candidate := range batch {
			row := logits[i*batSpotDetectorClasses:][:batSpotDetectorClasses]
			if p := batSpotTargetProbability(row); result.bestStart < 0 || p > result.maxProb {
				result.maxProb, result.bestStart = p, candidate.start
			}
		}
		result.scanned += len(batch)
		if result.maxProb >= batSpotDetectorThreshold {
			result.pass = true
			break
		}
	}
	return result, nil
}

// batSpotTargetProbability is the two-class softmax of the target column.
func batSpotTargetProbability(logits []float32) float32 {
	other := 1 - batSpotDetectorTarget
	return float32(1 / (1 + math.Exp(float64(logits[other]-logits[batSpotDetectorTarget]))))
}

func (d *batSpotDetector) close() error { return d.model.Close() }

// batSpotCascadeJob is one clip m09 reported at or above its threshold, with
// m09's verdict, waiting for the detector.
type batSpotCascadeJob struct {
	clip        []float32
	at          time.Time
	species     string
	confidence  float32
	threshold   float64
	gateWindows int
}

// batSpotCascadeDryRun compares the BatSpot m03 -> m09 cascade with the live
// gate -> m09 path. It only reads copies of clips m09 already scored and only
// writes log records: it never changes results, takes no inference lock and
// never makes Predict wait.
type batSpotCascadeDryRun struct {
	detectorPath string
	runtimePath  string
	clipSamples  int

	startOnce sync.Once
	started   atomic.Bool
	ctx       context.Context
	cancel    context.CancelFunc
	done      chan struct{}
	jobs      chan *batSpotCascadeJob
	free      chan *batSpotCascadeJob
	// skipped counts clips dropped because every slot was busy.
	skipped atomic.Int64

	// Owned by the worker goroutine.
	detector   *batSpotDetector
	loadErr    error
	loadTried  time.Time
	newDetect  func(modelPath, runtimePath string) (*batSpotDetector, error)
	resample   func(pcm []float32) ([]float32, error)
	logRecords func(job *batSpotCascadeJob, decision string, detection batSpotDetection, elapsed time.Duration, skipped int64)
}

// Values of the cascade_decision field.
const (
	batSpotCascadePass        = "pass"
	batSpotCascadeReject      = "reject"
	batSpotCascadeUnavailable = "unavailable" // m03 could not be loaded
	batSpotCascadeError       = "error"       // resampling or m03 failed
)

func newBatSpotCascadeDryRun(detectorPath, runtimePath string, clipSamples int) *batSpotCascadeDryRun {
	ctx, cancel := context.WithCancel(context.Background())
	return &batSpotCascadeDryRun{
		detectorPath: detectorPath,
		runtimePath:  runtimePath,
		clipSamples:  clipSamples,
		ctx:          ctx,
		cancel:       cancel,
		done:         make(chan struct{}),
		jobs:         make(chan *batSpotCascadeJob, batSpotDryRunSlots),
		free:         make(chan *batSpotCascadeJob, batSpotDryRunSlots),
		newDetect:    newBatSpotDetector,
		resample:     resampleForBatSpotDetector,
		logRecords:   logBatSpotCascadeRecord,
	}
}

// offer copies the clip for the worker, or counts it as skipped when every
// slot is busy. It never blocks: a job leaves free before it enters jobs, and
// both channels hold batSpotDryRunSlots jobs.
func (c *batSpotCascadeDryRun) offer(clip []float32, job *batSpotCascadeJob) {
	c.startOnce.Do(func() {
		for range batSpotDryRunSlots {
			c.free <- &batSpotCascadeJob{clip: make([]float32, c.clipSamples)}
		}
		c.started.Store(true)
		go c.run()
	})
	var slot *batSpotCascadeJob
	select {
	case slot = <-c.free:
	default:
		c.skipped.Add(1)
		return
	}
	buffer := slot.clip
	*slot = *job
	slot.clip = buffer[:copy(buffer, clip)]
	c.jobs <- slot
}

func (c *batSpotCascadeDryRun) run() {
	defer close(c.done)
	defer func() {
		if c.detector != nil {
			if err := c.detector.close(); err != nil {
				GetLogger().Warn("BatSpot cascade dry-run: closing m03 failed", logger.Error(err))
			}
		}
	}()
	for {
		select {
		case <-c.ctx.Done():
			return
		case job := <-c.jobs:
			// select picks at random among ready cases: never start a clip
			// after close.
			if c.ctx.Err() != nil {
				return
			}
			c.process(job)
			c.free <- job
		}
	}
}

func (c *batSpotCascadeDryRun) process(job *batSpotCascadeJob) {
	log := GetLogger()
	none := batSpotDetection{bestStart: -1}
	if c.detector == nil {
		if c.loadErr != nil && time.Since(c.loadTried) < batSpotDryRunRetry {
			c.logRecords(job, batSpotCascadeUnavailable, none, 0, c.skipped.Load())
			return
		}
		c.loadTried = time.Now()
		detector, err := c.newDetect(c.detectorPath, c.runtimePath)
		if err != nil {
			if c.loadErr == nil {
				// The load error names file paths, which can hold a user name,
				// so only its kind is logged.
				reason := "load failed"
				if _, statErr := os.Stat(c.detectorPath); os.IsNotExist(statErr) {
					reason = "not installed"
				}
				log.Warn("BatSpot cascade dry-run: m03 detector unavailable, retrying every minute",
					logger.String("file", batSpotDetectorFile), logger.String("reason", reason))
			}
			c.loadErr = err
			c.logRecords(job, batSpotCascadeUnavailable, none, 0, c.skipped.Load())
			return
		}
		c.detector, c.loadErr = detector, nil
	}
	start := time.Now()
	pcm, err := c.resample(job.clip)
	if err != nil {
		log.Warn("BatSpot cascade dry-run: resampling failed", logger.Error(err))
		c.logRecords(job, batSpotCascadeError, none, time.Since(start), c.skipped.Load())
		return
	}
	detection, err := c.detector.detect(c.ctx, pcm)
	if err != nil {
		if c.ctx.Err() == nil {
			log.Warn("BatSpot cascade dry-run: m03 failed", logger.Error(err))
			c.logRecords(job, batSpotCascadeError, none, time.Since(start), c.skipped.Load())
		}
		return
	}
	decision := batSpotCascadeReject
	if detection.pass {
		decision = batSpotCascadePass
	}
	c.logRecords(job, decision, detection, time.Since(start), c.skipped.Load())
}

// close stops the worker, abandoning a clip in progress, and releases m03.
// It is safe to call more than once; every call returns after the worker has
// stopped.
func (c *batSpotCascadeDryRun) close() {
	c.cancel()
	if c.started.Load() {
		<-c.done
	}
}

func resampleForBatSpotDetector(pcm []float32) ([]float32, error) {
	return audioresampler.ResampleMonoFloat32(pcm, batSpotSampleRate, batSpotDetectorSampleRate, audioresampler.QualityHigh)
}

// logBatSpotCascadeRecord writes one comparison record. Every clip it
// describes reached the global BatSpot threshold in m09 (per-species threshold
// overrides are not applied). The cascade decision is clip-level, as in
// BatSpot: m03 passes the clip when any window holds a call, which need not be
// a window the gate gave m09.
func logBatSpotCascadeRecord(job *batSpotCascadeJob, decision string, detection batSpotDetection, elapsed time.Duration, skipped int64) {
	const msPerSecond = 1000
	bestWindowMS := -1.0
	if detection.bestStart >= 0 {
		bestWindowMS = float64(detection.bestStart) * msPerSecond / batSpotDetectorSampleRate
	}
	GetLogger().Info(batSpotDryRunLogMessage,
		logger.Time("clip_scored_at", job.at),
		logger.String("cascade_decision", decision),
		logger.String("m09_species", job.species),
		logger.Float32("m09_confidence", job.confidence),
		logger.Float64("m09_threshold", job.threshold),
		logger.Int("gate_windows", job.gateWindows),
		logger.Float32("m03_max_probability", detection.maxProb),
		logger.Float64("m03_threshold", batSpotDetectorThreshold),
		logger.Float64("m03_best_window_ms", bestWindowMS),
		logger.Int("m03_windows_scanned", detection.scanned),
		logger.Int("m03_windows_total", detection.total),
		logger.Duration("m03_elapsed", elapsed),
		logger.Int64("skipped_busy_total", skipped),
		logger.String("m03_version", batSpotDetectorVersion))
}

// maybeOfferCascadeDryRun hands a clip whose top m09 score reaches the
// BatSpot threshold to the dry run when it is switched on. The settings are
// read per clip, so the switch takes effect without a reload.
func (b *batSpot) maybeOfferCascadeDryRun(pcm []float32, results []datastore.Results, gateWindows int) {
	if b.cascade == nil || b.settings == nil || len(results) == 0 {
		return
	}
	settings := b.settings()
	if settings == nil || !settings.BatSpot.CascadeDryRun {
		return
	}
	top := results[0]
	if float64(top.Confidence) < settings.BatSpot.Threshold {
		return
	}
	b.cascade.offer(pcm, &batSpotCascadeJob{
		at:          time.Now(),
		species:     top.Species,
		confidence:  top.Confidence,
		threshold:   settings.BatSpot.Threshold,
		gateWindows: gateWindows,
	})
}

// settingsSource returns the live settings; conf.Setting in production.
type settingsSource func() *conf.Settings
