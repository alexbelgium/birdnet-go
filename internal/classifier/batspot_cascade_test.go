package classifier

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tphakala/birdnet-go/internal/conf"
)

var batSpotDetectorFixtures = []string{"m03_bat_peak", "m03_sweep40k", "m03_silence"}

func TestBatSpotDetectorFrontendSpec(t *testing.T) {
	t.Parallel()
	// The stock ANIMAL-SPOT frontend at 192 kHz: 29 frames, FFT bins 1 to 126.
	assert.Equal(t, 29, batSpotDetectorFrontend.frames)
	assert.Equal(t, 1, batSpotDetectorFrontend.firstBin)
	assert.Equal(t, 127, batSpotDetectorFrontend.endBin)
	// m09 keeps its own crop.
	assert.Equal(t, batSpotFrames, batSpotClassifierFrontend.frames)
	assert.Equal(t, 10, batSpotClassifierFrontend.firstBin)
	assert.Equal(t, 128, batSpotClassifierFrontend.endBin)
}

func TestBatSpotDetectorFrontendParity(t *testing.T) {
	t.Parallel()
	for _, name := range batSpotDetectorFixtures {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, err := newBatSpotFrontendFor(batSpotDetectorFrontend)
			require.NoError(t, err)
			pcm := readBatSpotFloat32(t, name+".pcm.f32", batSpotDetectorCallSamples)
			expected := readBatSpotFloat32(t, name+".input.f32", batSpotDetectorFrontend.inputSize())
			got := make([]float32, batSpotDetectorFrontend.inputSize())
			f.window(got, pcm)
			tolerance := 1e-5
			if name == "m03_sweep40k" {
				// As for m09: float32 FFT rounding near the dB floor.
				tolerance = 1e-3
			}
			require.InDeltaSlice(t, expected, got, tolerance)
		})
	}
}

// batSpotDetectorTestRunner reports a call in every row whose input is not
// all zeros when call is true.
type batSpotDetectorTestRunner struct {
	call    bool
	batches []int
}

func (r *batSpotDetectorTestRunner) Run(input, output []float32) error {
	rows := len(input) / batSpotDetectorFrontend.inputSize()
	r.batches = append(r.batches, rows)
	for i := range rows {
		logit := float32(-5)
		if r.call {
			logit = 5
		}
		output[i*batSpotDetectorClasses+batSpotDetectorTarget] = logit
		output[i*batSpotDetectorClasses+1-batSpotDetectorTarget] = 0
	}
	return nil
}
func (r *batSpotDetectorTestRunner) Close() error { return nil }

func newTestBatSpotDetector(t *testing.T, runner *batSpotDetectorTestRunner) *batSpotDetector {
	t.Helper()
	frontend, err := newBatSpotFrontendFor(batSpotDetectorFrontend)
	require.NoError(t, err)
	return newBatSpotDetectorWith(runner, frontend)
}

func TestBatSpotDetectorDetect(t *testing.T) {
	t.Parallel()
	const clipSamples = 193_920 // 1.01 s at 192 kHz
	const windows = 1 + (clipSamples-batSpotDetectorCallSamples)/batSpotDetectorHopSamples
	pcm := make([]float32, clipSamples)
	const pulseAt, amplitude = 50_000, 0.3
	pcm[pulseAt] = amplitude

	t.Run("call stops after the first batch, at the loudest window", func(t *testing.T) {
		t.Parallel()
		runner := &batSpotDetectorTestRunner{call: true}
		got, err := newTestBatSpotDetector(t, runner).detect(t.Context(), pcm)
		require.NoError(t, err)
		assert.True(t, got.pass)
		assert.Equal(t, windows, got.total)
		assert.Equal(t, []int{2}, runner.batches, "one batch: only the two windows holding the pulse have power")
		assert.LessOrEqual(t, got.bestStart, pulseAt)
		assert.Greater(t, got.bestStart+batSpotDetectorCallSamples, pulseAt)
	})

	t.Run("no call scores every non-silent window", func(t *testing.T) {
		t.Parallel()
		noisy := make([]float32, clipSamples)
		for i := range noisy {
			noisy[i] = float32(i%7) * 1e-3
		}
		runner := &batSpotDetectorTestRunner{}
		got, err := newTestBatSpotDetector(t, runner).detect(t.Context(), noisy)
		require.NoError(t, err)
		assert.False(t, got.pass)
		assert.Equal(t, windows, got.scanned)
		assert.Less(t, got.maxProb, float32(batSpotDetectorThreshold))
	})

	t.Run("digital silence is never scored", func(t *testing.T) {
		t.Parallel()
		runner := &batSpotDetectorTestRunner{call: true}
		got, err := newTestBatSpotDetector(t, runner).detect(t.Context(), make([]float32, clipSamples))
		require.NoError(t, err)
		assert.False(t, got.pass)
		assert.Zero(t, got.scanned)
		assert.Empty(t, runner.batches)
	})

	t.Run("a cancelled context stops the scan", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err := newTestBatSpotDetector(t, &batSpotDetectorTestRunner{}).detect(ctx, pcm)
		require.ErrorIs(t, err, context.Canceled)
	})
}

// newTestBatSpotWithCascade builds m09 with the test runner and a dry run
// whose detector, resampler and log writer are stubs.
func newTestBatSpotWithCascade(t *testing.T, settings *conf.Settings, record func(*batSpotCascadeJob, batSpotDetection)) (*batSpot, *batSpotTestRunner) {
	t.Helper()
	species, err := parseBatSpotLabels(readBatSpotFixture(t, "batspot_labels.txt"))
	require.NoError(t, err)
	frontend, err := newBatSpotFrontend()
	require.NoError(t, err)
	runner := &batSpotTestRunner{}
	model := &batSpot{
		model:    runner,
		frontend: frontend,
		species:  species,
		input:    make([]float32, batSpotMaxCalls*batSpotInputSize),
		logits:   make([]float32, batSpotMaxCalls*batSpotClassCount),
		settings: func() *conf.Settings { return settings },
	}
	cascade := newBatSpotCascadeDryRun("unused", "", model.Spec().ClipSampleCount())
	// Built on the test goroutine: the worker must not call require.
	detector := newTestBatSpotDetector(t, &batSpotDetectorTestRunner{call: true})
	cascade.newDetect = func(string, string) (*batSpotDetector, error) { return detector, nil }
	cascade.resample = func(pcm []float32) ([]float32, error) { return pcm[:193_920], nil }
	cascade.logRecords = func(job *batSpotCascadeJob, _ string, detection batSpotDetection, _ time.Duration, _ int64) {
		record(job, detection)
	}
	model.cascade = cascade
	return model, runner
}

func batSpotCallClip(model *batSpot) []float32 {
	pcm := make([]float32, model.Spec().ClipSampleCount())
	const pulseSpacing, amplitude = 4 * batSpotCallSamples, 0.25
	for i := batSpotHopSamples / 2; i < len(pcm); i += pulseSpacing {
		pcm[i] = amplitude
	}
	return pcm
}

func TestBatSpotCascadeDryRun_DoesNotChangeResults(t *testing.T) {
	t.Parallel()
	settings := &conf.Settings{}
	settings.BatSpot.Threshold = 0.5

	var (
		mu      sync.Mutex
		records []batSpotCascadeJob
		got     = make(chan batSpotDetection, 1)
	)
	model, _ := newTestBatSpotWithCascade(t, settings, func(job *batSpotCascadeJob, detection batSpotDetection) {
		mu.Lock()
		records = append(records, *job)
		mu.Unlock()
		got <- detection
	})
	pcm := batSpotCallClip(model)

	off, err := model.Predict(t.Context(), [][]float32{pcm})
	require.NoError(t, err)
	require.NotEmpty(t, off)
	require.GreaterOrEqual(t, float64(off[0].Confidence), settings.BatSpot.Threshold)
	assert.False(t, model.cascade.started.Load(), "off by default: no worker, no buffers")

	// Hot reload: the next clip sees the switch.
	settings.BatSpot.CascadeDryRun = true
	on, err := model.Predict(t.Context(), [][]float32{pcm})
	require.NoError(t, err)
	assert.Equal(t, off, on, "the dry run never changes m09 results")

	select {
	case detection := <-got:
		assert.True(t, detection.pass)
	case <-time.After(10 * time.Second):
		require.FailNow(t, "no dry-run record")
	}
	mu.Lock()
	require.Len(t, records, 1)
	assert.Equal(t, on[0].Species, records[0].species)
	assert.InDelta(t, on[0].Confidence, records[0].confidence, 0)
	assert.Equal(t, batSpotMaxCalls, records[0].gateWindows)
	mu.Unlock()

	// A top score below the threshold is not handed to the dry run.
	settings.BatSpot.Threshold = 1.01
	_, err = model.Predict(t.Context(), [][]float32{pcm})
	require.NoError(t, err)
	require.NoError(t, model.Close())
	mu.Lock()
	assert.Len(t, records, 1)
	mu.Unlock()
}

func TestBatSpotCascadeDryRun_OfferNeverBlocks(t *testing.T) {
	t.Parallel()
	cascade := newBatSpotCascadeDryRun("unused", "", batSpotClipSamples)
	release := make(chan struct{})
	detector := newTestBatSpotDetector(t, &batSpotDetectorTestRunner{})
	cascade.newDetect = func(string, string) (*batSpotDetector, error) {
		<-release // hold the worker on its first clip
		return detector, nil
	}
	cascade.resample = func(pcm []float32) ([]float32, error) { return pcm[:193_920], nil }
	cascade.logRecords = func(*batSpotCascadeJob, string, batSpotDetection, time.Duration, int64) {}

	clip := make([]float32, batSpotClipSamples)
	const offers = 10
	done := make(chan struct{})
	go func() {
		for range offers {
			cascade.offer(clip, &batSpotCascadeJob{})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		require.FailNow(t, "offer blocked while the worker was busy")
	}
	// One clip in the worker and at most one waiting; the rest are skipped.
	assert.GreaterOrEqual(t, cascade.skipped.Load(), int64(offers-batSpotDryRunSlots))
	close(release)
	cascade.close()
}

func TestBatSpotCascadeDryRun_MissingDetector(t *testing.T) {
	t.Parallel()
	cascade := newBatSpotCascadeDryRun("missing.onnx", "", batSpotClipSamples)
	loads := 0
	cascade.newDetect = func(string, string) (*batSpotDetector, error) {
		loads++
		return nil, assert.AnError
	}
	var decisions []string
	cascade.logRecords = func(_ *batSpotCascadeJob, decision string, _ batSpotDetection, _ time.Duration, _ int64) {
		decisions = append(decisions, decision)
	}
	job := &batSpotCascadeJob{clip: make([]float32, batSpotClipSamples)}
	cascade.process(job)
	cascade.process(job)
	assert.Equal(t, 1, loads, "a failed load is retried only after batSpotDryRunRetry")
	// Every admitted clip still gets a record, so none silently disappears.
	assert.Equal(t, []string{batSpotCascadeUnavailable, batSpotCascadeUnavailable}, decisions)
	cascade.close()
}
