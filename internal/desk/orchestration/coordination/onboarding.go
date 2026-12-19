package coordination

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/onboarding"
	"vernier/internal/desk/pgops"
)

func (a *Services) OnboardingService(probes onboarding.Probes) *onboarding.Service {
	path, demo := a.activeOnboardingRepoPath()
	adapter := onboardingDesk{app: a}
	service := &onboarding.Service{
		Project: a.Project, RepoPath: path, Demo: demo,
		Probes:       probes,
		Runners:      adapter,
		ControlLevel: a.readOnboardingControlLevel,
	}
	if a.DB != nil {
		service.Tasks = adapter
	}
	return service
}

type onboardingDesk struct{ app *Services }

func (d onboardingDesk) ConfigDir() string { return d.app.CoordinatorEngine().ResolvedConfigDir() }
func (d onboardingDesk) Reload()           { d.app.CoordinatorEngine().LoadConfigsFromDisk() }

func (a *Services) activeOnboardingRepoPath() (string, bool) {
	if a == nil {
		return "", true
	}
	if a.Project == "" || a.Project == "demo" {
		if repo, ok := a.Repos["demo"]; ok && repo.Path != "" {
			return repo.Path, true
		}
		return "", true
	}
	if repo, ok := a.Repos[a.Project]; ok && strings.TrimSpace(repo.Path) != "" {
		return repo.Path, false
	}
	return "", false
}

func (a *Services) readOnboardingControlLevel(ctx context.Context) string {
	if a.DB == nil {
		return "A0"
	}
	row, err := dbgen.New(a.DB).AutonomyGetSettings(ctx)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			pgops.LogNonFatalErr("onboarding.control_level", err)
		}
		return "A0"
	}
	if strings.TrimSpace(row.ControlLevel) == "" {
		return "A0"
	}
	return row.ControlLevel
}

// Each command reads the current revision and follows the normal change path,
// including actor checks, per-task locks and publication after commit.
func (d onboardingDesk) Create(ctx context.Context, title, body string, parts []onboarding.OnboardingPreparePart) (string, error) {
	a := d.app
	q := dbgen.New(a.DB)
	rev, err := q.GetDeskRev(ctx)
	if err != nil {
		return "", err
	}
	createRes, err := a.Change(ctx, Command{
		Action: "create",
		Rev:    rev,
		Title:  title,
		Repo:   a.Project,
	})
	if err != nil {
		return "", err
	}

	rev, err = q.GetDeskRev(ctx)
	if err != nil {
		return "", err
	}
	if _, err := a.Change(ctx, Command{
		Action: "receive",
		Rev:    rev,
		Task:   createRes.Task,
		Sender: "Вы",
		Title:  title,
		Body:   body,
	}); err != nil {
		return "", err
	}

	rows := make([]Criteria, 0, len(parts))
	for _, p := range parts {
		rows = append(rows, Criteria{Text: p.Text, Paths: slices.Clone(p.Paths)})
	}
	rev, err = q.GetDeskRev(ctx)
	if err != nil {
		return "", err
	}
	if _, err := a.Change(ctx, Command{
		Action: "plan",
		Rev:    rev,
		Task:   createRes.Task,
		Rows:   rows,
	}); err != nil {
		return "", err
	}

	return createRes.Task, nil
}

func (d onboardingDesk) Find(ctx context.Context) onboarding.OnboardingPrepareTaskStatus {
	a := d.app
	none := onboarding.OnboardingPrepareTaskStatus{Exists: false, Status: "none"}
	if a == nil || a.DB == nil {
		return none
	}
	var raw json.RawMessage
	if err := a.DB.QueryRow(ctx, a.StateQuery).Scan(&raw); err != nil {
		return none
	}
	var snap struct {
		Tasks []struct {
			ID           string `json:"id"`
			Number       int    `json:"number"`
			Title        string `json:"title"`
			State        string `json:"state"`
			ClosedStatus string `json:"closed_status"`
			Mail         []struct {
				Body string `json:"body"`
			} `json:"mail"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(raw, &snap); err != nil {
		return none
	}
	for _, t := range snap.Tasks {
		matched := t.Title == onboarding.PrepareDefaultTitle
		if !matched {
			for _, m := range t.Mail {
				if strings.Contains(m.Body, onboarding.PrepareMarker) {
					matched = true
					break
				}
			}
		}
		if !matched {
			continue
		}
		status := "open"
		if strings.TrimSpace(t.ClosedStatus) != "" || t.State == "evidence_complete" {
			status = "done"
		}
		taskKey := t.ID
		if t.Number > 0 {
			taskKey = fmt.Sprintf("VRN-%d", t.Number)
		}
		return onboarding.OnboardingPrepareTaskStatus{
			Exists:  true,
			Status:  status,
			TaskID:  t.ID,
			TaskKey: taskKey,
			Title:   t.Title,
		}
	}
	return none
}
