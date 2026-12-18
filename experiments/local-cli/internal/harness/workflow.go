package harness

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os/exec"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
)

var objectID = regexp.MustCompile(`^([a-f0-9]{40}|[a-f0-9]{64})$`)

type Result struct {
	Exit   int    `json:"exit"`
	Output string `json:"output_sha256"`
}

type Run struct {
	Tree    string            `json:"tree"`
	At      time.Time         `json:"at"`
	Results map[string]Result `json:"results"`
}

type State struct {
	Version    int    `json:"version"`
	Base       string `json:"base"`
	Pin        string `json:"pin"`
	Run        *Run   `json:"run,omitempty"`
	Acceptance string `json:"acceptance,omitempty"`
}

type Report struct {
	Proposal
	Base      string     `json:"base"`
	Plan      string     `json:"plan_sha256"`
	Risk      string     `json:"risk"`
	Pinned    bool       `json:"pinned"`
	Scenarios []Scenario `json:"scenarios"`
	Files     []File     `json:"changes,omitempty"`
	Outside   []string   `json:"outside,omitempty"`
	Problems  []string   `json:"problems,omitempty"`
	Run       *Run       `json:"last_run,omitempty"`
	Review    string     `json:"review_sha256,omitempty"`
	Phase     string     `json:"phase"`
	Next      string     `json:"next"`
	tree      string
	state     State
}

func risk(paths []string) string {
	level := "L1"
	for _, p := range paths {
		p = strings.ToLower(p)
		for part := range strings.SplitSeq(p, "/") {
			switch part {
			case "security", "auth", "rbac", "migrations", "store", "harness", ".github":
				return "L3"
			}
		}
		name := path.Base(p)
		if p == "openspec/architecture.yaml" || name == "sqlc.yaml" || name == "schema.sql" ||
			strings.HasPrefix(name, "auth") || strings.Contains(name, "rbac") {
			return "L3"
		}
		if p != "readme.md" && p != "docs" && !(contains("docs", p) && strings.HasSuffix(p, ".md")) {
			level = "L2"
		}
	}
	return level
}

func (r *Repo) Show(id string) (Report, error) {
	c, err := r.load(id)
	if err != nil {
		return Report{}, err
	}
	state, err := r.receipt(id)
	if err != nil {
		return Report{}, err
	}
	a := Report{Proposal: c.Proposal, Scenarios: c.Scenarios, Problems: c.Problems, state: state, Base: state.Base, Run: state.Run}
	if a.Base == "" {
		a.Base, err = git(r.root.Name(), "rev-parse", "--verify", "HEAD")
		if err != nil {
			return a, err
		}
	}
	files, outside, issues, err := r.snapshot(a.Base, c)
	if err != nil {
		return a, err
	}
	a.Files = files
	a.Outside = outside
	a.Problems = append(a.Problems, issues...)
	if len(c.Dependencies) > 0 {
		steps, err := r.Plan()
		if err != nil {
			return a, err
		}
		for _, s := range steps {
			if s.ID == id {
				a.Problems = append(a.Problems, s.Blocked...)
				for _, d := range s.Wait {
					a.Problems = append(a.Problems, "waiting for archive of "+d)
				}
			}
		}
	}
	paths := slices.Clone(c.Paths)
	for _, f := range files {
		paths = append(paths, f.Path)
	}
	a.Risk = risk(append(paths, outside...))
	a.Plan = digest([]any{"plan/v1", id, a.Base, c.Files, a.Risk})
	a.Pinned = state.Pin == a.Plan
	a.tree = digest([]any{"tree/v1", a.Plan, files})
	if state.Pin == "" && len(files) > 0 {
		a.Problems = append(a.Problems, "initial pin requires a clean implementation relative to HEAD")
	}
	a.decide()
	return a, nil
}

func (a *Report) decide() {
	flag := ""
	if a.Risk == "L3" {
		flag = " --confirm-l3"
	}
	switch {
	case len(a.Outside) > 0 || len(a.Problems) > 0:
		a.Phase = "blocked"
		a.Next = "resolve listed issues, then sdd show " + a.ID
	case !a.Pinned:
		a.Phase = "draft"
		if a.state.Pin != "" {
			a.Phase = "repin"
		}
		a.Next = "sdd pin " + a.ID + " " + a.Plan + flag
	case len(a.Files) == 0:
		a.Phase = "implement"
		a.Next = "implement " + a.ID + " within owned_paths"
	case a.Run == nil || a.Run.Tree != a.tree:
		a.Phase = "unchecked"
		if a.Run != nil {
			a.Phase = "stale"
		}
		a.Next = "sdd check " + a.ID
	default:
		for _, s := range a.Scenarios {
			if result, ok := a.Run.Results[s.ID]; !ok || result.Exit != 0 || len(result.Output) != 64 {
				a.Phase = "failed"
				a.Next = "sdd check " + a.ID
				return
			}
		}
		a.Review = digest([]any{"review/v1", a.tree, a.Run})
		if a.state.Acceptance == a.Review {
			a.Phase = "accepted"
			a.Next = "sdd gate " + a.ID
		} else {
			a.Phase = "review"
			a.Next = "sdd accept " + a.ID + " " + a.Review + flag
		}
	}
}

func (r *Repo) Decide(action, id, expected string, confirmL3 bool) (Report, error) {
	unlock, err := r.lock()
	if err != nil {
		return Report{}, err
	}
	defer unlock()
	a, err := r.Show(id)
	if err != nil {
		return Report{}, err
	}
	if a.Risk == "L3" && !confirmL3 {
		return a, fmt.Errorf("L3 requires --confirm-l3")
	}
	switch action {
	case "pin":
		if a.Phase != "draft" && a.Phase != "repin" {
			return a, fmt.Errorf("cannot pin in %s", a.Phase)
		}
		if a.Plan != expected {
			return a, fmt.Errorf("plan changed, inspect again")
		}
		a.state = State{Version: 1, Base: a.Base, Pin: a.Plan}
	case "accept":
		if a.Phase != "review" {
			return a, fmt.Errorf("cannot accept in %s", a.Phase)
		}
		if a.Review != expected {
			return a, fmt.Errorf("review changed, inspect again")
		}
		a.state.Acceptance = a.Review
	default:
		return a, fmt.Errorf("unknown decision")
	}
	if err = r.save(id, a.state); err != nil {
		return a, err
	}
	return r.Show(id)
}

// Check revokes prior evidence before executing any program, including on interruption.
func (r *Repo) Check(ctx context.Context, id string, output io.Writer) (Report, error) {
	unlock, err := r.lock()
	if err != nil {
		return Report{}, err
	}
	defer unlock()
	a, err := r.Show(id)
	if err != nil {
		return Report{}, err
	}
	if !a.Pinned || a.Phase == "blocked" || len(a.Files) == 0 {
		return a, fmt.Errorf("cannot check in %s", a.Phase)
	}
	a.state.Acceptance = ""
	a.state.Run = nil
	if err = r.save(id, a.state); err != nil {
		return a, err
	}
	run := &Run{Tree: a.tree, At: time.Now().UTC(), Results: map[string]Result{}}
	executed := map[string]Result{}
	for _, s := range a.Scenarios {
		key := digest(s.Command)
		if result, ok := executed[key]; ok {
			run.Results[s.ID] = result
			continue
		}
		fmt.Fprintf(output, "[%s]\n", s.ID)
		result, err := r.execute(ctx, s.Command, output)
		if err != nil {
			return Report{}, err
		}
		after, err := r.Show(id)
		if err != nil {
			return Report{}, err
		}
		if after.tree != a.tree || after.Phase != "unchecked" {
			return after, fmt.Errorf("inputs changed during check, discarded results")
		}
		run.Results[s.ID] = result
		executed[key] = result
	}
	a.state.Run = run
	if err = r.save(id, a.state); err != nil {
		return Report{}, err
	}
	a, err = r.Show(id)
	if err == nil && a.Phase != "review" {
		err = fmt.Errorf("check ended in %s", a.Phase)
	}
	return a, err
}

func (r *Repo) execute(ctx context.Context, argv []string, out io.Writer) (Result, error) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = r.root.Name()
	h := sha256.New()
	cmd.Stdout = io.MultiWriter(out, h)
	cmd.Stderr = cmd.Stdout
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	if err != nil && cmd.ProcessState == nil {
		return Result{}, fmt.Errorf("could not run %q: %w", argv[0], err)
	}
	if err != nil && cmd.ProcessState.Success() {
		return Result{}, err
	}
	return Result{Exit: cmd.ProcessState.ExitCode(), Output: fmt.Sprintf("%x", h.Sum(nil))}, nil
}
