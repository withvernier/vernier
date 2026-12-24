package reports

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/projectid"
)

const (
	maxTraceImportEpisodes  = 12
	MaxTraceImportBodyBytes = maxTraceImportEpisodes*(coordinator.MaxEpisodeTraceBytes+1024) + 1024
)

var (
	traceImportHashPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
	errTraceImportObject   = errors.New("invalid trace import object")
)

type TraceImportRequest struct {
	RepoHash string               `json:"repo_hash" pattern:"^[0-9a-f]{64}$" doc:"Canonical local repository hash"`
	Episodes []TraceImportEpisode `json:"episodes" minItems:"1" maxItems:"12"`
}

type TraceImportEpisode struct {
	Source        string           `json:"source" enum:"codex,agy,claude,cursor,opencode"`
	ObservedAt    time.Time        `json:"observed_at"`
	SessionIDHash string           `json:"session_id_hash,omitempty" pattern:"^([0-9a-f]{64})?$"`
	Trace         traceImportTrace `json:"trace" doc:"Canonical scrubbed EpisodeTrace JSON, up to 8192 bytes"`
}

// Keep the incoming trace bytes intact for the coordinator's canonical validator.
type traceImportTrace struct {
	json.RawMessage
}

func (traceImportTrace) Schema(r huma.Registry) *huma.Schema {
	return r.Schema(reflect.TypeFor[coordinator.EpisodeTrace](), true, "")
}

type TraceImportResult struct {
	Imported   int `json:"imported"`
	Duplicates int `json:"duplicates"`
}

func (e *TraceImportEpisode) UnmarshalJSON(raw []byte) error {
	return decodeTraceImportObject(raw, map[string]any{
		"source": &e.Source, "observed_at": &e.ObservedAt, "session_id_hash": &e.SessionIDHash, "trace": &e.Trace,
	})
}

// Reject unknown and repeated envelope fields, including alternate spellings.
// The trace object is checked separately against its canonical bytes.
func decodeTraceImportObject(raw []byte, fields map[string]any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return errTraceImportObject
	}
	for dec.More() {
		token, err := dec.Token()
		if err != nil {
			return errTraceImportObject
		}
		key, ok := token.(string)
		field, found := fields[key]
		if !ok || !found || dec.Decode(field) != nil {
			return errTraceImportObject
		}
		delete(fields, key)
	}
	if token, err := dec.Token(); err != nil || token != json.Delim('}') ||
		len(bytes.TrimSpace(raw[dec.InputOffset():])) != 0 {
		return errTraceImportObject
	}
	return nil
}

// ImportTraceBatch checks the selected checkout and the whole batch before beginning a write.
func ImportTraceBatch(ctx context.Context, db *pgxpool.Pool, repoPath, projectID string, raw []byte) (TraceImportResult, error) {
	if len(raw) > MaxTraceImportBodyBytes {
		return TraceImportResult{}, deskkit.StatusError(http.StatusRequestEntityTooLarge, "Trace import exceeds the request byte limit.")
	}
	var repoHash string
	var episodes []json.RawMessage
	if err := decodeTraceImportObject(raw, map[string]any{"repo_hash": &repoHash, "episodes": &episodes}); err != nil ||
		!traceImportHashPattern.MatchString(repoHash) {
		return TraceImportResult{}, deskkit.BadRequest("Invalid trace import request.")
	}
	if len(episodes) > maxTraceImportEpisodes {
		return TraceImportResult{}, deskkit.StatusError(http.StatusRequestEntityTooLarge, "Trace import exceeds the episode count limit.")
	}
	if len(episodes) == 0 {
		return TraceImportResult{}, deskkit.BadRequest("At least one episode is required.")
	}
	if err := verifyTraceImportRepo(repoPath, repoHash); err != nil {
		return TraceImportResult{}, err
	}
	entries := make([]dbgen.InsertImportedEpisodeParams, 0, len(episodes))
	for _, rawEpisode := range episodes {
		var episode TraceImportEpisode
		if err := json.Unmarshal(rawEpisode, &episode); err != nil {
			return TraceImportResult{}, deskkit.BadRequest("Invalid trace import request.")
		}
		if err := validateTraceImportEpisode(episode); err != nil {
			return TraceImportResult{}, err
		}
		entries = append(entries, dbgen.InsertImportedEpisodeParams{
			DeskProjectID:  projectID,
			Source:         episode.Source,
			SessionIDHash:  episode.SessionIDHash,
			ObservedAt:     episode.ObservedAt.UTC(),
			CanonicalTrace: string(episode.Trace.RawMessage),
		})
	}
	if db == nil || projectID == "" {
		return TraceImportResult{}, deskkit.ServiceUnavailable("Trace import storage is unavailable.")
	}
	return storeTraceImportBatch(ctx, db, entries)
}

func verifyTraceImportRepo(repoPath, clientHash string) error {
	root, inGit := projectid.Resolve(repoPath)
	if !inGit {
		return deskkit.Conflict("Desk has no verified local checkout.")
	}
	if _, ok := projectid.WorktreeRoot(projectid.CleanPath(repoPath)); !ok {
		return deskkit.Conflict("Desk has no verified local checkout.")
	}
	if projectid.Hash(root) != clientHash {
		return deskkit.Conflict("Repository identity does not match the selected Desk checkout.")
	}
	return nil
}

func validateTraceImportEpisode(episode TraceImportEpisode) error {
	switch episode.Source {
	case "codex", "agy", "claude", "cursor", "opencode":
	default:
		return deskkit.BadRequest("Invalid episode source.")
	}
	if episode.SessionIDHash != "" && !traceImportHashPattern.MatchString(episode.SessionIDHash) {
		return deskkit.BadRequest("Invalid episode session hash.")
	}
	observed := episode.ObservedAt.UTC()
	if observed.IsZero() || observed.Year() < 1 || observed.Year() > 9999 {
		return deskkit.BadRequest("Invalid episode observation time.")
	}
	if len(episode.Trace.RawMessage) > coordinator.MaxEpisodeTraceBytes {
		return deskkit.StatusError(http.StatusRequestEntityTooLarge, "Episode trace exceeds the byte limit.")
	}
	if _, err := coordinator.ValidateImportedEpisodeJSON(episode.Trace.RawMessage); err != nil {
		return deskkit.BadRequest("Invalid canonical episode trace.")
	}
	return nil
}

func storeTraceImportBatch(ctx context.Context, db *pgxpool.Pool, entries []dbgen.InsertImportedEpisodeParams) (TraceImportResult, error) {
	// Acquire deduplication keys in a consistent order across concurrent batches.
	// Preserve the first episode's metadata when the same key occurs twice.
	slices.SortStableFunc(entries, func(a, b dbgen.InsertImportedEpisodeParams) int {
		if order := cmp.Or(cmp.Compare(a.Source, b.Source), cmp.Compare(a.SessionIDHash, b.SessionIDHash)); order != 0 || a.SessionIDHash != "" {
			return order
		}
		return cmp.Compare(a.CanonicalTrace, b.CanonicalTrace)
	})
	var result TraceImportResult
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		for _, entry := range entries {
			rows, err := q.InsertImportedEpisode(ctx, entry)
			if err != nil {
				return err
			}
			result.Imported += int(rows)
		}
		return nil
	})
	if err != nil {
		return TraceImportResult{}, deskkit.Internal("Could not store imported episodes.")
	}
	result.Duplicates = len(entries) - result.Imported
	return result, nil
}
