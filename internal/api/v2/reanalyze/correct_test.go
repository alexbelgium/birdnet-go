package reanalyze

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tphakala/birdnet-go/internal/api/v2/apitest"
	"github.com/tphakala/birdnet-go/internal/classifier"
	datastoreV2 "github.com/tphakala/birdnet-go/internal/datastore/v2"
	"github.com/tphakala/birdnet-go/internal/datastore/v2/entities"
	"github.com/tphakala/birdnet-go/internal/datastore/v2/repository"
	"github.com/tphakala/birdnet-go/internal/detection"
	"github.com/tphakala/birdnet-go/internal/speciesindex"
)

func TestCorrectionNote_DescribesASpeciesChange(t *testing.T) {
	t.Parallel()

	existing := &detection.Result{
		Species:    detection.Species{ScientificName: "Aegithalos caudatus", CommonName: "Long-tailed Tit"},
		Confidence: 0.996,
	}
	model := classifier.ModelInfo{Name: "BirdNET v2.4", DetectionName: "BirdNET", DetectionVersion: "2.4"}

	got := correctionNote(existing, "Ficedula hypoleuca", "Pied Flycatcher", &model, 0.869)

	assert.Contains(t, got, "Aegithalos caudatus (Long-tailed Tit)")
	assert.Contains(t, got, "Ficedula hypoleuca (Pied Flycatcher)")
	assert.Contains(t, got, "BirdNET v2.4")
	assert.Contains(t, got, "86.9%")
	assert.Contains(t, got, "99.6%")
}

func TestCorrectionNote_IsEmptyWhenNothingChanged(t *testing.T) {
	t.Parallel()

	// Confirming the species a detection already has records a review, but a note
	// reading "changed from X to X" is noise, not an audit trail.
	existing := &detection.Result{
		Species:    detection.Species{ScientificName: "Parus major", CommonName: "Great Tit"},
		Confidence: 0.9,
	}
	model := classifier.ModelInfo{Name: "BirdNET v2.4", DetectionName: "BirdNET", DetectionVersion: "2.4"}

	assert.Empty(t, correctionNote(existing, "Parus major", "Great Tit", &model, 0.9))
	// Case differences are not a change either.
	assert.Empty(t, correctionNote(existing, "parus major", "Great Tit", &model, 0.9))
}

func TestCorrectionNote_ReportsAModelChangeOnItsOwn(t *testing.T) {
	t.Parallel()

	// Re-attributing the same species to a different classifier IS a change worth
	// recording, even though the species text is identical.
	existing := &detection.Result{
		Species:    detection.Species{ScientificName: "Parus major", CommonName: "Great Tit"},
		Confidence: 0.71,
		Model:      detection.ModelInfo{Name: "BirdNET", Version: "2.4"},
	}
	model := classifier.ModelInfo{Name: "Google Perch v2", DetectionName: "Perch", DetectionVersion: "V2"}

	got := correctionNote(existing, "Parus major", "Great Tit", &model, 0.88)
	assert.Contains(t, got, "confirmed as Parus major")
	assert.Contains(t, got, "now Google Perch v2 at 88.0% confidence (was BirdNET 2.4 at 71.0%)")
}

func TestCorrectionNote_DoesNotGuessAtAnUnknownPreviousModel(t *testing.T) {
	t.Parallel()

	// The legacy notes schema has no model column, so Note.Model is empty on that
	// read path. Naming a detecting model there would invent history.
	existing := &detection.Result{
		Species:    detection.Species{ScientificName: "Parus major", CommonName: "Great Tit"},
		Confidence: 0.71,
	}
	model := classifier.ModelInfo{Name: "Google Perch v2", DetectionName: "Perch", DetectionVersion: "V2"}

	// Same species, no known previous model and the same score: nothing demonstrably changed.
	assert.Empty(t, correctionNote(existing, "Parus major", "Great Tit", &model, 0.71))
	// The replaced score is kept nowhere else.
	assert.Contains(t, correctionNote(existing, "Parus major", "Great Tit", &model, 0.88), "(was at 71.0%)")

	// A species change still records, without naming the detecting model.
	got := correctionNote(existing, "Ficedula hypoleuca", "Pied Flycatcher", &model, 0.88)
	assert.Contains(t, got, "now Google Perch v2 at 88.0% confidence (was at 71.0%)")
}

func TestFormatSpecies_OmitsARedundantCommonName(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "Parus major (Great Tit)", formatSpecies("Parus major", "Great Tit"))
	// Perch-style bare scientific labels resolve to themselves; "X (X)" is noise.
	assert.Equal(t, "Parus major", formatSpecies("Parus major", ""))
	assert.Equal(t, "Parus major", formatSpecies("Parus major", "parus major"))
}

func TestCorrectionNote_TreatsAVariantSwapAsAModelChange(t *testing.T) {
	t.Parallel()

	// Variant is part of the persisted model identity, so re-attributing the same
	// species from the stock model to a custom variant of the same name and
	// version is a real change — and one the operator has no other record of.
	existing := &detection.Result{
		Species:    detection.Species{ScientificName: "Parus major", CommonName: "Great Tit"},
		Confidence: 0.8,
		Model:      detection.ModelInfo{Name: "BirdNET", Version: "2.4"},
	}
	custom := classifier.ModelInfo{
		Name:             "BirdNET v2.4 (custom)",
		DetectionName:    "BirdNET",
		DetectionVersion: "2.4",
		CustomPath:       "/models/mine.tflite",
	}

	got := correctionNote(existing, "Parus major", "Great Tit", &custom, 0.9)
	require.NotEmpty(t, got, "a variant swap must still be recorded")
	assert.Contains(t, got, "was BirdNET 2.4")
}

func TestCorrectionNote_SameModelIdentityIsStillNoChange(t *testing.T) {
	t.Parallel()

	// The mirror of the above: an identical identity must not manufacture a note,
	// or confirming an existing species would spam the detection's notes.
	stock := classifier.ModelInfo{Name: "BirdNET v2.4", DetectionName: "BirdNET", DetectionVersion: "2.4"}
	existing := &detection.Result{
		Species:    detection.Species{ScientificName: "Parus major", CommonName: "Great Tit"},
		Confidence: 0.8,
		Model:      stock.ToDetectionModelInfo(),
	}

	assert.Empty(t, correctionNote(existing, "Parus major", "Great Tit", &stock, 0.8))
}

// TestStoredSpeciesName_IsTheModelsCanonicalSpelling pins that the corrected label is
// the one the model's later detections use.
func TestStoredSpeciesName_IsTheModelsCanonicalSpelling(t *testing.T) {
	t.Parallel()
	nameOf := func(modelID, key string) (string, bool) {
		return "Eptesicus serotinus", modelID == classifier.RegistryIDPerchV2 && key == speciesindex.CanonicalKey("Eptesicus serotinus")
	}

	assert.Equal(t, "Cnephaeus serotinus", storedSpeciesName(nameOf, classifier.RegistryIDPerchV2, " eptesicus serotinus "))
	assert.Equal(t, "Parus major", storedSpeciesName(nameOf, classifier.RegistryIDPerchV2, "Parus major"))
}

// TestSpeciesKnownToModel_ChecksTheChosenModel pins that a species only another
// loaded model knows is refused: crediting it to the chosen one would create a
// label that model can never produce.
func TestSpeciesKnownToModel_ChecksTheChosenModel(t *testing.T) {
	t.Parallel()
	vocabulary := map[string]string{
		classifier.RegistryIDBirdNETV24: speciesindex.CanonicalKey("Ficedula hypoleuca"),
		classifier.RegistryIDPerchV2:    speciesindex.CanonicalKey("Parus major"),
	}
	knows := func(modelID, key string) bool { return key != "" && vocabulary[modelID] == key }

	assert.True(t, speciesKnownToModel(knows, classifier.RegistryIDBirdNETV24, " ficedula Hypoleuca "))
	assert.False(t, speciesKnownToModel(knows, classifier.RegistryIDPerchV2, "Ficedula hypoleuca"))
	assert.False(t, speciesKnownToModel(knows, classifier.RegistryIDBirdNETV24, " "))
}

const (
	correctTestOriginal      = "Aegithalos caudatus"
	correctTestSuggested     = "Ficedula hypoleuca"
	correctTestConfidence    = 0.62
	correctTestNewConfidence = 0.87
	correctTestNote          = "Reanalysis: test note"
)

// newCorrectionFixture returns a handler on a real v2 database that holds one
// detection of correctTestOriginal by the seeded bird model, and a correction to a
// species by Perch, which has no label yet.
func newCorrectionFixture(t *testing.T) (h *Handler, det entities.Detection, perch entities.AIModel, correction *speciesCorrection) {
	t.Helper()
	mgr, err := datastoreV2.NewSQLiteManager(datastoreV2.Config{DirectPath: filepath.Join(t.TempDir(), "correct.db")})
	require.NoError(t, err)
	require.NoError(t, mgr.Initialize())
	t.Cleanup(func() { assert.NoError(t, mgr.Close()) })

	db := mgr.DB()
	var bird entities.AIModel
	require.NoError(t, db.First(&bird).Error)
	info := classifier.DetectionModelInfoForID(classifier.RegistryIDPerchV2)
	perch = entities.AIModel{Name: info.Name, Version: info.Version, Variant: info.Variant, ModelType: entities.ModelTypeMulti}
	require.NoError(t, db.Create(&perch).Error)
	var species entities.LabelType
	require.NoError(t, db.First(&species, "name = ?", entities.LabelTypeSpecies).Error)
	label := entities.Label{ScientificName: correctTestOriginal, ModelID: bird.ID, LabelTypeID: species.ID}
	require.NoError(t, db.Create(&label).Error)
	det = entities.Detection{LabelID: label.ID, ModelID: bird.ID, Confidence: correctTestConfidence, DetectedAt: time.Now().Unix()}
	require.NoError(t, db.Create(&det).Error)

	core := apitest.NewCore(t)
	core.V2Manager = mgr
	return New(core), det, perch, &speciesCorrection{
		model: info, scientificName: correctTestSuggested, confidence: correctTestNewConfidence, note: correctTestNote,
	}
}

// requireCorrected checks that the detection is the chosen model's: species, model and
// score, verified, with the replaced pick in its notes.
func requireCorrected(t *testing.T, h *Handler, id, modelID uint, species string) {
	t.Helper()
	db := h.V2Manager.DB()
	var det entities.Detection
	require.NoError(t, db.First(&det, id).Error)
	var label entities.Label
	require.NoError(t, db.First(&label, det.LabelID).Error)
	assert.Equal(t, species, label.ScientificName)
	assert.Equal(t, modelID, label.ModelID)
	assert.Equal(t, modelID, det.ModelID)
	assert.InDelta(t, correctTestNewConfidence, det.Confidence, 1e-9)
	assert.Nil(t, det.OriginalLabelID, "the new score must not be shown as the original pick's")

	repo := repository.NewDetectionRepository(db, nil, false, false)
	review, err := repo.GetReview(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, entities.VerificationCorrect, review.Verified)
	comments, err := repo.GetComments(t.Context(), id)
	require.NoError(t, err)
	require.Len(t, comments, 1)
	assert.Equal(t, correctTestNote, comments[0].Entry)
}

func TestWriteSpeciesCorrectionV2_TakesTheNewModelAndScore(t *testing.T) {
	h, det, perch, correction := newCorrectionFixture(t)
	// An earlier species change by a reviewer.
	require.NoError(t, h.V2Manager.DB().Model(&det).Update("original_label_id", det.LabelID).Error)

	require.NoError(t, h.writeSpeciesCorrectionV2(t.Context(), det.ID, correction))

	requireCorrected(t, h, det.ID, perch.ID, correctTestSuggested)
}

func TestWriteSpeciesCorrectionV2_TakesTheNewModelForTheSameSpecies(t *testing.T) {
	h, det, perch, correction := newCorrectionFixture(t)
	correction.scientificName = correctTestOriginal

	require.NoError(t, h.writeSpeciesCorrectionV2(t.Context(), det.ID, correction))

	requireCorrected(t, h, det.ID, perch.ID, correctTestOriginal)
}

func TestWriteSpeciesCorrectionV2_RefusesALockedDetection(t *testing.T) {
	h, det, _, correction := newCorrectionFixture(t)
	db := h.V2Manager.DB()
	require.NoError(t, db.Create(&entities.DetectionLock{DetectionID: det.ID}).Error)

	require.ErrorIs(t, h.writeSpeciesCorrectionV2(t.Context(), det.ID, correction), repository.ErrDetectionLocked)

	var after entities.Detection
	require.NoError(t, db.First(&after, det.ID).Error)
	assert.Equal(t, det.ModelID, after.ModelID)
	assert.InDelta(t, correctTestConfidence, after.Confidence, 1e-9)
}
