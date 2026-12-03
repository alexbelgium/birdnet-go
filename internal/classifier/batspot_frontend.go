package classifier

import (
	"math"

	"github.com/tphakala/go-audio-dsp/stft"

	"github.com/tphakala/birdnet-go/internal/conf"
)

const (
	batSpotSampleRate  = conf.BatSpotSampleRate
	batSpotCallSamples = 5000 // 20 ms at 250 kHz

	batSpotFFTSize           = 256
	batSpotSTFTHop           = 128
	batSpotSTFTBins          = batSpotFFTSize/2 + 1
	batSpotFrames            = 1 + (batSpotCallSamples-batSpotFFTSize)/batSpotSTFTHop
	batSpotFrequencyBins     = 256
	batSpotInputSize         = batSpotFrames * batSpotFrequencyBins
	batSpotMinHz             = 10_000
	batSpotMaxHz             = 125_000
	batSpotFirstBin          = batSpotFFTSize * batSpotMinHz / batSpotSampleRate
	batSpotEndBin            = (batSpotFFTSize*batSpotMaxHz + batSpotSampleRate - 1) / batSpotSampleRate
	batSpotPreEmphasis       = 0.98
	batSpotHannEnergy        = 3.0 * batSpotFFTSize / 8
	batSpotPowerFloor        = 1e-10 // -100 dB
	batSpotPowerDBMultiplier = 10
)

// batSpotFrontendSpec is the per-checkpoint part of the ANIMAL-SPOT
// spectrogram: the window length and the FFT bins the model crops. The FFT
// size, STFT hop, pre-emphasis, dB floor and 256 output bins are shared by
// every BatSpot checkpoint.
type batSpotFrontendSpec struct {
	callSamples int
	frames      int
	firstBin    int
	endBin      int
}

// batSpotClassifierFrontend is the m09 call classifier input: 20 ms at
// 250 kHz, 10 to 125 kHz.
var batSpotClassifierFrontend = batSpotFrontendSpec{
	callSamples: batSpotCallSamples,
	frames:      batSpotFrames,
	firstBin:    batSpotFirstBin,
	endBin:      batSpotEndBin,
}

// inputSize is the length of one model input row.
func (s batSpotFrontendSpec) inputSize() int { return s.frames * batSpotFrequencyBins }

// batSpotFrontend implements the ANIMAL-SPOT linear spectrogram and min-max
// normalization for full BatSpot call windows. The caller owns its scratch
// space exclusively and provides exactly one full window and output tensor row.
type batSpotFrontend struct {
	spec       batSpotFrontendSpec
	stft       *stft.Plan
	emphasized []float32
	power      []float32
	db         []float32
}

func newBatSpotFrontend() (*batSpotFrontend, error) {
	return newBatSpotFrontendFor(batSpotClassifierFrontend)
}

func newBatSpotFrontendFor(spec batSpotFrontendSpec) (*batSpotFrontend, error) {
	plan, err := stft.New(stft.Config{FrameSize: batSpotFFTSize, HopSize: batSpotSTFTHop, Window: stft.Hann})
	if err != nil {
		return nil, err
	}
	return &batSpotFrontend{
		spec:       spec,
		stft:       plan,
		emphasized: make([]float32, spec.callSamples),
		power:      make([]float32, spec.frames*batSpotSTFTBins),
		db:         make([]float32, spec.endBin-spec.firstBin),
	}, nil
}

func (f *batSpotFrontend) computePower(pcm []float32) {
	f.emphasized[0] = pcm[0]
	for i := 1; i < len(f.emphasized); i++ {
		f.emphasized[i] = pcm[i] - batSpotPreEmphasis*pcm[i-1]
	}
	f.stft.PowerInto(f.power, f.emphasized, stft.NoPad)
}

func (f *batSpotFrontend) window(dst, pcm []float32) {
	f.computePower(pcm)

	low, high := float32(math.Inf(1)), float32(math.Inf(-1))
	db := f.db
	for frame := range f.spec.frames {
		power := f.power[frame*batSpotSTFTBins:]
		// Compute dB once per cropped FFT bin. Nearest-neighbor expansion
		// uses every cropped bin, so the same bins define the extrema.
		for bin := range db {
			p := float64(power[f.spec.firstBin+bin]) / batSpotHannEnergy
			v := float32(batSpotPowerDBMultiplier * math.Log10(max(p, batSpotPowerFloor)))
			db[bin] = v
			low, high = min(low, v), max(high, v)
		}
		row := dst[frame*batSpotFrequencyBins:][:batSpotFrequencyBins]
		for j := range row {
			row[j] = db[j*len(db)/batSpotFrequencyBins]
		}
	}

	if high == low {
		clear(dst)
		return
	}
	for i := range dst {
		dst[i] = (dst[i] - low) / (high - low)
	}
}
