// Package identity models one local writer and disposable Git checkouts.
package identity

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/google/renameio/v2"
	"vernier/internal/gitcheck"
)

type binding struct {
	RepoID, Key, Path, Branch, Head string
}

// The marker belongs to the synthetic fixture. It is not a trusted Git credential.
func inspect(ctx context.Context, path, branch string) (binding, error) {
	repo, err := gitcheck.Open(ctx, path, branch)
	if err != nil {
		return binding{}, err
	}
	id, err := os.ReadFile(filepath.Join(repo.Path, ".git", "fixture-id"))
	if err != nil || len(id) == 0 {
		return binding{}, errors.New("unknown fixture repository")
	}
	sha, err := repo.Head(ctx, branch)
	if err != nil {
		return binding{}, err
	}
	return binding{string(id), repo.Key, repo.Path, repo.Branch, sha}, nil
}

type event struct{ Kind, ID, Body string }
type project struct {
	Current      binding
	Epoch        int
	Write, Merge bool
	Journal      []event
}

type registry struct {
	Projects map[string]project
	// Preserve old link ownership even when a checkout disappears.
	Owners map[string]string
}

func readRegistry(file string) (registry, error) {
	var r registry
	data, err := os.ReadFile(file)
	if err != nil {
		return r, err
	}
	err = json.Unmarshal(data, &r)
	return r, err
}

func (r registry) save(file string) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return renameio.WriteFile(file, data, 0600)
}

type change struct {
	ProjectID     string
	Epoch         int
	Before, After binding
}

func (r registry) preview(ctx context.Context, id, path, branch string) (change, error) {
	p, ok := r.Projects[id]
	if !ok || r.Owners[p.Current.Key] != id {
		return change{}, errors.New("unknown project binding")
	}
	next, err := inspect(ctx, path, branch)
	if err != nil {
		return change{}, err
	}
	if next.RepoID != p.Current.RepoID || next.Key == p.Current.Key {
		return change{}, errors.New("expected a new binding for the same repository")
	}
	if owner, taken := r.Owners[next.Key]; taken && owner != id {
		return change{}, errors.New("binding already assigned")
	}
	return change{id, p.Epoch, p.Current, next}, nil
}

// Reopen the persisted state and verify the exact change shown before confirmation.
func confirm(ctx context.Context, file string, shown change, approved bool) error {
	if !approved {
		return errors.New("confirmation required")
	}
	r, err := readRegistry(file)
	if err != nil {
		return err
	}
	actual, err := r.preview(ctx, shown.ProjectID, shown.After.Path, shown.After.Branch)
	if err != nil {
		return err
	}
	if actual != shown {
		return errors.New("binding or target changed")
	}
	p := r.Projects[shown.ProjectID]
	p.Current = actual.After
	p.Epoch++
	p.Write, p.Merge = false, false
	r.Projects[shown.ProjectID] = p
	r.Owners[actual.After.Key] = shown.ProjectID
	return r.save(file)
}

// Resolve legacy references only through the original checkout key.
func (r registry) legacy(key, kind, id string) (event, bool) {
	owner, ok := r.Owners[key]
	if !ok {
		return event{}, false
	}
	for _, record := range r.Projects[owner].Journal {
		if record.Kind == kind && record.ID == id {
			return record, true
		}
	}
	return event{}, false
}
