// species_consensus.go exposes the per-model species support, model-family and
// taxonomic-class lookups used by the processor's first-daily-detection
// consensus rule for both birds and bats. All of it is read-only queries over
// data the orchestrator and the genus taxonomy already hold; nothing here
// participates in inference.
package classifier

import (
	"slices"
	"strings"

	"github.com/tphakala/birdnet-go/internal/conf"
	"github.com/tphakala/birdnet-go/internal/datastore/v2/entities"
	"github.com/tphakala/birdnet-go/internal/detection"
)

// avesClass is the genus taxonomy class name for birds.
const avesClass = "Aves"

// IsBirdSpecies reports whether scientificName belongs to class Aves according to
// the embedded genus taxonomy.
//
// known is false when the taxonomy does not list the taxon, which callers must treat as
// "cannot be evaluated reliably" rather than as "not a bird": the bat classifier's
// labels and Perch's non-species sound classes both land there, as does any
// species the taxonomy has not catalogued.
func IsBirdSpecies(scientificName string) (isBird, known bool) {
	key := canonicalSpeciesKey(scientificName)
	if key == "" {
		return false, false
	}
	db, err := LoadTaxonomyDatabase()
	if err != nil {
		return false, false
	}
	// Try the reported name first: the taxonomy lists some species only under the
	// name the models use, not under its OpenFauna alias.
	_, genus, found := db.LookupGenusByScientificName(detection.ExtractScientificName(scientificName))
	if !found {
		_, genus, found = db.LookupGenusByScientificName(key)
	}
	if !found || genus.Class == "" {
		return false, false
	}
	return strings.EqualFold(genus.Class, avesClass), true
}

// IsBirdCapableModel reports whether a model classifies birds. It reuses the
// model-type resolution the v2 datastore already uses to stamp a detection's
// taxonomic class, so a future model is classified by the same rule rather than
// by an allow-list here that it would silently fall out of.
//
// An unknown model ID resolves to the BirdNET default, i.e. bird-capable. This
// also reports true for a multi-taxa model (Perch, BirdNET v3.0+): it predicts
// birds alongside other taxa, so it is a valid peer for bird confirmation.
func IsBirdCapableModel(modelID string) bool {
	return resolveModelFamily(modelID) != entities.ModelTypeBat
}

// IsBatCapableModel reports whether a model classifies bats. Unlike the
// multi-taxa models bird confirmation also accepts, a bat model's label set is
// exclusively bat species, so this is also a definitive "scientificName is a
// bat species" signal: no taxonomy lookup can tell that apart from a species
// the taxonomy simply has not catalogued (see IsBirdSpecies), but the model that
// produced the detection can.
func IsBatCapableModel(modelID string) bool {
	return resolveModelFamily(modelID) == entities.ModelTypeBat
}

// resolveModelFamily is the shared model-type lookup IsBirdCapableModel and
// IsBatCapableModel are both defined in terms of, so the two can never disagree
// about a given model ID.
func resolveModelFamily(modelID string) entities.ModelType {
	info := DetectionModelInfoForID(modelID)
	return detection.ResolveModelType(info.Name, info.Version)
}

// SpeciesSharedByBirdModels reports whether at least minModels bird-capable
// models are active and every one of them can report scientificName: it is in the
// model's labels and survives the range filter for that model. It is the
// "could a second model realistically have confirmed this?" test.
//
// species is the snapshot ModelSpecies returned; taking it as a parameter keeps
// this free of model and orchestrator locks, so it is safe under the caller's own
// locks. Fetch the snapshot before taking those, as ModelSpecies requires.
//
// restrictTo, when non-nil, narrows the answer to that set of model IDs — the
// processor passes the models actually analysing the audio source, since a model
// that never sees the source can never confirm a detection on it. A nil
// restrictTo considers every loaded model.
//
// Anything that cannot be evaluated (no snapshot, unusable species name, a model
// without a live instance or labels) counts as not shared.
func (o *Orchestrator) SpeciesSharedByBirdModels(species *ModelSpecies, settings *conf.Settings, scientificName string, restrictTo []string, minModels int) bool {
	return o.speciesSharedByModelFamily(species, settings, scientificName, restrictTo, minModels, IsBirdCapableModel)
}

// SpeciesSharedByBatModels is SpeciesSharedByBirdModels' bat-capable
// counterpart, for the same consensus rule applied to a bat detection.
func (o *Orchestrator) SpeciesSharedByBatModels(species *ModelSpecies, settings *conf.Settings, scientificName string, restrictTo []string, minModels int) bool {
	return o.speciesSharedByModelFamily(species, settings, scientificName, restrictTo, minModels, IsBatCapableModel)
}

// speciesSharedByModelFamily is SpeciesSharedByBirdModels and
// SpeciesSharedByBatModels' shared implementation, parameterized on which
// models are eligible peers.
func (o *Orchestrator) speciesSharedByModelFamily(species *ModelSpecies, settings *conf.Settings, scientificName string, restrictTo []string, minModels int, eligible func(string) bool) bool {
	if o == nil || species == nil {
		return false
	}
	key := canonicalSpeciesKey(scientificName)
	if key == "" {
		return false
	}
	peers := 0
	for id := range species.sets {
		// IsModelActive reads an atomic, not o.mu.
		if !eligible(id) || !o.IsModelActive(id) {
			continue
		}
		if restrictTo != nil && !slices.Contains(restrictTo, id) {
			continue
		}
		// One model that cannot report the species settles it.
		if !species.Knows(id, key) || !PassesRangeFilter(id, settings, scientificName) {
			return false
		}
		peers++
	}
	return peers >= minModels
}
