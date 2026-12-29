// species_workspace.go: types and helpers of the analytics species workspace.
//
// Only the v2 store implements the workspace (internal/datastore/v2only). The legacy
// store does not have it.
package datastore

import (
	"fmt"
	"time"
)

// Species workspace sort orders accepted by SpeciesWorkspaceRecordings.
const (
	SpeciesSortConfidenceDesc = "confidence_desc"
	SpeciesSortConfidenceAsc  = "confidence_asc"
	SpeciesSortDateDesc       = "date_desc"
	SpeciesSortDateAsc        = "date_asc"
)

// SpeciesWorkspaceRow is one species in the workspace inventory. Total counts
// every detection including false positives, which is the population a species
// delete acts on; Locked detections are the ones a delete keeps.
type SpeciesWorkspaceRow struct {
	ScientificName string
	CommonName     string
	SpeciesCode    string
	Total          int64
	Locked         int64
	FirstSeen      time.Time
	LastSeen       time.Time
}

// SpeciesWorkspaceStats holds review counts and the highest confidence among
// non-false-positive detections that have a recording.
type SpeciesWorkspaceStats struct {
	ScientificName string
	Correct        int64
	FalsePositive  int64
	MaxConfidence  *float64
}

// SpeciesRecordingCandidate is a detection that may provide the species' best
// recording. The API checks that the clip exists before choosing it.
type SpeciesRecordingCandidate struct {
	ID         uint
	Confidence float64
	ClipName   string
	Locked     bool
	ModelType  string // type of the detecting model, e.g. "bat"
}

// SpeciesRecordingQuery selects one page of a species' recordings.
type SpeciesRecordingQuery struct {
	ScientificName string
	SortBy         string
	LockedOnly     bool
	Limit          int
	Offset         int
}

// SpeciesWorkspaceRecording is a detection plus the metadata the workspace shows
// that Note does not carry.
type SpeciesWorkspaceRecording struct {
	Note       Note
	DetectedAt time.Time
	ModelName  string // empty when the model is not recorded
}

// DeletedDetection is a detection removed by a species delete chunk.
type DeletedDetection struct {
	ID       uint
	ClipName string
}

// SpeciesDeleteChunk is the result of deleting one chunk of a species' unlocked
// detections. Locked and Reassigned count candidates that were kept because they
// were locked, or moved to another species, between selection and deletion.
// Remaining is the number of unlocked detections of the species still stored.
type SpeciesDeleteChunk struct {
	Deleted    []DeletedDetection
	Locked     int
	Reassigned int
	Remaining  int64
}

// SpeciesSortClause maps a workspace sort to an ORDER BY using the given column
// expressions. Unknown values fall back to confidence descending.
func SpeciesSortClause(sortBy, confidenceCol, timeCol, idCol string) string {
	switch sortBy {
	case SpeciesSortConfidenceAsc:
		return fmt.Sprintf("%s ASC, %s ASC", confidenceCol, idCol)
	case SpeciesSortDateDesc:
		return fmt.Sprintf("%s DESC, %s DESC", timeCol, idCol)
	case SpeciesSortDateAsc:
		return fmt.Sprintf("%s ASC, %s ASC", timeCol, idCol)
	default:
		return fmt.Sprintf("%s DESC, %s DESC", confidenceCol, idCol)
	}
}

// MergeSpeciesCandidates puts locked candidates first, then the rest, without duplicates.
func MergeSpeciesCandidates(locked, top []SpeciesRecordingCandidate, limit int) []SpeciesRecordingCandidate {
	out := make([]SpeciesRecordingCandidate, 0, min(limit, len(locked)+len(top)))
	seen := make(map[uint]struct{}, len(locked)+len(top))
	for _, list := range [][]SpeciesRecordingCandidate{locked, top} {
		for _, c := range list {
			if _, dup := seen[c.ID]; dup || len(out) >= limit {
				continue
			}
			seen[c.ID] = struct{}{}
			out = append(out, c)
		}
	}
	return out
}
