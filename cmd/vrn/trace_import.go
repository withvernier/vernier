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
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/coordinator"
	"vernier/internal/gitcheck"
	"vernier/internal/projectid"
)

type TraceCmd struct {
	Import TraceImportCmd `cmd:"" help:"Import scrubbed episodes from local agent logs into the selected Desk project."`
}

type TraceImportCmd struct {
	Source string `required:"" enum:"codex,agy,claude,cursor,opencode,auto" help:"Log source (codex, agy, claude, cursor, opencode, or auto)."`
}

const maxTraceImportCheckoutPath = 4096

type traceImportSourceBatch struct {
	Source   string               `json:"source"`
	Episodes []traceImportEpisode `json:"episodes,omitempty"`
	Skipped  map[string]int       `json:"skipped,omitempty"`
}

type traceImportCollector func(ctx context.Context, checkout, home, source string) ([]traceImportSourceBatch, error)

func (c *TraceImportCmd) Run(env *ctxRunEnv) error {
	return runTraceImport(env, c.Source, collectTraceImportViaPlugin)
}

func runTraceImport(env *ctxRunEnv, source string, collect traceImportCollector) error {
	if env.target.Remote {
		return errors.New("Trace import requires a local Desk.")
	}
	checkout, err := os.Getwd()
	if err != nil {
		return errors.New("Could not verify the current Git checkout.")
	}
	projectRoot, err := resolveVerifiedTraceCheckout(env.ctx, checkout)
	if err != nil {
		return errors.New("Trace import requires a verified Git checkout.")
	}
	client, err := env.deskClient("operator")
	if err != nil {
		return errors.New("Could not resolve the local Desk.")
	}
	defer client.Close()
	repoHash := deskclient.RepoRootHash(projectRoot)
	project, err := verifyTraceImportDesk(env.ctx, &client, repoHash)
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return errors.New("Could not locate local agent log directories.")
	}
	if collect == nil {
		collect = collectTraceImportViaPlugin
	}
	batches, err := collect(env.ctx, checkout, home, source)
	if err != nil {
		return err
	}
	episodes, skipped := sanitizeTraceImportBatches(env.out, batches)
	sent, err := sendTraceImportEpisodes(env.ctx, &client, repoHash, project, episodes)
	if err != nil {
		fmt.Fprintf(env.out, "Trace import: %d imported, %d duplicates, %d skipped, %d unconfirmed.\n",
			sent.Imported, sent.Duplicates, skipped, len(episodes)-sent.Imported-sent.Duplicates)
		return fmt.Errorf("%w Rerun the same command after resolving the error. Desk deduplicates previously stored episodes.", err)
	}
	_, err = fmt.Fprintf(env.out, "Trace import: %d imported, %d duplicates, %d skipped.\n", sent.Imported, sent.Duplicates, skipped)
	return err
}

func resolveVerifiedTraceCheckout(ctx context.Context, path string) (string, error) {
	if !validTraceCheckoutPath(path) {
		return "", errors.New("invalid checkout path")
	}
	dir, err := filepath.EvalSymlinks(path)
	if err != nil || !validTraceCheckoutPath(dir) {
		return "", errors.New("could not resolve checkout path")
	}
	projectRoot, ok := projectid.Resolve(dir) //nolint:contextcheck // projectid.Resolve takes no context
	if !ok {
		return "", errors.New("checkout is outside a Git repository")
	}
	out, err := gitcheck.DirRaw(ctx, dir, "rev-parse", "--path-format=absolute", "--is-inside-work-tree", "--git-common-dir")
	inside, common, found := strings.Cut(strings.TrimSuffix(out, "\n"), "\n")
	if err != nil || !found || inside != "true" || !validTraceCheckoutPath(common) {
		return "", errors.New("could not verify Git work tree")
	}
	common, err = filepath.EvalSymlinks(common)
	if err != nil || !validTraceCheckoutPath(common) {
		return "", errors.New("could not resolve Git common dir")
	}
	return projectRoot, nil
}

func validTraceCheckoutPath(path string) bool {
	return len(path) <= maxTraceImportCheckoutPath && utf8.ValidString(path) &&
		filepath.IsAbs(path) && filepath.Clean(path) == path && strings.TrimSpace(path) == path &&
		strings.IndexFunc(path, unicode.IsControl) == -1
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

var knownTraceImportSkipReasons = []string{
	"batch_limit", "checkout_unverified", "no_tool_evidence", "ownership_conflict",
	"ownership_malformed", "ownership_missing", "ownership_oversized",
	"payload_unavailable", "repository_mismatch", "source_unavailable",
	"sqlite_snapshot_unavailable", "sqlite_schema_unsupported",
}

func sanitizeTraceImportBatches(out io.Writer, batches []traceImportSourceBatch) ([]traceImportEpisode, int) {
	var episodes []traceImportEpisode
	var skipped int
	for _, batch := range batches {
		counts := make(map[string]int, len(batch.Skipped))
		for reason, count := range batch.Skipped {
			if count > 0 {
				counts[reason] += count
			}
		}
		sorted := slices.Clone(batch.Episodes)
		slices.SortStableFunc(sorted, func(a, b traceImportEpisode) int {
			return strings.Compare(a.SessionIDHash, b.SessionIDHash)
		})
		for _, candidate := range sorted {
			if ep, ok := sanitizeTraceImportWireEpisode(batch.Source, candidate); ok {
				episodes = append(episodes, ep)
			} else {
				counts["payload_unavailable"]++
			}
		}
		skipped += reportTraceImportSkips(out, batch.Source, counts)
	}
	return episodes, skipped
}

func sanitizeTraceImportWireEpisode(source string, candidate traceImportEpisode) (traceImportEpisode, bool) {
	when := candidate.ObservedAt.UTC()
	if when.IsZero() || when.Year() < 1 || when.Year() > 9999 ||
		(candidate.SessionIDHash != "" && !traceImportDigest.MatchString(candidate.SessionIDHash)) {
		return traceImportEpisode{}, false
	}
	trace, err := coordinator.ValidateImportedEpisodeJSON(candidate.Trace)
	if err != nil || trace.TotalSteps == 0 {
		return traceImportEpisode{}, false
	}
	return traceImportEpisode{
		Source:        source,
		ObservedAt:    when,
		SessionIDHash: candidate.SessionIDHash,
		Trace:         candidate.Trace,
	}, true
}

func reportTraceImportSkips(out io.Writer, source string, counts map[string]int) int {
	var total, known int
	for _, count := range counts {
		total += count
	}
	// List only known codes. Plugin or input errors may contain local data.
	for _, reason := range knownTraceImportSkipReasons {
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
