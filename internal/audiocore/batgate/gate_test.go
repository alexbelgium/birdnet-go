package batgate

import (
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	dsppcm "github.com/tphakala/go-audio-dsp/pcm"

	"github.com/tphakala/birdnet-go/internal/audiocore/resample"
)

const (
	testRate       = 256000 // the Bat model's rate
	testSourceRate = 192000 // a 192 kHz capture, band 15-90 kHz
	testWindow     = 144000 // one Bat window, 0.5625 s
)

// noiseWindow returns a window of faint white noise, so every sub-band has a
// non-zero median like a real recording.
func noiseWindow(t *testing.T) []float32 {
	t.Helper()
	r := rand.New(rand.NewPCG(1, 2))
	s := make([]float32, testWindow)
	for i := range s {
		s[i] = float32(0.001 * r.NormFloat64())
	}
	return s
}

// addSweep adds a Hann-shaped linear FM sweep from f0 to f1 Hz lasting dur
// seconds at sample start: a bat call, or a single-frame bat click when short.
func addSweep(s []float32, start int, dur, f0, f1, amp float64) {
	n := int(dur * testRate)
	phase := 0.0
	for i := range n {
		frac := float64(i) / float64(n)
		f := f0 + (f1-f0)*frac
		phase += 2 * math.Pi * f / testRate
		w := 0.5 - 0.5*math.Cos(2*math.Pi*frac)
		s[start+i] += float32(amp * w * math.Sin(phase))
	}
}

// addHarmonicCall adds a constant-frequency call of dur seconds at f0 with
// harmonics at 2*f0, 3*f0, ... up to count, each at rel times the previous
// amplitude: a low call whose harmonic stack reaches every sub-band.
func addHarmonicCall(s []float32, rate, start int, dur, f0 float64, count int, amp, rel float64) {
	n := int(dur * float64(rate))
	for h := 1; h <= count; h++ {
		f := f0 * float64(h)
		for i := range n {
			w := 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(n))
			s[start+i] += float32(amp * w * math.Sin(2*math.Pi*f*float64(i)/float64(rate)))
		}
		amp *= rel
	}
}

// clip hard-limits the window to +-level, as an overloaded recorder does.
func clip(s []float32, level float32) {
	for i, x := range s {
		s[i] = max(-level, min(level, x))
	}
}

// addImpulse adds a one-sample spike: a broadband click.
func addImpulse(s []float32, at int, amp float64) {
	s[at] += float32(amp)
}

// addClicks adds count broadband impulses at irregular times with levels
// spread from 0.05 to 0.4 and one at 0.5, as rain or crackle gives: impulses
// of many levels, few of them near the loudest.
func addClicks(s []float32, count int) {
	for i, at := range irregular(count) {
		amp := 0.05 + 0.35*float64((i*7)%count)/float64(count)
		if i == count/2 {
			amp = 0.5
		}
		addImpulse(s, at, amp)
	}
}

// irregular returns count sample positions spread over the window without a
// fixed period, so they are not taken for a mains-locked pulse train.
func irregular(count int) []int {
	pos := make([]int, count)
	for i := range pos {
		pos[i] = 2000 + i*(testWindow-4000)/count + (i*i*373)%1500
	}
	return pos
}

func TestCheck_NoiseOnlyIsSkipped(t *testing.T) {
	t.Parallel()
	v := Check(noiseWindow(t), testRate, testSourceRate, 50, SensitivityNormal)
	assert.True(t, v.Skip)
	assert.Equal(t, ReasonNoEvent, v.Reason)
}

func TestCheck_BroadbandClicksOnlyAreSkipped(t *testing.T) {
	t.Parallel()
	s := noiseWindow(t)
	addClicks(s, 20)
	v := Check(s, testRate, testSourceRate, 50, SensitivityNormal)
	assert.True(t, v.Skip, "a window of broadband impulses must be skipped: %+v", v)
	assert.Equal(t, ReasonClicksOnly, v.Reason)
	assert.GreaterOrEqual(t, v.Events, minEventFrame)
	assert.Less(t, v.Events-v.Clicks, minEventFrame)
}

func TestCheck_BatCallsPass(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		dur, f0, f1 float64
		amp         float64
		calls       int
		clipAt      float32 // 0: no clipping
	}{
		// A single-frame click, under 1 ms, confined to a few kHz around 45 kHz.
		{name: "single-frame narrowband clicks", dur: 0.0008, f0: 46000, f1: 44000, amp: 0.3, calls: 3},
		// A pipistrelle-like FM-QCF call, 5 ms from 75 to 45 kHz.
		{name: "pipistrelle calls", dur: 0.005, f0: 75000, f1: 45000, amp: 0.3, calls: 4},
		// A loud, steep Myotis-like sweep, 3 ms from 110 to 25 kHz.
		{name: "loud steep myotis sweeps", dur: 0.003, f0: 110000, f1: 25000, amp: 0.9, calls: 4},
		// The same sweeps from an overloaded recorder, hard-clipped at 0.1.
		{name: "clipped myotis sweeps", dur: 0.003, f0: 110000, f1: 25000, amp: 0.9, calls: 4, clipAt: 0.1},
		// Very short clipped sweeps, 0.18 ms, each a single frame.
		{name: "clipped 0.18 ms sweeps", dur: 0.00018, f0: 90000, f1: 30000, amp: 0.9, calls: 3, clipAt: 0.05},
		// Feeding-buzz calls, short and loud.
		{name: "feeding buzz", dur: 0.0007, f0: 60000, f1: 30000, amp: 0.8, calls: 6},
		// A low noctule call, 8 ms from 30 to 18 kHz.
		{name: "noctule calls", dur: 0.008, f0: 30000, f1: 18000, amp: 0.3, calls: 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := noiseWindow(t)
			for _, at := range irregular(tc.calls) {
				addSweep(s, at, tc.dur, tc.f0, tc.f1, tc.amp)
			}
			if tc.clipAt > 0 {
				clip(s, tc.clipAt)
			}
			v := Check(s, testRate, testSourceRate, 50, SensitivityNormal)
			assert.False(t, v.Skip, "bat calls must reach the models: %+v", v)
			assert.Equal(t, 0, v.Clicks, "no bat call frame may be taken for a broadband click: %+v", v)
		})
	}
}

func TestCheck_HarmonicStackPasses(t *testing.T) {
	t.Parallel()
	// A 17.5 kHz call with harmonics up to 87.5 kHz, each 3 dB under the
	// previous one, puts energy in every sub-band; it is still a bat call.
	for _, m := range []struct{ rate, window int }{{testRate, testWindow}, {384000, 393472}} {
		s := make([]float32, m.window)
		copy(s, noiseWindow(t))
		for i := testWindow; i < m.window; i++ {
			s[i] = s[i-testWindow]
		}
		for c := range 3 {
			addHarmonicCall(s, m.rate, 2000+c*m.window/3, 0.004, 17500, 5, 0.3, 0.7)
		}
		v := Check(s, m.rate, testSourceRate, 50, SensitivityNormal)
		assert.False(t, v.Skip, "harmonic calls must reach the models at %d Hz: %+v", m.rate, v)
		assert.Equal(t, 0, v.Clicks, "rate %d: %+v", m.rate, v)
	}
}

func TestCheck_LoneShortBatClickAmongClicksPasses(t *testing.T) {
	t.Parallel()
	// Rain-like impulses alone are skipped as clicks. A louder audible thump
	// (10 ms at 500 Hz) sets the window peak, so no impulse is protected as
	// possibly clipped and none counts as an event.
	s := noiseWindow(t)
	addClicks(s, 30)
	for i := range 2560 {
		s[120000+i] += float32(0.9 * math.Sin(2*math.Pi*500*float64(i)/testRate))
	}
	v := Check(s, testRate, testSourceRate, 50, SensitivityNormal)
	assert.True(t, v.Skip, "%+v", v)
	assert.Equal(t, ReasonClicksOnly, v.Reason)
	assert.Equal(t, v.Events, v.Clicks, "%+v", v)

	// One 0.18 ms bat click among them, one or two frames, leaves fewer than
	// minEventFrame events once the impulses are set aside; it is tonal, so
	// the window still reaches the models.
	addSweep(s, 70001, 0.00018, 46000, 44000, 0.3)
	v = Check(s, testRate, testSourceRate, 50, SensitivityNormal)
	assert.False(t, v.Skip, "a lone bat click among clicks must reach the models: %+v", v)
	assert.Equal(t, ReasonTonalEvent, v.Reason)
}

func TestCheck_SingleFrameBatClicksAmongBroadbandClicksPass(t *testing.T) {
	t.Parallel()
	s := noiseWindow(t)
	addClicks(s, 20)
	// Three single-frame bat clicks between the impulses still make the window:
	// the impulses are set aside, the bat clicks are not.
	for _, at := range []int{9000, 61000, 117000} {
		addSweep(s, at, 0.0008, 46000, 44000, 0.3)
	}
	v := Check(s, testRate, testSourceRate, 50, SensitivityNormal)
	assert.False(t, v.Skip, "bat clicks mixed with broadband clicks must reach the models: %+v", v)
	assert.Positive(t, v.Clicks)
}

func TestCheck_NarrowBandKeepsClicksAsEvents(t *testing.T) {
	t.Parallel()
	// A 96 kHz capture leaves a 15-45.6 kHz band, too narrow to tell a click
	// from a sweep, so the click test is off and impulses still count.
	s := noiseWindow(t)
	addClicks(s, 20)
	v := Check(s, testRate, 96000, 50, SensitivityNormal)
	assert.Equal(t, 0, v.Clicks)
	assert.GreaterOrEqual(t, v.Events, minEventFrame)
	assert.False(t, v.Skip, "%+v", v)
}

func TestCheck_ClippedShortCallsPassAfterResampling(t *testing.T) {
	t.Parallel()
	// Three 0.3 ms sweeps from 95 to 25 kHz, captured at 192 kHz by a recorder
	// overloaded 18 times over (clipped at 0.05 of a 0.9 call), then resampled
	// to each bat model's rate as the live path does. Clipping makes each call
	// as flat as an impulse; the calls must still reach the models.
	const src = 192000
	r := rand.New(rand.NewPCG(3, 4))
	in := make([]float64, src*3/4)
	for i := range in {
		in[i] = 0.001 * r.NormFloat64()
	}
	for c := range 3 {
		start, n := 10000+c*13440, 57 // 0.3 ms at 192 kHz
		phase := 0.0
		for i := range n {
			frac := float64(i) / float64(n)
			phase += 2 * math.Pi * (95000 - 70000*frac) / src
			in[start+i] += 0.9 * (0.5 - 0.5*math.Cos(2*math.Pi*frac)) * math.Sin(phase)
		}
	}
	pcm := make([]byte, 2*len(in))
	for i, x := range in {
		v := int16(max(-0.05, min(0.05, x)) * 16384)
		pcm[2*i], pcm[2*i+1] = byte(v), byte(uint16(v)>>8) //nolint:gosec // G115: little-endian split of a test sample
	}
	for _, rate := range []int{256000, 384000} {
		rs, err := resample.NewResampler(src, rate)
		require.NoError(t, err)
		out, err := rs.ResampleInto(pcm)
		require.NoError(t, err)
		require.NoError(t, rs.Close())
		s := make([]float32, len(out)/2)
		_, err = dsppcm.BytesToFloat32(s, out)
		require.NoError(t, err)
		v := Check(s, rate, src, 50, SensitivityNormal)
		assert.False(t, v.Skip, "clipped calls must reach the models at %d Hz: %+v", rate, v)
		assert.GreaterOrEqual(t, v.Events-v.Clicks, minEventFrame, "at %d Hz: %+v", rate, v)
	}
}

func TestCheck_SourceRate(t *testing.T) {
	t.Parallel()
	assert.Equal(t, Verdict{Reason: ReasonSourceRateUnknown}, Check(noiseWindow(t), testRate, 0, 50, SensitivityNormal),
		"a window of unknown source rate passes")
	for _, rate := range []int{48000, 95999} {
		assert.Equal(t, Verdict{Skip: true, Reason: ReasonSourceRateTooLow}, Check(nil, testRate, rate, 50, SensitivityNormal), "source rate %d", rate)
	}
	for _, rate := range []int{96000, 192000} {
		v := Check(noiseWindow(t), testRate, rate, 50, SensitivityNormal)
		assert.NotEqual(t, ReasonSourceRateTooLow, v.Reason)
	}
}

func TestCountResidualEvents_ExcludesBroadbandClicks(t *testing.T) {
	t.Parallel()
	// Four 8-frame periods of a pulse at phase 0, plus three unexplained frames.
	band := make([]float64, 32)
	for i := range band {
		band[i] = 1
		if i%8 == 0 {
			band[i] = 10
		}
	}
	click := make([]bool, len(band))
	for _, f := range []int{3, 4, 5} {
		band[f], click[f] = 20, true
	}
	flat := make([]float64, len(band))
	for i := range flat {
		flat[i] = 1
	}
	bands := [][]float64{band}
	const hopSec, period = 1.0 / 1024, 8.0 / 1024 // exact in binary, so phases do not round
	check := func(click []bool, want int, wantTonal bool) {
		t.Helper()
		got, tonal := countResidualEvents(bands, click, flat, hopSec, period, eventFactorNormal)
		assert.Equal(t, want, got)
		assert.Equal(t, wantTonal, tonal)
	}
	check(click, 0, false)
	check(nil, minEventFrame, false)
	click[3] = false
	check(click, 1, false)
	flat[3] = 0.1
	check(click, 1, true)
}

// addMainsPulses adds a 5 ms 25 kHz interference pulse every period of hz, with
// the pulse level varying by +-20 %.
func addMainsPulses(s []float32, hz float64) {
	for p := 0; ; p++ {
		at := 100 + int(float64(p)*testRate/hz)
		if at+testRate/200 > len(s) {
			return
		}
		addSweep(s, at, 0.005, 25500, 24500, 0.3*(0.8+0.1*float64(p*7%5)))
	}
}

func TestCheck_MainsPulses(t *testing.T) {
	t.Parallel()
	for _, hz := range []float64{49.97, 50, 50.08, 60.03} {
		s := noiseWindow(t)
		addMainsPulses(s, hz)
		v := Check(s, testRate, testSourceRate, int(math.Round(hz)), SensitivityNormal)
		assert.True(t, v.Skip, "pulses locked to %g Hz are interference: %+v", hz, v)
		assert.Equal(t, ReasonMainsOnly, v.Reason)

		// Weaker calls hidden in time under two pulses, but in other sub-bands.
		for _, p := range []int{5, 14} {
			addSweep(s, 100+int(float64(p)*testRate/hz), 0.004, 59000, 43000, 0.05)
		}
		v = Check(s, testRate, testSourceRate, int(math.Round(hz)), SensitivityNormal)
		assert.False(t, v.Skip, "calls under %g Hz pulses must reach the models: %+v", hz, v)
		assert.Equal(t, ReasonEventOverMains, v.Reason)
	}
}

func TestCheck_HorseshoeCallsNeedAFastSource(t *testing.T) {
	t.Parallel()
	// Lesser horseshoe calls around 110 kHz: seen when the source can record them.
	s := noiseWindow(t)
	for _, at := range irregular(3) {
		addSweep(s, at, 0.02, 110500, 109500, 0.1)
	}
	assert.False(t, Check(s, testRate, 256000, 50, SensitivityNormal).Skip)
	assert.False(t, Check(s, testRate, 384000, 50, SensitivityNormal).Skip)
	assert.True(t, Check(s, testRate, testSourceRate, 50, SensitivityNormal).Skip, "above the Nyquist of a 192 kHz source")
}

// TestCheck_UpperBandReachesTheTop pins that the upper band is watched up to its
// edge at the 250 kHz rate of BatSpot, where it is not a whole number of sub-bands.
func TestCheck_UpperBandReachesTheTop(t *testing.T) {
	t.Parallel()
	const rate = 250000
	for _, hz := range []float64{95000, 104000, 110000, 117000} {
		s := noiseWindow(t)
		// addSweep writes at testRate; the window is read at rate.
		f := hz * testRate / rate
		addSweep(s, 70000, 0.02, f, f, 0.1)
		v := Check(s, rate, 384000, 50, SensitivityNormal)
		assert.False(t, v.Skip, "%g Hz: %+v", hz, v)
		assert.Equal(t, ReasonUpperEvent, v.Reason, "%g Hz", hz)
	}
	for seed := range uint64(10) {
		r := rand.New(rand.NewPCG(seed, 11))
		s := make([]float32, testWindow)
		for i := range s {
			s[i] = float32(0.001 * r.NormFloat64())
		}
		v := Check(s, rate, 384000, 50, SensitivityNormal)
		assert.True(t, v.Skip, "noise, seed %d: %+v", seed, v)
	}
}

func TestCheck_NoiseIsSkippedAtEveryRate(t *testing.T) {
	t.Parallel()
	for _, src := range []int{96000, 192000, 256000, 384000} {
		for seed := range uint64(10) {
			r := rand.New(rand.NewPCG(seed, 7))
			s := make([]float32, testWindow)
			for i := range s {
				s[i] = float32(0.001 * r.NormFloat64())
			}
			v := Check(s, testRate, src, 50, SensitivityNormal)
			assert.True(t, v.Skip, "source %d seed %d: %+v", src, seed, v)
		}
	}
}

func TestCheck_WeakRecordedCallPasses(t *testing.T) {
	t.Parallel()
	// A real faint bat call, one or two event frames at any window start.
	pcm, err := os.ReadFile(filepath.Join("..", "ultrasonic", "testdata", "weak_bat_call_256k_s16le.pcm"))
	require.NoError(t, err)
	s := make([]float32, len(pcm)/2)
	_, err = dsppcm.BytesToFloat32(s, pcm)
	require.NoError(t, err)
	for off := 0; off+testWindow <= len(s); off += 73 {
		v := Check(s[off:off+testWindow], testRate, testSourceRate, 50, SensitivityNormal)
		assert.False(t, v.Skip, "offset %d: %+v", off, v)
	}
}

// TestCheck_UpperBandOnlyRescues pins that audio above 90 kHz, seen by a fast
// source, never causes a skip the main band alone would not decide.
func TestCheck_UpperBandOnlyRescues(t *testing.T) {
	t.Parallel()
	cases := map[string]func(s []float32){
		"faint call at the top of the main band": func(s []float32) {
			addSweep(s, 70000, 0.010, 89500, 89500, 0.0018)
		},
		"bat click among impulses under 110 kHz mains pulses": func(s []float32) {
			for _, at := range irregular(3) {
				addImpulse(s, at, 0.3)
			}
			addSweep(s, 70001, 0.00018, 46000, 44000, 0.3)
			for p := range 27 {
				addSweep(s, 100+p*testRate/50, 0.001, 110500, 109500, 0.3)
			}
		},
		"calls coinciding with impulses": func(s []float32) {
			for _, at := range irregular(3) {
				addSweep(s, at, 0.0004, 37000, 37000, 0.3)
				addImpulse(s, at+50, 0.3)
			}
		},
	}
	for name, add := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := noiseWindow(t)
			add(s)
			slow := Check(s, testRate, testSourceRate, 50, SensitivityNormal)
			assert.False(t, slow.Skip, "%+v", slow)
			for _, src := range []int{256000, 384000} {
				v := Check(s, testRate, src, 50, SensitivityNormal)
				assert.False(t, v.Skip, "source %d: %+v", src, v)
			}
		})
	}
}

func TestCheck_BroadbandClicksAreSkippedWithUpperBand(t *testing.T) {
	t.Parallel()
	s := noiseWindow(t)
	addClicks(s, 20)
	v := Check(s, testRate, 384000, 50, SensitivityNormal)
	assert.True(t, v.Skip, "%+v", v)
	assert.Equal(t, ReasonClicksOnly, v.Reason)
}

func TestCheck_Sensitivity(t *testing.T) {
	t.Parallel()
	check := func(s []float32, sens Sensitivity) Verdict {
		return Check(s, testRate, testSourceRate, 50, sens)
	}
	// Faint 5 ms calls: too faint for normal, seen at high sensitivity.
	faint := noiseWindow(t)
	for _, at := range irregular(4) {
		addSweep(faint, at, 0.005, 48000, 43000, 0.0012)
	}
	assert.False(t, check(faint, SensitivityHigh).Skip)
	assert.True(t, check(faint, SensitivityNormal).Skip)
	assert.True(t, check(faint, SensitivityLow).Skip)

	// One very short click: the tonal rescue of the normal level, off at low.
	short := noiseWindow(t)
	addSweep(short, 70000, 0.00018, 46000, 44000, 0.3)
	assert.False(t, check(short, SensitivityHigh).Skip)
	assert.False(t, check(short, SensitivityNormal).Skip)
	assert.True(t, check(short, SensitivityLow).Skip)

	// Clear calls pass at every level, and an unset or unknown level is normal.
	loud := noiseWindow(t)
	for _, at := range irregular(4) {
		addSweep(loud, at, 0.005, 75000, 45000, 0.3)
	}
	for _, sens := range []Sensitivity{SensitivityHigh, SensitivityNormal, SensitivityLow} {
		assert.False(t, check(loud, sens).Skip, "%s", sens)
	}
	for _, s := range [][]float32{faint, short, loud} {
		assert.Equal(t, check(s, SensitivityNormal), check(s, ""))
		assert.Equal(t, check(s, SensitivityNormal), check(s, "other"))
	}
}

func TestCheck_NoiseIsSkippedAtHighSensitivity(t *testing.T) {
	t.Parallel()
	for _, src := range []int{96000, 192000, 384000} {
		skipped := 0
		for seed := range uint64(20) {
			r := rand.New(rand.NewPCG(seed, 8))
			s := make([]float32, testWindow)
			for i := range s {
				s[i] = float32(0.001 * r.NormFloat64())
			}
			if Check(s, testRate, src, 50, SensitivityHigh).Skip {
				skipped++
			}
		}
		assert.Equal(t, 20, skipped, "source %d", src)
	}
}

// addSplash adds a rain splash: a decaying burst of noise, loudest below 15 kHz
// but still well above the background up to 30 kHz.
func addSplash(s []float32, start int) {
	rng := rand.New(rand.NewPCG(uint64(start), 5))
	const tones = 60
	for range tones {
		f := 4000 + 26000*rng.Float64()
		amp := 0.02
		if f > 14000 {
			amp = 0.004
		}
		phase := 2 * math.Pi * rng.Float64()
		for i := range testRate / 100 {
			if start+i >= len(s) {
				return
			}
			tm := float64(i) / testRate
			s[start+i] += float32(amp * math.Exp(-tm/0.003) * math.Sin(2*math.Pi*f*tm+phase))
		}
	}
}

func TestCheck_AudibleSplashes(t *testing.T) {
	t.Parallel()
	splashes := noiseWindow(t)
	for _, at := range irregular(8) {
		addSplash(splashes, at)
	}
	for _, s := range []Sensitivity{SensitivityHigh, SensitivityNormal} {
		assert.False(t, Check(splashes, testRate, testRate, 50, s).Skip, "%s", s)
	}
	v := Check(splashes, testRate, testRate, 50, SensitivityLow)
	assert.True(t, v.Skip, "%+v", v)
	assert.Equal(t, ReasonAudibleOnly, v.Reason)

	// A call between the splashes still passes.
	addSweep(splashes, testRate/4, 0.005, 55000, 45000, 0.1)
	assert.False(t, Check(splashes, testRate, testRate, 50, SensitivityLow).Skip)
}

// TestCheck_CallsFillingMostOfTheWindow pins that calls present in more than half
// of the frames, as horseshoe bats make them, are not taken for the noise level.
func TestCheck_CallsFillingMostOfTheWindow(t *testing.T) {
	t.Parallel()
	for _, duty := range []float64{0.4, 0.6, 0.75} {
		s := noiseWindow(t)
		const period = 0.08 // seconds
		for at := 0.0; at+period < float64(testWindow)/testRate; at += period {
			// Greater horseshoe calls, in the main band of any source.
			addSweep(s, int(at*testRate), duty*period, 82000, 82000, 0.02)
		}
		for _, sens := range []Sensitivity{SensitivityHigh, SensitivityNormal, SensitivityLow} {
			v := Check(s, testRate, testSourceRate, 50, sens)
			assert.False(t, v.Skip, "duty %g, %s: %+v", duty, sens, v)
		}
	}
}
