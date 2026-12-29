package detections

import (
	"io/fs"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/tphakala/birdnet-go/internal/api/v2/apicore"
	"github.com/tphakala/birdnet-go/internal/datastore"
	detectionPkg "github.com/tphakala/birdnet-go/internal/detection"
	"github.com/tphakala/birdnet-go/internal/errors"
)

const (
	// maxBestRecordingSpecies bounds one best-recordings request.
	maxBestRecordingSpecies = 25
	// bestRecordingCandidates is how many candidates are checked on disk per species
	// at first; when all are missing the lookup widens up to maxBestRecordingCandidates.
	bestRecordingCandidates    = 10
	maxBestRecordingCandidates = 250
	// defaultRecordingsPerPage and maxRecordingsPerPage bound the recordings listing.
	defaultRecordingsPerPage = 25
	maxRecordingsPerPage     = 100
)

// WorkspaceBestRecording is the recording shown for a species.
type WorkspaceBestRecording struct {
	ID         uint    `json:"id"`
	Confidence float64 `json:"confidence"`
	Locked     bool    `json:"locked"`
	ModelType  string  `json:"modelType,omitempty"` // drives the spectrogram's frequency range
}

// WorkspaceRecordingResponse is a detection with its model name. The embedded
// DetectionResponse keeps the shape shared components already understand;
// Timestamp is replaced by the store's stored instant.
type WorkspaceRecordingResponse struct {
	DetectionResponse
	ModelName *string `json:"modelName"`
}

// WorkspaceRecordingsResponse is one page of a species' recordings.
type WorkspaceRecordingsResponse struct {
	Data       []WorkspaceRecordingResponse `json:"data"`
	Total      int64                        `json:"total"`
	Page       int                          `json:"page"`
	PerPage    int                          `json:"perPage"`
	TotalPages int                          `json:"totalPages"`
}

// clipAvailable reports whether a clip exists as a non-empty regular file.
func (c *Handler) clipAvailable(clipName string) (bool, error) {
	if c.SFS == nil {
		return false, nil
	}
	clipPath, valid := apicore.NormalizeClipPathStrict(clipName, c.CurrentSettings().Realtime.Audio.Export.Path)
	if !valid || clipPath == "" {
		return false, nil
	}
	info, err := c.SFS.StatRel(clipPath)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return info.Mode().IsRegular() && info.Size() > 0, nil
}

// GetWorkspaceBestRecordings handles GET /api/v2/species-workspace/best-recordings?species=a&species=b.
// Each species maps to its best available recording or null: the highest
// confidence locked detection with an existing clip, else the highest confidence one.
func (c *Handler) GetWorkspaceBestRecordings(ctx echo.Context) error {
	store, err := c.workspaceStore(ctx)
	if store == nil {
		return err
	}
	names := slices.Compact(slices.Sorted(slices.Values(ctx.QueryParams()["species"])))
	if len(names) == 0 || len(names) > maxBestRecordingSpecies {
		return c.HandleError(ctx, nil, "Expected 1 to 25 species", http.StatusBadRequest)
	}
	for _, name := range names {
		if strings.TrimSpace(name) == "" {
			return c.HandleError(ctx, nil, "Empty species name", http.StatusBadRequest)
		}
	}
	queryCtx, cancel := workspaceContext(ctx)
	defer cancel()
	result := make(map[string]*WorkspaceBestRecording, len(names))
	pending := names
	for limit := bestRecordingCandidates; len(pending) > 0; limit *= 5 {
		candidates, err := store.SpeciesWorkspaceCandidates(queryCtx, pending, limit)
		if err != nil {
			return c.HandleError(ctx, err, "Failed to find recordings", http.StatusInternalServerError)
		}
		var widen []string
		for _, name := range pending {
			found, ok, err := c.firstAvailable(candidates[name])
			if err != nil {
				return c.HandleError(ctx, err, "Failed to check recording availability", http.StatusInternalServerError)
			}
			result[name] = found
			// Every candidate was missing on disk and more may exist: look further.
			if !ok && len(candidates[name]) == limit && limit < maxBestRecordingCandidates {
				widen = append(widen, name)
			}
		}
		pending = widen
	}
	return ctx.JSON(http.StatusOK, result)
}

// firstAvailable returns the first candidate whose clip exists; ok is false when none does.
func (c *Handler) firstAvailable(candidates []datastore.SpeciesRecordingCandidate) (rec *WorkspaceBestRecording, ok bool, err error) {
	for _, cand := range candidates {
		available, err := c.clipAvailable(cand.ClipName)
		if err != nil {
			return nil, false, err
		}
		if available {
			return &WorkspaceBestRecording{ID: cand.ID, Confidence: cand.Confidence, Locked: cand.Locked, ModelType: cand.ModelType}, true, nil
		}
	}
	return nil, false, nil
}

// parseRecordingsQuery validates the recordings listing parameters.
func parseRecordingsQuery(ctx echo.Context) (datastore.SpeciesRecordingQuery, int, error) {
	q := datastore.SpeciesRecordingQuery{
		ScientificName: strings.TrimSpace(ctx.QueryParam("species")),
		SortBy:         ctx.QueryParam("sort"),
		LockedOnly:     ctx.QueryParam("locked") == "true",
		Limit:          defaultRecordingsPerPage,
	}
	if q.ScientificName == "" {
		return q, 0, errors.NewStd("species is required")
	}
	switch q.SortBy {
	case "":
		q.SortBy = datastore.SpeciesSortConfidenceDesc
	case datastore.SpeciesSortConfidenceDesc, datastore.SpeciesSortConfidenceAsc,
		datastore.SpeciesSortDateDesc, datastore.SpeciesSortDateAsc:
	default:
		return q, 0, errors.NewStd("invalid sort")
	}
	page := 1
	if raw := ctx.QueryParam("page"); raw != "" {
		p, err := strconv.Atoi(raw)
		if err != nil || p < 1 {
			return q, 0, errors.NewStd("invalid page")
		}
		page = p
	}
	if raw := ctx.QueryParam("perPage"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > maxRecordingsPerPage {
			return q, 0, errors.NewStd("invalid perPage")
		}
		q.Limit = n
	}
	q.Offset = (page - 1) * q.Limit
	return q, page, nil
}

// GetWorkspaceRecordings handles GET /api/v2/species-workspace/recordings.
func (c *Handler) GetWorkspaceRecordings(ctx echo.Context) error {
	store, err := c.workspaceStore(ctx)
	if store == nil {
		return err
	}
	q, page, err := parseRecordingsQuery(ctx)
	if err != nil {
		return c.HandleError(ctx, err, err.Error(), http.StatusBadRequest)
	}
	queryCtx, cancel := workspaceContext(ctx)
	defer cancel()
	recs, total, err := store.SpeciesWorkspaceRecordings(queryCtx, q)
	if err != nil {
		return c.HandleError(ctx, err, "Failed to load recordings", http.StatusInternalServerError)
	}
	weatherCache := make(map[string][]datastore.HourlyWeather)
	out := WorkspaceRecordingsResponse{
		Data:    make([]WorkspaceRecordingResponse, 0, len(recs)),
		Total:   total,
		Page:    page,
		PerPage: q.Limit,
	}
	out.TotalPages = int((total + int64(q.Limit) - 1) / int64(q.Limit))
	for i := range recs {
		rec := &recs[i]
		resp := WorkspaceRecordingResponse{DetectionResponse: c.resultToDetectionResponse(workspaceNoteToResult(rec), true, weatherCache)}
		if !rec.DetectedAt.IsZero() {
			resp.Timestamp = rec.DetectedAt.Format(time.RFC3339)
		}
		if rec.ModelName != "" {
			resp.ModelName = &rec.ModelName
		}
		out.Data = append(out.Data, resp)
	}
	return ctx.JSON(http.StatusOK, out)
}

// workspaceNoteToResult converts a workspace recording row to the detection result that
// resultToDetectionResponse reads. The instant is the stored one when the store records it,
// else it is rebuilt from the row's date and time text in the server's time zone.
func workspaceNoteToResult(rec *datastore.SpeciesWorkspaceRecording) *detectionPkg.Result {
	note := &rec.Note
	timestamp := rec.DetectedAt
	if timestamp.IsZero() {
		timestamp, _ = time.ParseInLocation(time.DateTime, note.Date+" "+note.Time, time.Local)
	}
	result := &detectionPkg.Result{
		ID:        note.ID,
		Timestamp: timestamp,
		AudioSource: detectionPkg.AudioSource{
			ID:          note.Source.ID,
			DisplayName: note.Source.DisplayName,
			SafeString:  note.Source.SafeString,
		},
		BeginTime: note.BeginTime,
		EndTime:   note.EndTime,
		Species: detectionPkg.Species{
			ScientificName: note.ScientificName,
			CommonName:     note.CommonName,
			Code:           note.SpeciesCode,
		},
		Confidence:          note.Confidence,
		ClipName:            note.ClipName,
		SpectrogramClipName: note.SpectrogramClipName,
		ClipSampleRate:      note.ClipSampleRate,
		Unlikely:            note.Unlikely,
		Verified:            note.Verified,
		Locked:              note.Locked,
		Model:               note.Model,
	}
	for _, comment := range note.Comments {
		result.Comments = append(result.Comments, detectionPkg.Comment{
			ID:        comment.ID,
			Entry:     comment.Entry,
			CreatedAt: comment.CreatedAt,
			UpdatedAt: comment.UpdatedAt,
		})
	}
	return result
}
