package coordination

import (
	"context"
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"

	"vernier/internal/coordinator"
	"vernier/internal/gitcheck/gitcmd"
)

const (
	episodeRetrospectiveKey      = "episode_retrospective"
	episodeRetrospectiveVersion  = 1
	maxEpisodeRetrospectiveBytes = coordinator.MaxEpisodeTraceBytes
	maxRetrospectivePathBytes    = 512
)

// Keep the first finalized projection stable across retries, even after worktree cleanup.
type dispatchEpisodeRetrospective struct {
	once sync.Once
	raw  json.RawMessage
}

// episodeRetrospective is an additive ledger field with an independent schema and byte budget.
type episodeRetrospective struct {
	SchemaVersion      int                          `json:"schema_version"`
	TraceSchemaVersion int                          `json:"trace_schema_version"`
	RunID              int64                        `json:"run_id,omitempty"`
	DispatchID         int64                        `json:"dispatch_id,omitempty"`
	BaseSHA            string                       `json:"base_sha,omitempty"`
	HeadSHA            string                       `json:"head_sha,omitempty"`
	Coverage           string                       `json:"coverage"`
	TotalSteps         int                          `json:"total_steps"`
	TestRunsFailed     int                          `json:"test_runs_failed"`
	TurningPoints      []retrospectiveTurningPoint  `json:"turning_points,omitempty"`
	TestArcs           []retrospectiveTestArc       `json:"test_arcs,omitempty"`
	AbandonedEdits     []retrospectiveAbandonedEdit `json:"abandoned_edits,omitempty"`
	FinalDiffFiles     []string                     `json:"final_diff_files,omitempty"`
	Truncated          bool                         `json:"truncated,omitempty"`
}

type retrospectiveTurningPoint struct {
	ID      string                `json:"id,omitempty"`
	Step    int                   `json:"step"`
	Kind    string                `json:"kind"`
	Code    string                `json:"code,omitempty"`
	Repeat  int                   `json:"repeat,omitempty"`
	Paths   []string              `json:"paths,omitempty"`
	Failure *retrospectiveFailure `json:"failure,omitempty"`
}

type retrospectiveTestArc struct {
	FailTP        string                `json:"fail_tp,omitempty"`
	PassTP        string                `json:"pass_tp,omitempty"`
	Status        string                `json:"status"`
	PivotKind     string                `json:"pivot_kind,omitempty"`
	Failure       *retrospectiveFailure `json:"failure,omitempty"`
	EditsBefore   []string              `json:"edits_before,omitempty"`
	NewReadsAfter []string              `json:"new_reads_after,omitempty"`
	EditsAfter    []string              `json:"edits_after,omitempty"`
	DeniesInArc   int                   `json:"denies_in_arc,omitempty"`
	Attempts      int                   `json:"attempts"`
}

type retrospectiveFailure struct {
	Kind        string   `json:"failure_kind,omitempty"`
	ExitCode    *int     `json:"exit_code,omitempty"`
	FailedTests []string `json:"failed_tests,omitempty"`
}

type retrospectiveAbandonedEdit struct {
	Path        string `json:"path,omitempty"`
	Kind        string `json:"kind"`
	WriteOps    int    `json:"write_ops"`
	AfterFailTP string `json:"after_fail_tp,omitempty"`
}

func (ad *ActiveDispatch) withEpisodeRetrospective(ledger json.RawMessage) json.RawMessage {
	trace, ok := ad.FinalizedEpisode()
	if !ok {
		return ledger
	}
	retained := &ad.telemetry.retrospective
	retained.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), episodeFinalizeGitTimeout)
		defer cancel()
		base, head, paths := verifyRetrospectivePaths(ctx, ad.episodeGitDir(), ad.baseSHA, trace)
		p := projectEpisodeRetrospective(trace, paths)
		p.BaseSHA, p.HeadSHA = base, head
		p.RunID, p.DispatchID = max(ad.workRunID, 0), max(ad.id, 0)
		retained.raw = p.marshalBounded()
	})
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(ledger, &fields); err != nil || fields == nil || len(retained.raw) == 0 {
		return ledger
	}
	fields[episodeRetrospectiveKey] = retained.raw
	raw, err := json.Marshal(fields)
	if err != nil {
		return ledger
	}
	return raw
}

func projectEpisodeRetrospective(trace coordinator.EpisodeTrace, verified map[string]bool) episodeRetrospective {
	p := episodeRetrospective{
		SchemaVersion: episodeRetrospectiveVersion, TraceSchemaVersion: trace.SchemaVersion,
		Coverage: trace.Coverage, TotalSteps: trace.TotalSteps,
		TestRunsFailed: trace.TestRunsFailed, Truncated: trace.Truncated,
		FinalDiffFiles: retainedEpisodePaths(trace.FinalDiffFiles, verified),
	}
	for _, tp := range trace.TurningPoints {
		point := retrospectiveTurningPoint{ID: tp.ID, Step: tp.Step, Kind: tp.Kind}
		switch tp.Kind {
		case coordinator.TPTestFail:
			point.Failure = projectRetrospectiveFailure(tp.Failure)
		case coordinator.TPTestPass:
		case coordinator.TPHookDeny:
			point.Code, point.Repeat = retrospectiveDenyCode(tp.Code), tp.Repeat
		case coordinator.TPExplicitRevert, coordinator.TPBlindEdit:
			point.Paths = retainedEpisodePaths(tp.Paths, verified)
		default:
			continue
		}
		p.TurningPoints = append(p.TurningPoints, point)
	}
	for _, arc := range trace.TestArcs {
		p.TestArcs = append(p.TestArcs, retrospectiveTestArc{
			FailTP: arc.FailTP, PassTP: arc.PassTP, Status: arc.Status, PivotKind: arc.PivotKind,
			Failure:     projectRetrospectiveFailure(arc.Failure),
			EditsBefore: retainedEpisodePaths(arc.EditsBefore, verified), NewReadsAfter: retainedEpisodePaths(arc.NewReadsAfter, verified),
			EditsAfter: retainedEpisodePaths(arc.EditsAfter, verified), DeniesInArc: arc.DeniesInArc, Attempts: arc.Attempts,
		})
	}
	for _, edit := range trace.AbandonedEdits {
		entry := retrospectiveAbandonedEdit{Kind: edit.Kind, WriteOps: edit.WriteOps, AfterFailTP: edit.AfterFailTP}
		if verified[edit.Path] {
			entry.Path = edit.Path
		}
		p.AbandonedEdits = append(p.AbandonedEdits, entry)
	}
	return p
}

var retrospectiveTestSymbol = regexp.MustCompile(`^[A-Za-z_][A-Za-z_0-9]*(?:(?:::|/|\.)[A-Za-z_0-9]+)*$`)

func projectRetrospectiveFailure(d *coordinator.TestFailureDigest) *retrospectiveFailure {
	if d == nil {
		return nil
	}
	f := retrospectiveFailure{ExitCode: d.ExitCode}
	switch d.FailureKind {
	case coordinator.FailureKindAssertion, coordinator.FailureKindBuildError, coordinator.FailureKindExitNonZero,
		coordinator.FailureKindPanic, coordinator.FailureKindTimeout:
		f.Kind = d.FailureKind
	}
	for _, name := range d.FailedTests {
		if len(name) <= 128 && retrospectiveTestSymbol.MatchString(name) {
			f.FailedTests = append(f.FailedTests, name)
		}
	}
	return &f
}

func retrospectiveDenyCode(code string) string {
	switch code {
	case "write_scope_denied", "phase_read_only", "protected_contract_path", "harness_perimeter_denied",
		"secret_read_denied", "secret_content_denied", "chief_read_only", "dynamic_command", "invalid_command",
		"path_outside_scope", "shell_write_blocked", "loop_detected", "unknown_tool_blocked", "missing_tool_call",
		"hook_denied", "permission_denied", "rejected":
		return code
	default:
		return "denied"
	}
}

func retainedEpisodePaths(paths []string, verified map[string]bool) []string {
	var out []string
	for _, path := range paths {
		if verified[path] && !slices.Contains(out, path) {
			out = append(out, path)
		}
	}
	return out
}

func retrospectivePathCandidates(trace coordinator.EpisodeTrace) []string {
	seen := make(map[string]bool)
	var paths []string
	add := func(candidates ...string) {
		for _, path := range candidates {
			if len(path) <= maxRetrospectivePathBytes && gitcmd.ValidPath(path) && !seen[path] {
				seen[path] = true
				paths = append(paths, path)
			}
		}
	}
	add(trace.FinalDiffFiles...)
	for _, point := range trace.TurningPoints {
		if point.Kind == coordinator.TPExplicitRevert || point.Kind == coordinator.TPBlindEdit {
			add(point.Paths...)
		}
	}
	for _, arc := range trace.TestArcs {
		add(arc.EditsBefore...)
		add(arc.NewReadsAfter...)
		add(arc.EditsAfter...)
	}
	for _, edit := range trace.AbandonedEdits {
		add(edit.Path)
	}
	return paths
}

func verifyRetrospectivePaths(ctx context.Context, dir, base string, trace coordinator.EpisodeTrace) (string, string, map[string]bool) {
	if dir == "" {
		return "", "", nil
	}
	repo := gitcmd.Repo{Path: dir}
	if root, err := repo.Run(ctx, "rev-parse", "--is-inside-work-tree", "--show-prefix"); err != nil || root != "true" {
		return "", "", nil
	}
	head, err := repo.Run(ctx, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil || !gitcmd.SHAPattern.MatchString(head) {
		head = ""
	}
	if base != head && repo.CheckCommit(ctx, base) != nil {
		base = ""
	}
	verified := make(map[string]bool)
	candidates := retrospectivePathCandidates(trace)
	if len(candidates) == 0 {
		return base, head, verified
	}
	if base != "" {
		verifyRetrospectiveTree(ctx, repo, base, candidates, verified)
	}
	if head != "" && head != base {
		verifyRetrospectiveTree(ctx, repo, head, candidates, verified)
	}
	verifyRetrospectiveWorktree(ctx, repo, trace.FinalDiffFiles, verified)
	return base, head, verified
}

func verifyRetrospectiveTree(ctx context.Context, repo gitcmd.Repo, rev string, candidates []string, verified map[string]bool) {
	raw, err := repo.Raw(ctx, append([]string{"--literal-pathspecs", "ls-tree", "-z", rev, "--"}, candidates...)...)
	if err != nil {
		return
	}
	for entry := range strings.SplitSeq(string(raw), "\x00") {
		meta, path, _ := strings.Cut(entry, "\t")
		if (strings.HasPrefix(meta, "100644 blob ") || strings.HasPrefix(meta, "100755 blob ")) && slices.Contains(candidates, path) {
			verified[path] = true
		}
	}
}

func verifyRetrospectiveWorktree(ctx context.Context, repo gitcmd.Repo, diffFiles []string, verified map[string]bool) {
	var candidates []string
	for _, path := range diffFiles {
		if !verified[path] && len(path) <= maxRetrospectivePathBytes && gitcmd.ValidPath(path) {
			candidates = append(candidates, path)
		}
	}
	if len(candidates) == 0 {
		return
	}
	raw, err := repo.Raw(ctx, append([]string{"--literal-pathspecs", "ls-files", "-z", "--cached", "--others", "--exclude-standard", "--"}, candidates...)...)
	if err != nil {
		return
	}
	root, err := os.OpenRoot(repo.Path)
	if err != nil {
		return
	}
	defer root.Close()
	for path := range strings.SplitSeq(string(raw), "\x00") {
		if !slices.Contains(candidates, path) {
			continue
		}
		if info, err := root.Lstat(path); err == nil && info.Mode().IsRegular() {
			verified[path] = true
		}
	}
}

func (p episodeRetrospective) marshalBounded() json.RawMessage {
	raw, _ := json.Marshal(p)
	if len(raw) <= maxEpisodeRetrospectiveBytes {
		return raw
	}
	p.Truncated = true
	// Trim each signal list together so one category cannot consume the entire budget.
	for len(raw) > maxEpisodeRetrospectiveBytes {
		p.TurningPoints = p.TurningPoints[:len(p.TurningPoints)/2]
		p.TestArcs = p.TestArcs[:len(p.TestArcs)/2]
		p.AbandonedEdits = p.AbandonedEdits[:len(p.AbandonedEdits)/2]
		p.FinalDiffFiles = p.FinalDiffFiles[:len(p.FinalDiffFiles)/2]
		raw, _ = json.Marshal(p)
	}
	return raw
}
