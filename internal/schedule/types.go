package schedule

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

const DefaultTaskPrefix = "VRN"

var (
	partKeyPattern     = regexp.MustCompile(`^R[1-9][0-9]?$`)
	taskPrefixPattern  = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,9}$`)
	taskKeyPattern     = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,9}-[1-9][0-9]*$`)
	taskPartKeyPattern = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,9}-[1-9][0-9]*:R[1-9][0-9]?$`)
)

// NormalizeTaskPrefix trims and uppercases raw, falling back to DefaultTaskPrefix when invalid.
func NormalizeTaskPrefix(raw string) string {
	norm := strings.ToUpper(strings.TrimSpace(raw))
	if taskPrefixPattern.MatchString(norm) {
		return norm
	}
	return DefaultTaskPrefix
}

// Repo identifies a local Git repository path and target branch.
type Repo struct {
	Path   string `json:"path"`
	Branch string `json:"branch"`
}

// Snapshot is the read-only Desk state input required by the MWIS scheduler.
type Snapshot struct {
	Rev             int64               `json:"rev"`
	ActiveBranch    string              `json:"active_branch,omitempty"`
	TaskPrefix      string              `json:"task_prefix,omitempty"`
	Repos           map[string]Repo     `json:"repos,omitempty"`
	Tasks           []Task              `json:"tasks"`
	DerivedByRepo   map[string][]string       `json:"-"`
	derivedByBranch map[pendingTarget][]string
	derivedProbeErr error
}

// DecodeSnapshot decodes raw Desk state JSON (from state.sql) into a Snapshot.
func DecodeSnapshot(rawStateJSON []byte, repos map[string]Repo) (Snapshot, error) {
	return DecodeSnapshotWithPrefix(rawStateJSON, repos, DefaultTaskPrefix)
}

// DecodeSnapshotWithPrefix decodes raw Desk state JSON and applies defaultPrefix when the JSON omits task_prefix.
func DecodeSnapshotWithPrefix(rawStateJSON []byte, repos map[string]Repo, defaultPrefix string) (Snapshot, error) {
	var snap Snapshot
	if err := json.Unmarshal(rawStateJSON, &snap); err != nil {
		return Snapshot{}, fmt.Errorf("decode desk state for scheduler: %w", err)
	}
	if strings.TrimSpace(snap.TaskPrefix) == "" {
		snap.TaskPrefix = NormalizeTaskPrefix(defaultPrefix)
	} else {
		snap.TaskPrefix = NormalizeTaskPrefix(snap.TaskPrefix)
	}
	for i := range snap.Tasks {
		if strings.TrimSpace(snap.Tasks[i].TaskPrefix) == "" {
			snap.Tasks[i].TaskPrefix = snap.TaskPrefix
		} else {
			snap.Tasks[i].TaskPrefix = NormalizeTaskPrefix(snap.Tasks[i].TaskPrefix)
		}
	}
	if snap.Repos == nil {
		snap.Repos = make(map[string]Repo, len(repos))
	}
	for k, v := range repos {
		snap.Repos[k] = v
	}
	return snap, nil
}

// ApplyTaskPrefix updates the snapshot prefix and any task inheriting the previous default prefix.
func (s *Snapshot) ApplyTaskPrefix(prefix string) {
	if s == nil {
		return
	}
	oldDefault := NormalizeTaskPrefix(s.TaskPrefix)
	norm := NormalizeTaskPrefix(prefix)
	s.TaskPrefix = norm
	for i := range s.Tasks {
		tp := strings.TrimSpace(s.Tasks[i].TaskPrefix)
		if tp == "" || NormalizeTaskPrefix(tp) == oldDefault {
			s.Tasks[i].TaskPrefix = norm
		} else {
			s.Tasks[i].TaskPrefix = NormalizeTaskPrefix(tp)
		}
	}
}

// Run represents an active work_run binding on a task part.
type Run struct {
	ID     int64  `json:"id"`
	Plan   int64  `json:"plan"`
	Part   string `json:"part"`
	Root   string `json:"root"`
	Branch string `json:"branch"`
	Base   string `json:"base"`
	Holder string `json:"holder,omitempty"`
}

// CriticalRef represents the server-computed L3 critical gate state on a part.
type CriticalRef struct {
	Letter int64  `json:"letter,omitempty"`
	Status string `json:"status"`
}

// Checkout captures branch and base metadata recorded on a review submission.
type Checkout struct {
	Run    int64  `json:"run"`
	Branch string `json:"branch"`
	Base   string `json:"base"`
	Holder string `json:"holder,omitempty"`
}

// Review is a plan or part review record inside a task history.
type Review struct {
	OpenSpec *openspec.Bundle  `json:"openspec,omitempty"`
	Commits  map[string]string `json:"commits,omitempty"`
	Checkout *Checkout         `json:"checkout,omitempty"`
	ID       int64             `json:"id"`
	Plan     int64             `json:"plan"`
	Key      string            `json:"key,omitempty"`
	Decision string            `json:"decision,omitempty"`
}

// PartSpec describes one plan part inside a Task snapshot.
type PartSpec struct {
	Critical *CriticalRef      `json:"critical,omitempty"`
	Key      string            `json:"key"`
	Paths    []string          `json:"paths,omitempty"`
	Depends  []string          `json:"depends,omitempty"`
	Version  int64             `json:"version"`
	Text     string            `json:"text,omitempty"`
	State    string            `json:"state"`
	Request  int64             `json:"request,omitempty"`
	Commits  map[string]string `json:"commits,omitempty"`
	Due      []string          `json:"due,omitempty"`
}

// Unfinished reports whether the part still needs implementation or resubmission.
func (p PartSpec) Unfinished() bool {
	switch p.State {
	case "missing", "stale", "resubmit", "returned":
		return true
	}
	return false
}

// CriticalStep returns the blocking L3 step for the part, or empty string when clear.
func (p PartSpec) CriticalStep() string {
	if p.Critical == nil {
		return ""
	}
	switch p.Critical.Status {
	case "approved":
		return ""
	case "pending":
		return "wait_critical"
	case "returned", "renew":
		return "request_critical"
	case "unauthorized":
		return "check_authority"
	default:
		return "inspect"
	}
}

// Task describes one task in a Snapshot.
type Task struct {
	ID       string     `json:"id"`
	Title    string     `json:"title"`
	Kind     string     `json:"kind"`
	Repo     string     `json:"repo"`
	Branch   string     `json:"branch"`
	Parent   string     `json:"parent"`
	State    string     `json:"state"`
	Verdict  string     `json:"verdict"`
	Number   int64      `json:"number"`
	Plan     int64      `json:"plan"`
	Request  int64      `json:"request"`
	Runs     []Run      `json:"runs"`
	Parts    []PartSpec `json:"parts"`
	History    []Review   `json:"history"`
	Priority   string     `json:"priority,omitempty"`
	TaskPrefix string     `json:"task_prefix,omitempty"`
}

// Key returns the human-readable <PREFIX>-<N> key for the task.
func (t Task) Key() string { return fmt.Sprintf("%s-%d", NormalizeTaskPrefix(t.TaskPrefix), t.Number) }

// Report describes an assessment and its selected batch when all checks completed.
type Report struct {
	Holder      string             `json:"holder,omitempty"`
	Compatible  []Part             `json:"compatible"`
	Waiting     []Waiting          `json:"waiting"`
	Active      []Active           `json:"active"`
	BusyHolders []Holder           `json:"busy_holders"`
	Failure     *AssessmentFailure `json:"failure,omitempty"`
}

// Part is a ready, non-overlapping plan part selected for parallel execution.
type Part struct {
	Task      string     `json:"task"`
	Title     string     `json:"title,omitempty"`
	Priority  string     `json:"priority,omitempty"`
	Part      string     `json:"part"`
	Plan      int64      `json:"plan"`
	Repo      string     `json:"repo,omitempty"`
	Branch    string     `json:"branch,omitempty"`
	State     string     `json:"state"`
	Paths     []string   `json:"paths,omitempty"`
	Depends   []string   `json:"depends,omitempty"`
	StackBase *StackBase `json:"stack_base,omitempty"`
}

// Active describes an active work_run occupying paths and an executor holder.
type Active struct {
	Task   string   `json:"task"`
	Title  string   `json:"title,omitempty"`
	Part   string   `json:"part"`
	Plan   int64    `json:"plan"`
	Repo   string   `json:"repo,omitempty"`
	Run    int64    `json:"run"`
	Holder string   `json:"holder"`
	Branch string   `json:"branch"`
	Root   string   `json:"root"`
	Paths  []string `json:"paths,omitempty"`
}

// Holder records an executor currently bound to an active run.
type Holder struct {
	Holder string `json:"holder"`
	Task   string `json:"task"`
	Part   string `json:"part"`
	Run    int64  `json:"run"`
}

// Owner identifies what currently holds a conflicting path or pending result.
type Owner struct {
	SHA    string `json:"sha,omitempty"`
	Kind   string `json:"kind"`
	Task   string `json:"task"`
	Part   string `json:"part"`
	Run    int64  `json:"run,omitempty"`
	Holder string `json:"holder,omitempty"`
	Branch string `json:"branch,omitempty"`
	Root   string `json:"root,omitempty"`
}

// Reason explains why a plan part cannot currently be scheduled in parallel.
type Reason struct {
	Code      string               `json:"code"`
	Message   string               `json:"message"`
	Paths     []string             `json:"paths,omitempty"`
	Drifts    []gitcheck.PathDrift `json:"drifts,omitempty"`
	Owner     *Owner               `json:"owner,omitempty"`
	Depends   []string             `json:"depends,omitempty"`
	Status    string               `json:"status,omitempty"`
	Next      string               `json:"next,omitempty"`
	Letter    int64                `json:"letter,omitempty"`
	Files     []string             `json:"files,omitempty"`
	Providers []string             `json:"providers,omitempty"`
	Holder    string               `json:"holder,omitempty"`
}

// StackBase instructs a worker to branch from an accepted, unmerged sibling part
// and merge any additional accepted sibling tips in the listed order.
type StackBase struct {
	Part         string   `json:"part"`
	Branch       string   `json:"branch,omitempty"`
	SHA          string   `json:"sha"`
	ExtraParents []string `json:"extra_parents,omitempty"`
	Command      string   `json:"command,omitempty"`
	Hint         string   `json:"hint,omitempty"`
}

// UnblockHint provides a structured next action to unblock a waiting part.
type UnblockHint struct {
	Action  string `json:"action"`
	Target  string `json:"target,omitempty"`
	Command string `json:"command,omitempty"`
	Hint    string `json:"hint,omitempty"`
}

// Waiting describes an unfinished plan part currently blocked from execution.
type Waiting struct {
	Task        string       `json:"task"`
	Title       string       `json:"title,omitempty"`
	Part        string       `json:"part"`
	Plan        int64        `json:"plan"`
	Repo        string       `json:"repo,omitempty"`
	Branch      string       `json:"branch,omitempty"`
	State       string       `json:"state"`
	Paths       []string     `json:"paths,omitempty"`
	Depends     []string     `json:"depends,omitempty"`
	StackBase   *StackBase   `json:"stack_base,omitempty"`
	Reason      string       `json:"reason"`
	Reasons     []Reason     `json:"reasons"`
	UnblockHint string       `json:"unblock_hint,omitempty"`
	Unblock     *UnblockHint `json:"unblock,omitempty"`
}

// WorkingCopyFunc resolves the local branch and HEAD SHA for pending-result overlap checks.
type WorkingCopyFunc func(ctx context.Context, s Snapshot, t Task) (branch, head string, err error)

// Options customizes scheduler Git probing and conflict filtering behavior.
type Options struct {
	WorkingCopy  WorkingCopyFunc
	DerivedPaths []string
}

func normalizeDerivedEntry(raw string) string {
	s := strings.ReplaceAll(raw, "\\", "/")
	if strings.TrimSpace(s) == "" {
		return ""
	}
	isDir := strings.HasSuffix(s, "/")
	s = strings.TrimPrefix(s, "./")
	s = strings.TrimPrefix(s, "/")
	s = strings.TrimSuffix(s, "/")
	if strings.TrimSpace(s) == "" || s == "." {
		return ""
	}
	if isDir {
		return s + "/"
	}
	return s
}

func isDerivedPath(p string, derived []string) bool {
	if len(derived) == 0 {
		return false
	}
	target := normalizeDerivedEntry(p)
	if target == "" {
		return false
	}
	targetNoSlash := strings.TrimSuffix(target, "/")
	for _, rawRule := range derived {
		rule := normalizeDerivedEntry(rawRule)
		if rule == "" {
			continue
		}
		if strings.HasSuffix(rule, "/") {
			if target == rule || targetNoSlash == strings.TrimSuffix(rule, "/") || strings.HasPrefix(target, rule) {
				return true
			}
		} else if target == rule {
			return true
		}
	}
	return false
}

// NonDerivedOverlappingPaths reports intersections outside literal generated outputs.
func NonDerivedOverlappingPaths(a, b, derived []string) []string {
	if len(derived) == 0 {
		return gitcheck.OverlappingPaths(a, b)
	}
	var out []string
	for _, overlap := range gitcheck.OverlapDetails(a, b) {
		if isDerivedPath(overlap.Path, derived) &&
			literalScopeContains(overlap.Left, overlap.Path) &&
			literalScopeContains(overlap.Right, overlap.Path) {
			continue
		}
		out = append(out, overlap.Path)
	}
	return slices.Compact(out)
}

func nonDerivedOverlappingPathsPair(a, b, derivedA, derivedB []string) []string {
	if len(derivedA) == 0 || len(derivedB) == 0 {
		return gitcheck.OverlappingPaths(a, b)
	}
	var out []string
	for _, overlap := range gitcheck.OverlapDetails(a, b) {
		if isDerivedPath(overlap.Path, derivedA) &&
			isDerivedPath(overlap.Path, derivedB) &&
			literalScopeContains(overlap.Left, overlap.Path) &&
			literalScopeContains(overlap.Right, overlap.Path) {
			continue
		}
		out = append(out, overlap.Path)
	}
	return slices.Compact(out)
}

func literalScopeContains(scope, path string) bool {
	return scope == path || (strings.HasSuffix(scope, "/") && strings.HasPrefix(path, scope))
}
