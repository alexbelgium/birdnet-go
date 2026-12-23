package v2only

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/tphakala/birdnet-go/internal/datastore"
	"github.com/tphakala/birdnet-go/internal/datastore/v2/entities"
	"github.com/tphakala/birdnet-go/internal/errors"
)

// seedWorkspaceDetection stores a detection for label under the default model,
// or under modelID when it is non-zero.
func seedWorkspaceDetection(t *testing.T, ds *Datastore, label string, modelID uint, at time.Time, confidence float64, clip string) uint {
	t.Helper()
	if modelID == 0 {
		modelID = ds.defaultModelID
	}
	l, err := ds.label.GetOrCreate(t.Context(), label, modelID, ds.speciesLabelTypeID, ds.avesClassID)
	require.NoError(t, err)
	det := &entities.Detection{ModelID: modelID, LabelID: l.ID, DetectedAt: at.Unix(), Confidence: confidence}
	if clip != "" {
		det.ClipName = &clip
	}
	require.NoError(t, ds.detection.Save(t.Context(), det))
	return det.ID
}

func reviewWorkspaceDetection(t *testing.T, ds *Datastore, id uint, verdict entities.VerificationStatus) {
	t.Helper()
	require.NoError(t, ds.manager.DB().Create(&entities.DetectionReview{DetectionID: id, Verified: verdict}).Error)
}

func lockWorkspaceDetection(t *testing.T, ds *Datastore, id uint) {
	t.Helper()
	require.NoError(t, ds.detection.Lock(t.Context(), id))
}

func TestSpeciesWorkspace_V2(t *testing.T) {
	t.Parallel()
	ds, cleanup := setupTestDatastore(t)
	defer cleanup()
	ds.timezone = time.UTC
	ctx := t.Context()

	var perch entities.AIModel
	require.NoError(t, ds.manager.DB().Create(&entities.AIModel{Name: "Perch", Version: "2", Variant: "default", ModelType: entities.ModelTypeMulti}).Error)
	require.NoError(t, ds.manager.DB().Where("name = ?", "Perch").First(&perch).Error)

	day := func(d int) time.Time { return time.Date(2025, 5, d, 6, 0, 0, 0, time.UTC) }
	// Turdus merula: two models plus a legacy concatenated label.
	a := seedWorkspaceDetection(t, ds, "Turdus merula", 0, day(3), 0.70, "a.wav")
	b := seedWorkspaceDetection(t, ds, "Turdus merula", perch.ID, day(9), 0.95, "b.wav")
	c := seedWorkspaceDetection(t, ds, "Turdus merula_Blackbird", 0, day(1), 0.80, "c.wav")
	d := seedWorkspaceDetection(t, ds, "Turdus merula", 0, day(5), 0.99, "") // no clip
	reviewWorkspaceDetection(t, ds, b, entities.VerificationFalsePositive)
	reviewWorkspaceDetection(t, ds, a, entities.VerificationCorrect)
	lockWorkspaceDetection(t, ds, c)
	// Prefix-sharing species must never be merged with Motacilla alba.
	seedWorkspaceDetection(t, ds, "Motacilla alba", 0, day(2), 0.6, "m1.wav")
	seedWorkspaceDetection(t, ds, "Motacilla alba alba", 0, day(2), 0.9, "m2.wav")
	// Species whose only detection is a false positive stays in the inventory.
	fp := seedWorkspaceDetection(t, ds, "Strix aluco", 0, day(4), 0.5, "s.wav")
	reviewWorkspaceDetection(t, ds, fp, entities.VerificationFalsePositive)

	t.Run("inventory merges labels and counts false positives", func(t *testing.T) {
		rows, err := ds.SpeciesWorkspaceInventory(ctx, "")
		require.NoError(t, err)
		byName := map[string]datastore.SpeciesWorkspaceRow{}
		for _, r := range rows {
			byName[r.ScientificName] = r
		}
		require.Len(t, byName, 4)
		tm := byName["Turdus merula"]
		assert.Equal(t, int64(4), tm.Total)
		assert.Equal(t, int64(1), tm.Locked)
		assert.Equal(t, day(1), tm.FirstSeen)
		assert.Equal(t, day(9), tm.LastSeen)
		assert.Equal(t, int64(1), byName["Motacilla alba"].Total)
		assert.Equal(t, int64(1), byName["Strix aluco"].Total)

		one, err := ds.SpeciesWorkspaceInventory(ctx, "Turdus merula")
		require.NoError(t, err)
		require.Len(t, one, 1)
		assert.Equal(t, int64(4), one[0].Total)
	})

	t.Run("stats ignore false positives and clip-less detections for max confidence", func(t *testing.T) {
		stats, err := ds.SpeciesWorkspaceStats(ctx, "")
		require.NoError(t, err)
		byName := map[string]datastore.SpeciesWorkspaceStats{}
		for _, s := range stats {
			byName[s.ScientificName] = s
		}
		tm := byName["Turdus merula"]
		assert.Equal(t, int64(1), tm.Correct)
		assert.Equal(t, int64(1), tm.FalsePositive)
		require.NotNil(t, tm.MaxConfidence)
		assert.InDelta(t, 0.80, *tm.MaxConfidence, 1e-9) // 0.95 is FP, 0.99 has no clip
		assert.Nil(t, byName["Strix aluco"].MaxConfidence)

		one, err := ds.SpeciesWorkspaceStats(ctx, "Turdus merula")
		require.NoError(t, err)
		require.Len(t, one, 1, "only the requested species")
		assert.Equal(t, tm, one[0])
		none, err := ds.SpeciesWorkspaceStats(ctx, "Motacilla")
		require.NoError(t, err)
		assert.Empty(t, none, "a prefix of another species matches nothing")
	})

	t.Run("candidates put locked first and skip false positives", func(t *testing.T) {
		got, err := ds.SpeciesWorkspaceCandidates(ctx, []string{"Turdus merula", "Motacilla alba", "Nobody"}, 5)
		require.NoError(t, err)
		tm := got["Turdus merula"]
		require.Len(t, tm, 2)
		assert.Equal(t, c, tm[0].ID)
		assert.True(t, tm[0].Locked)
		assert.Equal(t, a, tm[1].ID)
		assert.Equal(t, string(entities.ModelTypeBird), tm[0].ModelType)
		assert.Equal(t, string(entities.ModelTypeBird), tm[1].ModelType)
		require.Len(t, got["Motacilla alba"], 1, "a prefix-sharing species is not merged")
		assert.Empty(t, got["Nobody"])
	})

	t.Run("recordings page across labels with sort and locked filter", func(t *testing.T) {
		recs, total, err := ds.SpeciesWorkspaceRecordings(ctx, datastore.SpeciesRecordingQuery{
			ScientificName: "Turdus merula", SortBy: datastore.SpeciesSortConfidenceDesc, Limit: 2,
		})
		require.NoError(t, err)
		assert.Equal(t, int64(4), total)
		require.Len(t, recs, 2)
		assert.Equal(t, d, recs[0].Note.ID)
		assert.Equal(t, b, recs[1].Note.ID)
		assert.Equal(t, "Perch", recs[1].ModelName)
		assert.Equal(t, day(9), recs[1].DetectedAt)

		recs, total, err = ds.SpeciesWorkspaceRecordings(ctx, datastore.SpeciesRecordingQuery{
			ScientificName: "Turdus merula", SortBy: datastore.SpeciesSortDateAsc, LockedOnly: true, Limit: 10,
		})
		require.NoError(t, err)
		assert.Equal(t, int64(1), total)
		require.Len(t, recs, 1)
		assert.Equal(t, c, recs[0].Note.ID)
	})

	t.Run("delete chunk keeps locked detections and reports remaining", func(t *testing.T) {
		chunk, err := ds.SpeciesWorkspaceDeleteChunk(ctx, "Turdus merula", 2)
		require.NoError(t, err)
		assert.Len(t, chunk.Deleted, 2)
		assert.Equal(t, int64(1), chunk.Remaining)

		chunk, err = ds.SpeciesWorkspaceDeleteChunk(ctx, "Turdus merula", 2)
		require.NoError(t, err)
		assert.Len(t, chunk.Deleted, 1)
		assert.Equal(t, int64(0), chunk.Remaining)

		rows, err := ds.SpeciesWorkspaceInventory(ctx, "Turdus merula")
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, int64(1), rows[0].Total, "only the locked detection is left")
		assert.Equal(t, int64(1), rows[0].Locked)

		// Other species are untouched, including the prefix-sharing one.
		rows, err = ds.SpeciesWorkspaceInventory(ctx, "Motacilla alba alba")
		require.NoError(t, err)
		require.Len(t, rows, 1)
	})
}

// TestSpeciesWorkspaceDeleteChunk_RollsBack checks that a query failing after the
// DELETE restores the detections, whose clip names would otherwise be lost.
func TestSpeciesWorkspaceDeleteChunk_ReturnsKeptSpectrogram(t *testing.T) {
	t.Parallel()
	ds, cleanup := setupTestDatastore(t)
	defer cleanup()
	id := seedWorkspaceDetection(t, ds, "Turdus merula", 0, time.Now(), 0.7, "a.wav")
	// What retention leaves when it removes the audio and keeps the spectrogram.
	require.NoError(t, ds.manager.DB().Model(&entities.Detection{}).Where("id = ?", id).
		Updates(map[string]any{"clip_name": nil, "spectrogram_clip_name": "a.wav"}).Error)

	chunk, err := ds.SpeciesWorkspaceDeleteChunk(t.Context(), "Turdus merula", 10)

	require.NoError(t, err)
	require.Len(t, chunk.Deleted, 1)
	assert.Equal(t, "a.wav", chunk.Deleted[0].ClipName, "the spectrogram file must be cleaned up")
}

func TestSpeciesWorkspaceDeleteChunk_RollsBack(t *testing.T) {
	t.Parallel()
	ds, cleanup := setupTestDatastore(t)
	defer cleanup()
	id := seedWorkspaceDetection(t, ds, "Turdus merula", 0, time.Now(), 0.7, "a.wav")

	errCount := errors.NewStd("count failed")
	require.NoError(t, ds.manager.DB().Callback().Query().Before("gorm:query").Register("test:fail_lock_count", func(tx *gorm.DB) {
		if expr := tx.Statement.TableExpr; expr != nil && strings.Contains(expr.SQL, "detection_locks") {
			_ = tx.AddError(errCount)
		}
	}))
	chunk, err := ds.SpeciesWorkspaceDeleteChunk(t.Context(), "Turdus merula", 10)

	require.ErrorIs(t, err, errCount)
	assert.Empty(t, chunk.Deleted)
	var left int64
	require.NoError(t, ds.manager.DB().Model(&entities.Detection{}).Where("id = ?", id).Count(&left).Error)
	assert.Equal(t, int64(1), left, "the delete is rolled back")
}
