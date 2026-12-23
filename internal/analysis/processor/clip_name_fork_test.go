package processor

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// A species name with a slash must not add a folder to the clip path.
func TestBuildClipPathSlashInSpecies(t *testing.T) {
	p := newProcessorWithExportType(t, "flac")
	ts := time.Date(2026, 3, 14, 9, 37, 1, 0, time.UTC)
	assert.Equal(t, "2026/03/myotis_brandtii-mystacinus_94p_20260314T093701Z.flac",
		p.buildClipPath(p.Settings, "Myotis brandtii/mystacinus", 0.94, 0, ts))
	assert.Equal(t, "2026/03/strix_aluco_94p_20260314T093701Z.flac",
		p.buildClipPath(p.Settings, "Strix aluco", 0.94, 0, ts))
}
