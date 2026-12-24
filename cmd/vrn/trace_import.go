package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/coordinator"
)

type TraceCmd struct {
	Import TraceImportCmd `cmd:"" help:"Import scrubbed episodes from local agent logs into the selected Desk project."`
}

type TraceImportCmd struct {
	Source string `required:"" enum:"codex,agy,claude,cursor,opencode,auto" help:"Log source (codex, agy, claude, cursor, opencode, or auto)."`
}

type traceImportAdapter struct {
	name string
	root func(home string) string
	read func(context.Context, traceImportScope, string) (traceJSONLBatch, error)
}

var traceImportAdapters = []traceImportAdapter{
	{"codex", func(home string) string {
		return traceImportRoot("CODEX_HOME", filepath.Join(home, ".codex"))
	}, importCodexTraceSessions},
	{"agy", func(home string) string {
		return filepath.Join(home, ".gemini", "antigravity-cli")
	}, importAgyTraceSessions},
	{"claude", func(home string) string {
		return filepath.Join(traceImportRoot("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude")), "projects")
	}, importClaudeTraceSessions},
	{"cursor", traceImportCursorRoot, importCursorTraceSessions},
	{"opencode", func(home string) string {
		return filepath.Join(traceImportRoot("XDG_DATA_HOME", filepath.Join(home, ".local", "share")), "opencode")
	}, importOpenCodeTraceSessions},
}

func traceImportRoot(key, fallback string) string {
	if path := os.Getenv(key); filepath.IsAbs(path) {
		return path
	}
	return fallback
}

func traceImportCursorRoot(home string) string {
	var config string
	switch runtime.GOOS {
	case "darwin":
		config = filepath.Join(home, "Library", "Application Support")
	case "windows":
		config = traceImportRoot("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	default:
		config = traceImportRoot("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	}
	return filepath.Join(config, "Cursor", "User")
}

func (c *TraceImportCmd) Run(env *ctxRunEnv) error {
	return runTraceImport(env, c.Source, traceImportAdapters)
}

func runTraceImport(env *ctxRunEnv, source string, adapters []traceImportAdapter) error {
	if env.target.Remote {
		return errors.New("Trace import requires a local Desk.")
	}
	checkout, err := os.Getwd()
	if err != nil {
		return errors.New("Could not verify the current Git checkout.")
	}
	scope, err := newTraceImportScope(env.ctx, checkout)
	if err != nil {
		return errors.New("Trace import requires a verified Git checkout.")
	}
	client, err := env.deskClient("operator")
	if err != nil {
		return errors.New("Could not resolve the local Desk.")
	}
	defer client.Close()
	repoHash := deskclient.RepoRootHash(scope.repo.projectRoot)
	project, err := verifyTraceImportDesk(env.ctx, &client, repoHash)
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return errors.New("Could not locate local agent log directories.")
	}
	episodes, skipped := collectTraceImportEpisodes(env.ctx, env.out, scope, home, source, adapters)
	sent, err := sendTraceImportEpisodes(env.ctx, &client, repoHash, project, episodes)
	if err != nil {
		fmt.Fprintf(env.out, "Trace import: %d imported, %d duplicates, %d skipped, %d unconfirmed.\n",
			sent.Imported, sent.Duplicates, skipped, len(episodes)-sent.Imported-sent.Duplicates)
		return fmt.Errorf("%w Rerun the same command after resolving the error. Desk deduplicates previously stored episodes.", err)
	}
	_, err = fmt.Fprintf(env.out, "Trace import: %d imported, %d duplicates, %d skipped.\n", sent.Imported, sent.Duplicates, skipped)
	return err
}

func verifyTraceImportDesk(ctx context.Context, client *deskclient.Client, repoHash string) (string, error) {
	res, err := client.DoDeskOnce(ctx, http.MethodGet, "/api/auth/me", nil, "")
	switch {
	case errors.Is(err, deskclient.ErrProjectIsolationMismatch):
		return "", errTraceImportBinding
	case err != nil:
		return "", errors.New("Could not connect to the selected local Desk.")
	}
	defer res.Body.Close()
	project := strings.TrimSpace(res.Header.Get(deskclient.HeaderProjectID))
	if !matchesTraceImportDesk(res, repoHash, project) ||
		(client.ProjectID != "" && !strings.EqualFold(client.ProjectID, project)) {
		return "", errTraceImportBinding
	}
	var caller struct {
		Authenticated bool   `json:"authenticated"`
		Mode          string `json:"mode"`
		Role          string `json:"role"`
	}
	if res.StatusCode != http.StatusOK || readTraceImportResponse(res.Body, &caller) != nil ||
		!caller.Authenticated || caller.Mode != "local" {
		return "", errTraceImportOperator
	}
	switch caller.Role {
	case "operator", "admin", "maintainer", "member", "viewer":
		return project, nil
	default:
		return "", errTraceImportOperator
	}
}

var (
	errTraceImportBinding  = errors.New("The selected Desk binding does not match the current Git repository and project.")
	errTraceImportOperator = errors.New("Trace import requires a verified local Desk operator.")
	traceImportDigest      = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func matchesTraceImportDesk(res *http.Response, repoHash, project string) bool {
	return project != "" && strings.EqualFold(project, strings.TrimSpace(res.Header.Get(deskclient.HeaderProjectID))) &&
		strings.EqualFold(repoHash, strings.TrimSpace(res.Header.Get(deskclient.HeaderRepoHash)))
}

type traceImportEpisode struct {
	Source        string          `json:"source"`
	ObservedAt    time.Time       `json:"observed_at"`
	SessionIDHash string          `json:"session_id_hash,omitempty"`
	Trace         json.RawMessage `json:"trace"`
}

type traceImportRequest struct {
	RepoHash string               `json:"repo_hash"`
	Episodes []traceImportEpisode `json:"episodes"`
}

type traceImportResult struct {
	Imported   int `json:"imported"`
	Duplicates int `json:"duplicates"`
}

func collectTraceImportEpisodes(ctx context.Context, out io.Writer, scope traceImportScope, home, source string,
	adapters []traceImportAdapter,
) ([]traceImportEpisode, int) {
	var episodes []traceImportEpisode
	var skipped int
	for _, adapter := range adapters {
		if ctx.Err() != nil {
			break
		}
		if source != "auto" && adapter.name != source {
			continue
		}
		batch, err := adapter.read(ctx, scope, adapter.root(home))
		if err != nil {
			batch.add(traceJSONLEpisode{}, err)
		}
		slices.SortStableFunc(batch.Episodes, func(a, b traceJSONLEpisode) int {
			return strings.Compare(a.SessionDigest, b.SessionDigest)
		})
		for _, candidate := range batch.Episodes {
			if episode, ok := sanitizeTraceImportEpisode(adapter.name, candidate); ok {
				episodes = append(episodes, episode)
			} else {
				batch.add(traceJSONLEpisode{}, traceImportPayloadUnavailable)
			}
		}
		skipped += reportTraceImportSkips(out, adapter.name, batch.Skipped)
	}
	return episodes, skipped
}

func sanitizeTraceImportEpisode(source string, candidate traceJSONLEpisode) (traceImportEpisode, bool) {
	when := candidate.ObservedAt.UTC()
	if when.IsZero() || when.Year() < 1 || when.Year() > 9999 ||
		(candidate.SessionDigest != "" && !traceImportDigest.MatchString(candidate.SessionDigest)) {
		return traceImportEpisode{}, false
	}
	raw, err := candidate.Trace.MarshalCompactJSON()
	if err != nil {
		return traceImportEpisode{}, false
	}
	if trace, err := coordinator.ValidateImportedEpisodeJSON(raw); err != nil || trace.TotalSteps == 0 {
		return traceImportEpisode{}, false
	}
	return traceImportEpisode{Source: source, ObservedAt: when, SessionIDHash: candidate.SessionDigest, Trace: raw}, true
}

func reportTraceImportSkips(out io.Writer, source string, counts map[traceImportSkip]int) int {
	var total, known int
	for _, count := range counts {
		total += count
	}
	// List only known codes. Adapter or input errors may contain local data.
	for _, reason := range []traceImportSkip{
		traceImportBatchLimit, traceImportCheckoutUnverified, traceImportNoEvidence, traceImportOwnershipConflict,
		traceImportOwnershipMalformed, traceImportOwnershipMissing, traceImportOwnershipOversized,
		traceImportPayloadUnavailable, traceImportRepositoryMismatch, traceImportSourceUnavailable,
		traceImportSQLiteSnapshot, traceImportSQLiteUnsupported,
	} {
		if count := counts[reason]; count > 0 {
			fmt.Fprintf(out, "Skipped %s: %s (%d).\n", source, reason, count)
			known += count
		}
	}
	if unknown := total - known; unknown > 0 {
		fmt.Fprintf(out, "Skipped %s: unknown_reason (%d).\n", source, unknown)
	}
	return total
}

// The Desk route accepts at most 12 compact episodes per atomic batch.
const traceImportBatchSize = 12

func sendTraceImportEpisodes(ctx context.Context, client *deskclient.Client, repoHash, project string,
	episodes []traceImportEpisode,
) (traceImportResult, error) {
	var sent traceImportResult
	for batch := range slices.Chunk(episodes, traceImportBatchSize) {
		result, err := postTraceImportBatch(ctx, client, repoHash, project, batch)
		if err != nil {
			return sent, err
		}
		sent.Imported += result.Imported
		sent.Duplicates += result.Duplicates
	}
	if ctx.Err() != nil {
		return sent, errors.New("Trace import was interrupted.")
	}
	return sent, nil
}

func postTraceImportBatch(ctx context.Context, client *deskclient.Client, repoHash, project string,
	batch []traceImportEpisode,
) (traceImportResult, error) {
	raw, err := json.Marshal(traceImportRequest{RepoHash: repoHash, Episodes: batch})
	if err != nil {
		return traceImportResult{}, errors.New("Could not encode the scrubbed episodes.")
	}
	// Keep requests on the preflighted endpoint and let Desk deduplicate on reruns.
	res, err := client.DoDeskOnce(ctx, http.MethodPost, "/api/trace/import", raw, "")
	switch {
	case errors.Is(err, deskclient.ErrProjectIsolationMismatch):
		return traceImportResult{}, errTraceImportBinding
	case err != nil:
		return traceImportResult{}, errors.New("Could not confirm the trace import batch with Desk.")
	}
	defer res.Body.Close()
	if !matchesTraceImportDesk(res, repoHash, project) || res.StatusCode == http.StatusConflict {
		return traceImportResult{}, errTraceImportBinding
	}
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		return traceImportResult{}, errTraceImportOperator
	}
	if res.StatusCode != http.StatusOK {
		return traceImportResult{}, fmt.Errorf("Desk rejected the trace import batch (HTTP %d).", res.StatusCode)
	}
	var result traceImportResult
	if readTraceImportResponse(res.Body, &result) != nil || result.Imported < 0 ||
		result.Imported > len(batch) || result.Duplicates != len(batch)-result.Imported {
		return traceImportResult{}, errors.New("Desk returned invalid trace import counts.")
	}
	return result, nil
}

func readTraceImportResponse(body io.Reader, dst any) error {
	const maxResponse = 16 << 10
	raw, err := io.ReadAll(io.LimitReader(body, maxResponse+1))
	if err != nil || len(raw) > maxResponse {
		return errors.New("Could not read the bounded Desk response.")
	}
	return json.Unmarshal(raw, dst)
}
