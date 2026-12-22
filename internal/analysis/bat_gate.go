package analysis

import (
	"slices"

	dsppcm "github.com/tphakala/go-audio-dsp/pcm"

	"github.com/tphakala/birdnet-go/internal/audiocore/batgate"
	"github.com/tphakala/birdnet-go/internal/classifier"
	"github.com/tphakala/birdnet-go/internal/conf"
	"github.com/tphakala/birdnet-go/internal/logger"
)

// batGateSummaryEvery is how many gated windows pass between two summary log lines.
const batGateSummaryEvery = 500

// batGateStats counts the gate decisions of one monitor and keeps its sample
// buffer, reused from window to window (a 3 s window at 256 kHz is 3 MB).
type batGateStats struct {
	checked, skipped, noEvent, clicksOnly, audibleOnly, mainsOnly, invalidRate int
	samples                                                                    []float32
	rateWarned                                                                 bool // the unusable source rate was already reported
}

// batGateSkips runs the pre-inference bat gate on one window and reports whether
// the window must not be sent to the model. It does nothing for non-bat models
// or when the model is not selected, and never skips in dry run.
//
// A skipped window was not scored, so the caller leaves it unanalyzed and the next
// one reports a gap. That is intended: the model consensus filter then treats the
// model as having no opinion on that audio, rather than as voting against a bat
// another model heard.
func (m *BufferManager) batGateSkips(cfg *monitorConfig, data []byte, st *batGateStats) bool {
	gateCfg := conf.Setting().Bat.Gate
	if !slices.Contains(gateCfg.Models, cfg.modelID) || classifier.TaxonGroupFor(cfg.modelID) != classifier.TaxonGroupBat {
		return false
	}

	sourceRate := 0
	if m.gateSourceRate != nil {
		sourceRate = m.gateSourceRate(cfg.sourceID)
	}
	var v batgate.Verdict
	if sourceRate < batgate.MinSourceRate {
		v = batgate.Check(nil, cfg.spec.EffectiveSampleRate(), sourceRate, gateCfg.MainsHz, batgate.Sensitivity(gateCfg.Sensitivity))
	} else {
		n := len(data) / conf.BytesPerSample
		if cap(st.samples) < n {
			st.samples = make([]float32, n)
		}
		samples := st.samples[:n]
		if _, err := dsppcm.BytesToFloat32(samples, data); err != nil {
			return false
		}

		v = batgate.Check(samples, cfg.spec.EffectiveSampleRate(), sourceRate, gateCfg.MainsHz, batgate.Sensitivity(gateCfg.Sensitivity))
	}
	// An unusable rate decides every window of the source: say so once, and again if
	// the rate recovers and is lost later.
	invalidRate := v.Reason == batgate.ReasonSourceRateUnknown || v.Reason == batgate.ReasonSourceRateTooLow
	if invalidRate && !st.rateWarned {
		m.logger.Warn("bat gate cannot check this source",
			logger.String("source_id", cfg.sourceID),
			logger.String("model_id", cfg.modelID),
			logger.String("reason", v.Reason),
			logger.Bool("blocked", v.Skip && !gateCfg.DryRun),
			logger.Int("source_rate", sourceRate),
			logger.Int("minimum", batgate.MinSourceRate))
	}
	st.rateWarned = invalidRate
	st.checked++
	if invalidRate {
		st.invalidRate++
	}
	if v.Skip {
		st.skipped++
		switch v.Reason {
		case batgate.ReasonSourceRateTooLow: // counted above
		case batgate.ReasonMainsOnly:
			st.mainsOnly++
		case batgate.ReasonClicksOnly:
			st.clicksOnly++
		case batgate.ReasonAudibleOnly:
			st.audibleOnly++
		default:
			st.noEvent++
		}
	}

	m.logger.Debug("bat gate",
		logger.String("source_id", cfg.sourceID),
		logger.String("model_id", cfg.modelID),
		logger.Bool("skip", v.Skip),
		logger.Int("source_rate", sourceRate),
		logger.Bool("blocked", v.Skip && !gateCfg.DryRun),
		logger.Bool("dry_run", gateCfg.DryRun),
		logger.String("reason", v.Reason),
		logger.Int("events", v.Events),
		logger.Int("clicks", v.Clicks),
		logger.Int("audible", v.Audible),
		logger.Int("residual", v.Residual),
		logger.Float64("lock_score", v.LockScore))

	if st.checked%batGateSummaryEvery == 0 {
		m.logger.Info("bat gate summary",
			logger.String("source_id", cfg.sourceID),
			logger.String("model_id", cfg.modelID),
			logger.Bool("dry_run", gateCfg.DryRun),
			logger.String("sensitivity", gateCfg.Sensitivity),
			logger.Int("checked", st.checked),
			logger.Int("skipped", st.skipped),
			logger.Int("no_event", st.noEvent),
			logger.Int("clicks_only", st.clicksOnly),
			logger.Int("audible_only", st.audibleOnly),
			logger.Int("mains_only", st.mainsOnly),
			logger.Int("invalid_rate", st.invalidRate))
	}

	return v.Skip && !gateCfg.DryRun
}
