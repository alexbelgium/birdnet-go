package analysis

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tphakala/birdnet-go/internal/classifier"
	"github.com/tphakala/birdnet-go/internal/conf"
	"github.com/tphakala/birdnet-go/internal/conf/conftest"
)

// TestBatGateSkips pins which windows never reach a gated model. The window is noise
// without any ultrasonic event, which the gate rejects whenever it can judge it.
func TestBatGateSkips(t *testing.T) {
	// Not parallel: publishes global settings.
	spec, ok := classifier.GetModelSpec(classifier.RegistryIDBat)
	require.True(t, ok)
	noise := make([]byte, spec.ClipSizeBytes())
	state := uint32(1)
	for i := 0; i+1 < len(noise); i += 2 {
		state = state*1664525 + 1013904223 // a linear congruential generator, for repeatable noise
		noise[i] = byte(state >> 24)       // low byte only: about -42 dBFS
	}

	for _, tc := range []struct {
		name       string
		modelID    string
		selected   []string
		dryRun     bool
		sourceRate int
		want       bool
	}{
		{"noise is skipped", classifier.RegistryIDBat, []string{classifier.RegistryIDBat}, false, 256000, true},
		{"dry run never skips", classifier.RegistryIDBat, []string{classifier.RegistryIDBat}, true, 256000, false},
		{"a source without ultrasound is skipped", classifier.RegistryIDBat, []string{classifier.RegistryIDBat}, false, 48000, true},
		{"dry run never skips a source without ultrasound", classifier.RegistryIDBat, []string{classifier.RegistryIDBat}, true, 48000, false},
		{"an unknown source rate is not judged", classifier.RegistryIDBat, []string{classifier.RegistryIDBat}, false, 0, false},
		{"an unselected model is not gated", classifier.RegistryIDBat, []string{classifier.RegistryIDBSGBat}, false, 256000, false},
		{"a bird model is never gated", classifier.RegistryIDPerchV2, []string{classifier.RegistryIDPerchV2}, false, 256000, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings := conftest.GetTestSettings()
			settings.Bat.Gate = conf.BatGateConfig{Models: tc.selected, DryRun: tc.dryRun, MainsHz: 50}
			conftest.SetTestSettings(settings)
			t.Cleanup(func() { conftest.SetTestSettings(nil) })

			m := &BufferManager{logger: GetLogger(), gateSourceRate: func(string) int { return tc.sourceRate }}
			cfg := &monitorConfig{sourceID: "test", modelID: tc.modelID, spec: spec}

			assert.Equal(t, tc.want, m.batGateSkips(cfg, noise, &batGateStats{}))
		})
	}
}
