package openfauna

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLookupCommonNames_Embedded resolves several labels in one pass: Finnish names for a
// bat and a bird (trimmed, case-insensitive input, keyed by the exact input), the English
// name for a species fi lacks, and a miss that must be absent.
func TestLookupCommonNames_Embedded(t *testing.T) {
	t.Parallel()

	got := LookupCommonNames([]string{
		"Barbastella barbastellus", "  turdus MERULA ", enOnlySpecies, nonexistentSpecies,
	}, "fi")
	assert.Equal(t, map[string]string{
		"Barbastella barbastellus": "mopsilepakko",
		"  turdus MERULA ":         "mustarastas",
		enOnlySpecies:              enOnlyName, // no fi row: English fallback
	}, got)
}

func TestLookupCommonNames_CanonicalAliasUsesRequestedLocale(t *testing.T) {
	t.Parallel()

	inputs := []string{"Accipiter gentilis", "Astur gentilis"}
	got := LookupCommonNames(inputs, "fi")
	for _, scientific := range inputs {
		assert.Equal(t, "kanahaukka", got[scientific])
	}

	r := NewResolver()
	require.NoError(t, r.Rebuild(nil, "fi"))
	got = r.ResolveLocalizedBatch(inputs)
	for _, scientific := range inputs {
		assert.Equal(t, "kanahaukka", got[scientific])
	}
}

func TestResolver_ResolveLocalizedBatch_UsesBuiltLocale(t *testing.T) {
	t.Parallel()

	// A scientific-only bat label outside the working set must resolve at the locale the
	// resolver was built for, English included. An empty working set publishes each state
	// without a dataset pass; only the batch scans.
	tests := []struct {
		locale string
		want   string
	}{
		{"fi", "mopsilepakko"},
		{"en", "Western Barbastelle"},
	}
	for _, tt := range tests {
		t.Run(tt.locale, func(t *testing.T) {
			t.Parallel()
			r := NewResolver()
			require.NoError(t, r.Rebuild(nil, tt.locale))
			got := r.ResolveLocalizedBatch([]string{"Barbastella barbastellus"})
			assert.Equal(t, map[string]string{"Barbastella barbastellus": tt.want}, got)
		})
	}
}
