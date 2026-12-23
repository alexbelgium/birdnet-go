// Package batgate is a cheap signal check run before the bat models. It skips a
// window when it holds no ultrasonic event at all, when its only events are
// broadband clicks (impulses that raise every ultrasonic sub-band at once, such
// as rain, crackle or electrical spikes) or sounds louder in the audible band
// than in the ultrasonic one (rain splashes, at low sensitivity only), or when every ultrasonic event in it
// repeats at the mains period (an interference pulse train locked to 50 or
// 60 Hz) with nothing left once that repeating pattern is removed. Anything else
// is passed to the models.
package batgate

import (
	"math"
	"slices"

	"github.com/tphakala/go-audio-dsp/stft"
)

// MinSourceRate is the minimum original capture rate accepted by the gate.
const MinSourceRate = 96000

const (
	bandLowHz  = 15000.0 // lowest bat call energy considered: noctules call down to ~17 kHz, and a faint one needs the margin
	bandHighHz = 90000.0 // upper edge of the main band, kept under the 96 kHz Nyquist of a 192 kHz source
	subBands   = 5       // the main band is cut into this many sub-bands judged separately, so a narrowband call is not diluted by the whole band, and noise in one sub-band does not hide calls in another

	// Above the main band, a source fast enough is also watched in sub-bands of
	// about upperBandHz up to upperHighHz, for the horseshoe bats calling above 100 kHz.
	// The upper band never takes part in the verdict on the main band: it can only
	// let through a window the main band would skip.
	upperBandHz = 15000.0
	upperHighHz = 150000.0

	// A frame is an event when a sub-band exceeds this many times its window
	// median, by sensitivity.
	eventFactorHigh   = 6.0  // ~8 dB
	eventFactorNormal = 8.0  // ~9 dB
	eventFactorLow    = 12.0 // ~11 dB

	minEventFrame = 3 // event frames needed (a 2 ms call spans about 3 frames)

	// An event frame is a broadband click, and does not count, when it is an
	// impulse spread evenly over the whole band: every sub-band at least
	// clickSpreadFactor times its window median (~3 dB), the strongest at most
	// clickPeakRatio times the weakest (~15 dB), and a bin-level spectral
	// flatness of at least clickMinFlatness. A bat call or click, even one
	// lasting a single frame, is confined to the sub-bands its sweep crosses;
	// one loud enough to leak into every sub-band still towers over the weakest,
	// and a call whose harmonics fill every sub-band is a few narrow peaks with
	// a low flatness. A call that overloads the recorder is clipped, and
	// clipping spreads it as flat as an impulse; but every clipped frame then
	// reaches the recorder's ceiling, the loudest level of its window, so a
	// frame whose waveform peak is at least clipPeakShare of the window peak
	// is never taken for a click. The share leaves room for the ripple the
	// resampler puts on a clipped plateau. So bat frames still count. And when
	// clicks leave fewer than minEventFrame events, the window still passes if
	// one of the events left is tonal (flatness under tonalMaxFlatness): a
	// lone bat click or very short call among rain or crackle reaches the
	// models (not at low sensitivity). The same holds in a quiet window, where a faint call may raise
	// only one or two frames over the noise: noise frames are never that tonal
	// (white noise stays above 0.25), the peak of a faint call is (0.08 to 0.14
	// for the weak Eptesicus recording of the ultrasonic package).
	clickSpreadFactor = 2.0
	clickPeakRatio    = 30.0
	clickMinFlatness  = 0.25
	flatnessFloor     = 1e-30   // added to each bin power so an all-zero bin does not send the log to -Inf
	clipPeakShare     = 0.85    // a frame peaking at this share of the window peak or more may be clipped, never a click
	tonalMaxFlatness  = 0.2     // an event frame this little flat is a few narrow peaks: a call, not noise
	minClickBandHz    = 50000.0 // the click test needs a band at least this wide; on a narrower band a single sweep can cross every sub-band

	// At low sensitivity a frame does not count either when its strongest
	// ultrasonic bin is weaker than its strongest audible one, between
	// audibleLowHz and audibleHighHz: a rain splash is loudest in the audible
	// band, a bat call is not. A call fainter than the audible sound around it is
	// lost too, so the other levels do without this test.
	audibleLowHz  = 3000.0
	audibleHighHz = 14000.0

	residualFactor = 3.0 // a residual event must also exceed this many times the template near its phase, so pulse-to-pulse level jitter is not taken for a call

	lockMinScore = 0.3 // share of the envelope variance a mains-period template must explain to call the window mains-locked

	periodSearchSpan  = 0.01   // the mains period is searched within +-1 % of nominal (grid drift)
	periodSearchSteps = 21     // coarse steps over the span (0.1 % apart)
	periodRefineSteps = 11     // fine steps around the best coarse period
	defaultMainsHz    = 50     // used for any mains setting other than 60
	altMainsHz        = 60     // the other supported mains frequency
	envFrameHz        = 1000   // frames are about 1/envFrameHz long
	minFrameSize      = 64     // smallest STFT frame
	minWindowFrames   = 8      // a window shorter than this many frames is not judged
	minBandWidthHz    = 5000.0 // a usable band must be at least this wide above bandLowHz
	nyquistMargin     = 0.95   // the band stops at this share of the Nyquist frequency
)

// Gate reasons, as logged.
const (
	ReasonSourceRateUnknown   = "source rate unknown"
	ReasonSourceRateTooLow    = "source rate below 96 kHz"
	ReasonAnalysisRateUnknown = "analysis rate unknown"
	ReasonNoUltrasonicBand    = "no ultrasonic band"
	ReasonWindowTooShort      = "window too short"
	ReasonSTFTUnavailable     = "stft unavailable"
	ReasonDigitalSilence      = "digital silence"
	ReasonNoEvent             = "no ultrasonic event"
	ReasonClicksOnly          = "broadband clicks only"
	ReasonAudibleOnly         = "audible noise only"
	ReasonTonalEvent          = "few events, one tonal"
	ReasonNotMainsLocked      = "events not mains-locked"
	ReasonUpperEvent          = "event above 90 kHz"
	ReasonEventOverMains      = "event over mains noise"
	ReasonMainsOnly           = "mains-locked noise only"
)

// Sensitivity is how easily a window reaches the models. Any value other than
// SensitivityHigh and SensitivityLow means SensitivityNormal.
type Sensitivity string

const (
	SensitivityHigh   Sensitivity = "high"   // keeps fainter calls, skips fewer windows
	SensitivityNormal Sensitivity = "normal" // the default
	SensitivityLow    Sensitivity = "low"    // skips more windows, rain splashes included, misses faint calls
)

// thresholds returns the event factor, whether a single tonal event frame is
// enough to pass a window with fewer than minEventFrame events, and whether
// frames louder in the audible band are ignored.
func (s Sensitivity) thresholds() (factor float64, tonalRescue, ignoreAudible bool) {
	switch s {
	case SensitivityHigh:
		return eventFactorHigh, true, false
	case SensitivityLow:
		return eventFactorLow, false, true
	default:
		return eventFactorNormal, true, false
	}
}

// Verdict is the gate's decision for one window.
type Verdict struct {
	Skip      bool    // true when the window should not be sent to the bat models
	Reason    string  // why, one of the Reason constants
	Events    int     // event frames in the envelope, broadband clicks included
	Clicks    int     // event frames that are broadband clicks, which do not count as events
	Audible   int     // other event frames louder in the audible band, which do not count either
	Residual  int     // event frames left after removing the mains-period template
	LockScore float64 // share of envelope variance explained by the mains-period template (0..1)
}

// Check judges one analysis window. samples are mono float32 in [-1, 1) at
// sampleRate; sourceRate is the capture rate before any resampling (0 when
// unknown); mainsHz is 60 for 60 Hz mains, anything else means 50 Hz;
// sensitivity sets the event threshold.
// A source below MinSourceRate holds no bat calls and is skipped. A window that
// cannot be judged, such as one of unknown source rate, passes.
func Check(samples []float32, sampleRate, sourceRate, mainsHz int, sensitivity Sensitivity) Verdict {
	pass := func(reason string) Verdict { return Verdict{Reason: reason} }

	if sourceRate <= 0 {
		return pass(ReasonSourceRateUnknown)
	}
	if sourceRate < MinSourceRate {
		return Verdict{Skip: true, Reason: ReasonSourceRateTooLow}
	}
	if sampleRate <= 0 {
		return pass(ReasonAnalysisRateUnknown)
	}
	usable := nyquistMargin * float64(min(sourceRate, sampleRate)) / 2
	high := min(bandHighHz, usable)
	if high <= bandLowHz+minBandWidthHz {
		return pass(ReasonNoUltrasonicBand)
	}
	if mainsHz != altMainsHz {
		mainsHz = defaultMainsHz
	}

	fr, reason := envelope(samples, sampleRate, high, min(upperHighHz, usable))
	if reason != "" {
		return pass(reason)
	}

	// Sub-band powers are already relative to their window median.
	env, hop := fr.env, fr.hop
	limit, tonalRescue, ignoreAudible := sensitivity.thresholds()
	var click []bool
	if high-bandLowHz >= minClickBandHz {
		// Marked from the lowest event factor whatever the sensitivity, so that a
		// faint impulse is not taken for an event of the upper band.
		click = markClicks(env, fr.floor, fr.flat, fr.clipped, eventFactorHigh)
	}
	isClick := func(f int) bool { return f < len(click) && click[f] }
	// ignored marks the frames that are no event: clicks and mostly audible sounds.
	ignored := make([]bool, len(env))
	for f := range ignored {
		ignored[f] = isClick(f) || (ignoreAudible && fr.ultra[f] < fr.audible[f])
	}
	hopSec := float64(hop) / float64(sampleRate)
	var v Verdict
	// skip ends the check with a skip, unless the upper band holds an event the
	// main band did not see. period is the mains period to discount, 0 for none.
	skip := func(reason string, period float64) Verdict {
		if n, _ := countResidualEvents(fr.upper, ignored, fr.flat, hopSec, period, limit); n >= minEventFrame {
			v.Reason = ReasonUpperEvent
			return v
		}
		v.Skip, v.Reason = true, reason
		return v
	}
	for f, x := range env {
		if x > limit {
			v.Events++
			switch {
			case isClick(f):
				v.Clicks++
			case ignored[f]:
				v.Audible++
			}
		}
	}
	if v.Events-v.Clicks-v.Audible < minEventFrame {
		for f, x := range env {
			if tonalRescue && x > limit && !ignored[f] && fr.flat[f] < tonalMaxFlatness {
				v.Reason = ReasonTonalEvent
				return v
			}
		}
		if v.Events < minEventFrame {
			return skip(ReasonNoEvent, 0)
		}
		if v.Audible > v.Clicks {
			return skip(ReasonAudibleOnly, 0)
		}
		return skip(ReasonClicksOnly, 0)
	}

	total := variance(env)
	if total <= 0 {
		v.Reason = ReasonNotMainsLocked
		return v
	}
	bestPeriod, bestScore := fitMainsPeriod(env, hopSec, mainsHz, total)
	v.LockScore = math.Min(1, math.Max(0, bestScore))
	if v.LockScore < lockMinScore {
		v.Reason = ReasonNotMainsLocked
		return v
	}

	// Residual: what the mains template does not explain, sub-band by sub-band,
	// so a pulse in one sub-band does not hide a call in another. As without
	// mains noise, a single tonal frame is enough unless the sensitivity is low.
	var tonal bool
	v.Residual, tonal = countResidualEvents(fr.bands, ignored, fr.flat, hopSec, bestPeriod, limit)
	if v.Residual >= minEventFrame || (tonalRescue && tonal) {
		v.Reason = ReasonEventOverMains
		return v
	}
	return skip(ReasonMainsOnly, bestPeriod)
}

// fitMainsPeriod folds the envelope on the mains period, takes the per-phase median
// as the template of the repeating interference, and returns the period that explains
// the largest share of the envelope variance total, with that share: a coarse search
// over the grid drift, then a fine one around the best coarse period.
func fitMainsPeriod(env []float64, hopSec float64, mainsHz int, total float64) (period, score float64) {
	nominal := 1 / float64(mainsHz)
	coarseStep := 2 * periodSearchSpan * nominal / float64(periodSearchSteps-1)
	score = -1
	try := func(p float64) {
		if s := foldedVariance(env, hopSec, p) / total; s > score {
			score, period = s, p
		}
	}
	for i := range periodSearchSteps {
		try(nominal*(1-periodSearchSpan) + coarseStep*float64(i))
	}
	center := period
	for i := range periodRefineSteps {
		try(center - coarseStep/2 + coarseStep*float64(i)/float64(periodRefineSteps-1))
	}
	return period, score
}

// frames is the per-frame view of one window that the gate judges, for ~1 ms
// frames with 50 % overlap.
type frames struct {
	bands   [][]float64 // power of each sub-band of the main band, scaled by its own window median
	upper   [][]float64 // the same for each sub-band above the main band, none for a source too slow
	env     []float64   // strongest sub-band of each frame, main band only like the fields below
	floor   []float64   // weakest sub-band of each frame
	flat    []float64   // spectral flatness over the whole band: geometric over arithmetic mean of the bin powers, 1 for a flat spectrum, near 0 for a few narrow peaks
	clipped []bool      // frames peaking near the window's loudest level: possibly clipped
	ultra   []float64   // strongest bin of each frame over the main and upper bands
	audible []float64   // strongest bin of each frame in the audible band
	hop     int         // STFT hop in samples
}

// envelope computes the frames of a window over the main band bandLowHz..high and
// the upper band bandHighHz..upperHigh, or returns a non-empty pass reason when the window cannot be judged.
func envelope(samples []float32, sampleRate int, high, upperHigh float64) (fr frames, reason string) {
	frameSize := nextPow2(sampleRate / envFrameHz)
	hop := frameSize / 2
	if len(samples) < frameSize*minWindowFrames {
		return frames{}, ReasonWindowTooShort
	}
	plan, err := stft.New(stft.Config{FrameSize: frameSize, HopSize: hop, Window: stft.HannSymmetric})
	if err != nil {
		return frames{}, ReasonSTFTUnavailable
	}
	binHz := float64(sampleRate) / float64(frameSize)
	lo, hi := int(bandLowHz/binHz), min(int(high/binHz), plan.NumBins()-1)
	numFrames := 1 + (len(samples)-frameSize)/hop
	bands := make([][]float64, subBands)
	for k := range bands {
		bands[k] = make([]float64, numFrames)
	}
	flat := make([]float64, numFrames)
	ultra := make([]float64, numFrames)
	audible := make([]float64, numFrames)
	audLo, audHi := int(audibleLowHz/binHz), int(audibleHighHz/binHz)
	ultraHi := max(hi, min(int(upperHigh/binHz), plan.NumBins()-1))
	peaks := make([]float32, numFrames)
	var windowPeak float32
	frame := make([]float32, frameSize)
	power := make([]float32, plan.NumBins())
	span := hi - lo + 1
	upper := make([][]float64, upperBandCount(upperHigh))
	upperWidth := (upperHigh - bandHighHz) / float64(max(1, len(upper)))
	for k := range upper {
		upper[k] = make([]float64, numFrames)
	}
	for f := range numFrames {
		copy(frame, samples[f*hop:f*hop+frameSize])
		for _, x := range frame {
			peaks[f] = max(peaks[f], abs32(x))
		}
		windowPeak = max(windowPeak, peaks[f])
		plan.PowerInto(power, frame, stft.NoPad)
		ultra[f] = float64(slices.Max(power[lo : ultraHi+1]))
		audible[f] = float64(slices.Max(power[audLo : audHi+1]))
		var logSum, sum float64
		for b := lo; b <= hi; b++ {
			x := float64(power[b]) + flatnessFloor
			logSum += math.Log(x)
			sum += x
		}
		flat[f] = math.Exp(logSum/float64(span)) / (sum / float64(span))
		for k := range bands {
			var s float64
			for b := lo + span*k/subBands; b < lo+span*(k+1)/subBands; b++ {
				s += float64(power[b])
			}
			bands[k][f] = s
		}
		for k := range upper {
			from := int((bandHighHz+float64(k)*upperWidth)/binHz) + 1
			to := min(int((bandHighHz+float64(k+1)*upperWidth)/binHz), plan.NumBins()-1)
			for b := from; b <= to; b++ {
				upper[k][f] += float64(power[b])
			}
		}
	}

	env := make([]float64, numFrames)
	floor := make([]float64, numFrames)
	for f := range floor {
		floor[f] = math.Inf(1)
	}
	for k := range bands {
		m := median(bands[k])
		if m <= 0 {
			return frames{}, ReasonDigitalSilence
		}
		for f, x := range bands[k] {
			x /= m
			bands[k][f] = x
			env[f] = max(env[f], x)
			floor[f] = min(floor[f], x)
		}
	}
	// An upper sub-band without any signal is left at zero: it holds no event and
	// does not prevent judging the window.
	for _, band := range upper {
		if m := median(band); m > 0 {
			for f := range band {
				band[f] /= m
			}
		} else {
			clear(band)
		}
	}
	clipped := make([]bool, numFrames)
	for f, p := range peaks {
		clipped[f] = p >= clipPeakShare*windowPeak
	}
	return frames{bands: bands, upper: upper, env: env, floor: floor, flat: flat, clipped: clipped, ultra: ultra, audible: audible, hop: hop}, ""
}

// upperBandCount is the number of equal sub-bands covering the upper band up to
// upperHigh: about upperBandHz each, so that none is a sliver whose few bins would
// make noise look like events. It is 0 when less than half a sub-band is left.
func upperBandCount(upperHigh float64) int {
	return max(0, int(math.Round((upperHigh-bandHighHz)/upperBandHz)))
}

func abs32(x float32) float32 {
	if x < 0 {
		return -x
	}
	return x
}

// markClicks reports, for each event frame above limit, whether it is a
// broadband click: every sub-band raised (floor), no sub-band towering over the
// rest (env against floor), a flat spectrum at bin level (flat), and a waveform
// that is not clipped.
func markClicks(env, floor, flat []float64, clipped []bool, limit float64) []bool {
	click := make([]bool, len(env))
	for f, x := range env {
		click[f] = x > limit && !clipped[f] &&
			floor[f] >= clickSpreadFactor &&
			x <= clickPeakRatio*floor[f] &&
			flat[f] >= clickMinFlatness
	}
	return click
}

// phaseCount is the number of phase bins of one period.
func phaseCount(hopSec, period float64) int {
	return max(4, int(math.Round(period/hopSec)))
}

// phaseOf returns the phase bin of frame f for the given period.
func phaseOf(f int, hopSec, period float64, n int) int {
	t := float64(f) * hopSec
	return int(math.Mod(t, period)/period*float64(n)) % n
}

// foldTemplate returns the per-phase median of env folded on period.
func foldTemplate(env []float64, hopSec, period float64) []float64 {
	n := phaseCount(hopSec, period)
	buckets := make([][]float64, n)
	for f, x := range env {
		ph := phaseOf(f, hopSec, period, n)
		buckets[ph] = append(buckets[ph], x)
	}
	tmpl := make([]float64, n)
	for i, b := range buckets {
		if len(b) > 0 {
			tmpl[i] = median(b)
		}
	}
	return tmpl
}

// foldedVariance is the variance of the folded template as seen by the frames,
// the part of the envelope variance the repeating pattern accounts for.
func foldedVariance(env []float64, hopSec, period float64) float64 {
	tmpl := foldTemplate(env, hopSec, period)
	n := len(tmpl)
	var s, ss float64
	for f := range env {
		x := tmpl[phaseOf(f, hopSec, period, n)]
		s += x
		ss += x * x
	}
	cnt := float64(len(env))
	m := s / cnt
	return ss/cnt - m*m
}

func variance(v []float64) float64 {
	if len(v) < 2 {
		return 0
	}
	var s float64
	for _, x := range v {
		s += x
	}
	m := s / float64(len(v))
	var ss float64
	for _, x := range v {
		ss += (x - m) * (x - m)
	}
	return ss / float64(len(v))
}

func median(v []float64) float64 {
	s := slices.Clone(v)
	slices.Sort(s)
	n := len(s)
	if n == 0 {
		return 0
	}
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}

func nextPow2(n int) int {
	p := minFrameSize
	for p < n {
		p <<= 1
	}
	return p
}

// countResidualEvents counts the non-click frames in which some sub-band is not
// explained by that sub-band's own mains-period template, and reports whether one
// of them is tonal (flat). Each frame is compared with the template's peak over its
// phase and the two next to it, so a pulse landing across a frame boundary is still
// explained. A period of 0 means no mains pattern: every event is then residual. A
// nil click mask means broadband classification was unavailable.
func countResidualEvents(bands [][]float64, click []bool, flat []float64, hopSec, period, limit float64) (count int, tonal bool) {
	residual := make(map[int]struct{})
	for _, band := range bands {
		var tmpl []float64
		if period > 0 {
			tmpl = foldTemplate(band, hopSec, period)
		}
		n := len(tmpl)
		for f, x := range band {
			if x <= limit || (f < len(click) && click[f]) {
				continue
			}
			ref := 0.0
			if n > 0 {
				ph := phaseOf(f, hopSec, period, n)
				ref = max(tmpl[(ph+n-1)%n], tmpl[ph], tmpl[(ph+1)%n])
			}
			if x-ref > limit && x > residualFactor*ref {
				residual[f] = struct{}{}
				tonal = tonal || flat[f] < tonalMaxFlatness
			}
		}
	}
	return len(residual), tonal
}
