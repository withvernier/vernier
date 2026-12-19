package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"vernier/internal/desk/dbgen"
)

func (a *App) prepareOnboardingProject(ctx context.Context, req OnboardingPrepareProjectRequest) (OnboardingPrepareProjectResponse, error) {
	if a.db == nil {
		return OnboardingPrepareProjectResponse{}, problem("База данных Desk недоступна")
	}
	parts := defaultOnboardingPrepareParts(a.project != "")
	existing := a.findPrepareProjectTask(ctx)
	if existing.Exists {
		st, err := a.getOnboardingStatus(ctx)
		if err != nil {
			return OnboardingPrepareProjectResponse{}, err
		}
		return OnboardingPrepareProjectResponse{
			Created: false,
			TaskID:  existing.TaskID,
			TaskKey: existing.TaskKey,
			Title:   existing.Title,
			Status:  existing.Status,
			Parts:   parts,
			State:   st,
		}, nil
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = onboardingPrepareDefaultTitle
	}
	if len([]rune(title)) > 160 {
		title = string([]rune(title)[:160])
	}

	q := dbgen.New(a.db)
	rev, err := q.GetDeskRev(ctx)
	if err != nil {
		return OnboardingPrepareProjectResponse{}, err
	}
	createRes, err := a.change(ctx, Command{
		Action: "create",
		Rev:    rev,
		Title:  title,
		Repo:   a.project,
	})
	if err != nil {
		return OnboardingPrepareProjectResponse{}, err
	}

	rev, err = q.GetDeskRev(ctx)
	if err != nil {
		return OnboardingPrepareProjectResponse{}, err
	}
	body := onboardingPrepareMarker + "\n\n" +
		"Стартовый аудит репозитория для безопасной работы с Vernier:\n" +
		"- R1: Проверить и уточнить C4-компоненты и связи в openspec/architecture.yaml.\n" +
		"- R2: Зафиксировать стартовые архитектурные решения (ADR) в docs/adr/.\n" +
		"- R3: Описать ключевые поведенческие контракты в openspec/specs/."
	if _, err := a.change(ctx, Command{
		Action: "receive",
		Rev:    rev,
		Task:   createRes.Task,
		Sender: "Вы",
		Title:  title,
		Body:   body,
	}); err != nil {
		return OnboardingPrepareProjectResponse{}, err
	}

	rows := make([]Criteria, 0, len(parts))
	for _, p := range parts {
		rows = append(rows, Criteria{Text: p.Text, Paths: slices.Clone(p.Paths)})
	}
	rev, err = q.GetDeskRev(ctx)
	if err != nil {
		return OnboardingPrepareProjectResponse{}, err
	}
	if _, err := a.change(ctx, Command{
		Action: "plan",
		Rev:    rev,
		Task:   createRes.Task,
		Rows:   rows,
	}); err != nil {
		return OnboardingPrepareProjectResponse{}, err
	}

	found := a.findPrepareProjectTask(ctx)
	taskKey := found.TaskKey
	if taskKey == "" {
		taskKey = createRes.Task
	}
	st, err := a.getOnboardingStatus(ctx)
	if err != nil {
		return OnboardingPrepareProjectResponse{}, err
	}
	return OnboardingPrepareProjectResponse{
		Created: true,
		TaskID:  createRes.Task,
		TaskKey: taskKey,
		Title:   title,
		Status:  "open",
		Parts:   parts,
		State:   st,
	}, nil
}

func defaultOnboardingPrepareParts(hasProjectRepo bool) []OnboardingPreparePart {
	p1 := OnboardingPreparePart{Key: "R1", Text: "R1: Сверить и уточнить карту C4-компонентов и связей в openspec/architecture.yaml"}
	p2 := OnboardingPreparePart{Key: "R2", Text: "R2: Зафиксировать стартовые ADR для ключевых архитектурных границ в docs/adr/"}
	p3 := OnboardingPreparePart{Key: "R3", Text: "R3: Описать ключевые поведенческие спецификации OpenSpec в openspec/specs/"}
	if hasProjectRepo {
		p1.Paths = []string{"openspec/architecture.yaml"}
		p2.Paths = []string{"docs/adr/"}
		p3.Paths = []string{"openspec/specs/"}
	} else {
		p1.Paths = []string{}
		p2.Paths = []string{}
		p3.Paths = []string{}
	}
	return []OnboardingPreparePart{p1, p2, p3}
}

func (a *App) findPrepareProjectTask(ctx context.Context) OnboardingPrepareTaskStatus {
	none := OnboardingPrepareTaskStatus{Exists: false, Status: "none"}
	if a == nil || a.db == nil {
		return none
	}
	var raw json.RawMessage
	if err := a.db.QueryRow(ctx, stateQuery).Scan(&raw); err != nil {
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
		matched := t.Title == onboardingPrepareDefaultTitle
		if !matched {
			for _, m := range t.Mail {
				if strings.Contains(m.Body, onboardingPrepareMarker) {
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
		return OnboardingPrepareTaskStatus{
			Exists:  true,
			Status:  status,
			TaskID:  t.ID,
			TaskKey: taskKey,
			Title:   t.Title,
		}
	}
	return none
}

func resolveOnboardingGitExclude(ctx context.Context, root string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "rev-parse", "--git-common-dir")
	cmd.Dir = root
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "LC_ALL=C",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
	}
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("не удалось определить git-common-dir: %w", err)
	}
	commonDir := strings.TrimSpace(string(out))
	if commonDir == "" {
		return "", errors.New("пустой путь git-common-dir")
	}
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(root, commonDir)
	}
	return ensureSafeOnboardingPath(filepath.Clean(commonDir), "info/exclude")
}

func resolveOnboardingGitHooksDir(ctx context.Context, root string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "rev-parse", "--git-path", "hooks")
	cmd.Dir = root
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "LC_ALL=C",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
	}
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("не удалось определить каталог git hooks: %w", err)
	}
	p := strings.TrimSpace(string(out))
	if p == "" {
		return "", errors.New("пустой путь к каталогу git hooks")
	}
	if !filepath.IsAbs(p) {
		return ensureSafeOnboardingPath(root, filepath.ToSlash(p))
	}
	cleanAbs := filepath.Clean(p)
	if info, err := os.Lstat(cleanAbs); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("символическая ссылка запрещена: %s", cleanAbs)
	}
	return cleanAbs, nil
}

func isGitRepoDir(ctx context.Context, dir string) bool {
	cmd := exec.CommandContext(ctx, "git", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "rev-parse", "--is-inside-work-tree")
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "LC_ALL=C",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
	}
	out, err := cmd.Output()
	return err == nil && strings.TrimSpace(string(out)) == "true"
}

func dirOrFileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func regularFileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}

func dirHasMarkdownOrFiles(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			return true
		}
	}
	return false
}

func truncateOnboardingPreview(s string) string {
	const maxBytes = 2048
	const maxLines = 40
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	truncated := false
	if len(lines) > maxLines {
		lines = lines[:maxLines]
		truncated = true
	}
	out := strings.Join(lines, "\n")
	if len(out) > maxBytes {
		out = out[:maxBytes]
		truncated = true
	}
	if truncated {
		out += "\n... (truncated)"
	}
	return out
}
