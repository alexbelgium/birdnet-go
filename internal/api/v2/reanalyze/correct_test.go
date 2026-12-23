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
	assert.Contains(t, got, "suggested by Google Perch v2 at 88.0% confidence (detected by BirdNET 2.4 at 71.0%)")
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

	// Same species and no known previous model: nothing demonstrably changed.
	assert.Empty(t, correctionNote(existing, "Parus major", "Great Tit", &model, 0.88))

	// A species change still records, without naming the detecting model.
	got := correctionNote(existing, "Ficedula hypoleuca", "Pied Flycatcher", &model, 0.88)
	assert.Contains(t, got, "suggested by Google Perch v2 at 88.0% confidence (detected at 71.0%)")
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
	assert.Contains(t, got, "detected by BirdNET 2.4")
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

// TestSpeciesOffer_ListsEveryModelThatKnowsTheSpecies pins that the detection's own
// model is offered with its own spelling when it knows the species: the created label
// is then the one its later detections use.
func TestSpeciesOffer_ListsEveryModelThatKnowsTheSpecies(t *testing.T) {
	t.Parallel()
	key := speciesindex.CanonicalKey("Ficedula hypoleuca")
	names := map[string]string{
		classifier.RegistryIDBirdNETV24: "Ficedula hypoleuca",
		classifier.RegistryIDPerchV2:    "ficedula hypoleuca",
	}
	nameOf := func(modelID, k string) (string, bool) {
		name, ok := names[modelID]
		return name, ok && k == key
	}

	assert.ElementsMatch(t, []repository.OfferedModel{
		{Model: classifier.DetectionModelInfoForID(classifier.RegistryIDBirdNETV24), ScientificName: "Ficedula hypoleuca"},
		{Model: classifier.DetectionModelInfoForID(classifier.RegistryIDPerchV2), ScientificName: "ficedula hypoleuca"},
	}, speciesOffer(nameOf, " Ficedula hypoleuca ").Models)
	assert.Empty(t, speciesOffer(nameOf, "Parus major").Models)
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
	correctTestOriginal   = "Aegithalos caudatus"
	correctTestSuggested  = "Ficedula hypoleuca"
	correctTestConfidence = 0.62
)

// newCorrectionFixture returns a handler on a real v2 database that holds one
// detection of correctTestOriginal by the seeded bird model, and the offer of a
// species only Perch knows, which no model has a label for yet.
func newCorrectionFixture(t *testing.T) (h *Handler, det entities.Detection, offer *repository.SpeciesOffer) {
	t.Helper()
	mgr, err := datastoreV2.NewSQLiteManager(datastoreV2.Config{DirectPath: filepath.Join(t.TempDir(), "correct.db")})
	require.NoError(t, err)
	require.NoError(t, mgr.Initialize())
	t.Cleanup(func() { assert.NoError(t, mgr.Close()) })

	db := mgr.DB()
	var bird entities.AIModel
	require.NoError(t, db.First(&bird).Error)
	var species entities.LabelType
	require.NoError(t, db.First(&species, "name = ?", entities.LabelTypeSpecies).Error)
	label := entities.Label{ScientificName: correctTestOriginal, ModelID: bird.ID, LabelTypeID: species.ID}
	require.NoError(t, db.Create(&label).Error)
	det = entities.Detection{LabelID: label.ID, ModelID: bird.ID, Confidence: correctTestConfidence, DetectedAt: time.Now().Unix()}
	require.NoError(t, db.Create(&det).Error)

	core := apitest.NewCore(t)
	core.V2Manager = mgr
	return New(core), det, &repository.SpeciesOffer{Models: []repository.OfferedModel{{
		Model:          classifier.DetectionModelInfoForID(classifier.RegistryIDPerchV2),
		ScientificName: correctTestSuggested,
	}}}
}

// readCorrected returns the detection row, its species and its review verdict.
func readCorrected(t *testing.T, h *Handler, id uint) (det entities.Detection, species string, verdict entities.VerificationStatus) {
	t.Helper()
	db := h.V2Manager.DB()
	require.NoError(t, db.First(&det, id).Error)
	var label entities.Label
	require.NoError(t, db.First(&label, det.LabelID).Error)
	review, err := repository.NewDetectionRepository(db, nil, false, false).GetReview(t.Context(), id)
	require.NoError(t, err)
	return det, label.ScientificName, review.Verified
}

// TestWriteSpeciesCorrectionV2_KeepsTheOriginalPick pins that a correction to a
// species no model has a label for keeps what the detecting model said: its species,
// its confidence and its attribution.
func TestWriteSpeciesCorrectionV2_KeepsTheOriginalPick(t *testing.T) {
	h, before, offer := newCorrectionFixture(t)

	require.NoError(t, h.writeSpeciesCorrectionV2(t.Context(), before.ID, correctTestOriginal, correctTestSuggested, offer))

	after, species, verdict := readCorrected(t, h, before.ID)
	assert.Equal(t, correctTestSuggested, species)
	assert.Equal(t, entities.VerificationCorrect, verdict)
	require.NotNil(t, after.OriginalLabelID, "the model's own pick must be recorded")
	assert.Equal(t, before.LabelID, *after.OriginalLabelID)
	assert.Equal(t, before.ModelID, after.ModelID)
	assert.InDelta(t, correctTestConfidence, after.Confidence, 1e-9)
}

func TestWriteSpeciesCorrectionV2_ConfirmsTheSameSpecies(t *testing.T) {
	h, before, offer := newCorrectionFixture(t)

	require.NoError(t, h.writeSpeciesCorrectionV2(t.Context(), before.ID, correctTestOriginal, correctTestOriginal, offer))

	after, species, verdict := readCorrected(t, h, before.ID)
	assert.Equal(t, correctTestOriginal, species)
	assert.Equal(t, entities.VerificationCorrect, verdict)
	assert.Nil(t, after.OriginalLabelID)
}

func TestWriteSpeciesCorrectionV2_RefusesALockedDetection(t *testing.T) {
	h, det, offer := newCorrectionFixture(t)
	require.NoError(t, h.V2Manager.DB().Create(&entities.DetectionLock{DetectionID: det.ID}).Error)

	err := h.writeSpeciesCorrectionV2(t.Context(), det.ID, correctTestOriginal, correctTestOriginal, offer)

	require.ErrorIs(t, err, repository.ErrDetectionLocked)
}
