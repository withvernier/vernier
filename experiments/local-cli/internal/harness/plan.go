package harness

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
)

type Step struct {
	Proposal
	Wave     int      `json:"wave"`
	Wait     []string `json:"wait,omitempty"`
	Conflict []string `json:"conflict,omitempty"`
	Blocked  []string `json:"blocked,omitempty"`
}

var archivedID = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}-(.+)$`)

func (r *Repo) Plan() ([]Step, error) {
	dirs, err := r.list(changes)
	if os.IsNotExist(err) {
		return []Step{}, nil
	}
	if err != nil {
		return nil, err
	}
	archived := map[string]bool{}
	proposals := []Proposal{}
	for _, dir := range dirs {
		if dir.Type()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("symbolic link in %s", changes)
		}
		if !dir.IsDir() || strings.HasPrefix(dir.Name(), ".") {
			continue
		}
		if dir.Name() == "archive" {
			items, err := r.list(changes + "/archive")
			if err != nil {
				return nil, err
			}
			for _, item := range items {
				if m := archivedID.FindStringSubmatch(item.Name()); item.IsDir() && m != nil {
					archived[m[1]] = true
				}
			}
			continue
		}
		raw, err := r.read(changes + "/" + dir.Name() + "/proposal.md")
		if err != nil {
			return nil, err
		}
		p, err := parseProposal(dir.Name(), raw)
		if err != nil {
			return nil, err
		}
		proposals = append(proposals, p)
	}
	return schedule(proposals, archived), nil
}

func overlap(a, b []string) string {
	for _, p := range a {
		for _, q := range b {
			if contains(p, q) {
				return q
			}
			if contains(q, p) {
				return p
			}
		}
	}
	return ""
}

// schedule packs each wave greedily in ID order. Only earlier waves satisfy dependencies.
func schedule(proposals []Proposal, archived map[string]bool) []Step {
	steps := make([]Step, len(proposals))
	byID := map[string]*Step{}
	for i, p := range proposals {
		steps[i].Proposal = p
		byID[p.ID] = &steps[i]
	}
	for i := range steps {
		s := &steps[i]
		for _, dep := range s.Dependencies {
			if byID[dep] != nil {
				s.Wait = append(s.Wait, dep)
			} else if !archived[dep] {
				s.Blocked = append(s.Blocked, "missing "+dep)
			}
		}
	}
	for wave := 1; ; wave++ {
		var selected []*Step
		for i := range steps {
			s := &steps[i]
			if s.Wave != 0 || len(s.Blocked) > 0 {
				continue
			}
			ready := true
			for _, dep := range s.Wait {
				if w := byID[dep].Wave; w == 0 || w == wave {
					ready = false
					break
				}
			}
			if !ready {
				continue
			}
			for _, other := range selected {
				if p := overlap(s.Paths, other.Paths); p != "" {
					s.Conflict = append(s.Conflict, other.ID+" ("+p+")")
					ready = false
				}
			}
			if ready {
				s.Wave = wave
				selected = append(selected, s)
			}
		}
		if len(selected) == 0 {
			break
		}
	}
	for i := range steps {
		s := &steps[i]
		if s.Wave != 0 {
			continue
		}
		// Follow unresolved edges to distinguish a cycle from a missing prerequisite.
		seen := map[string]bool{}
		var visit func(*Step)
		visit = func(cur *Step) {
			if seen[cur.ID] {
				return
			}
			seen[cur.ID] = true
			for _, d := range cur.Wait {
				if d == s.ID {
					s.Blocked = append(s.Blocked, "cycle through "+cur.ID)
				} else if byID[d].Wave == 0 {
					visit(byID[d])
				}
			}
		}
		visit(s)
		if len(s.Blocked) == 0 {
			s.Blocked = append(s.Blocked, "blocked dependency")
		}
	}
	slices.SortStableFunc(steps, func(a, b Step) int {
		if a.Wave == b.Wave {
			return strings.Compare(a.ID, b.ID)
		}
		if a.Wave == 0 {
			return 1
		}
		if b.Wave == 0 {
			return -1
		}
		return a.Wave - b.Wave
	})
	return steps
}
