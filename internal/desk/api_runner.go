package desk

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
)

type runnerPresetSpec struct {
	ID        string
	Label     string
	Binary    string
	BuildArgs func(prompt string) []string
}

var allowedRunnerPresets = []runnerPresetSpec{
	{
		ID:        "agy",
		Label:     "Antigravity (agy)",
		Binary:    "agy",
		BuildArgs: func(prompt string) []string { return []string{"--dangerously-skip-permissions", "-p", "--", prompt} },
	},
	{
		ID:        "codex",
		Label:     "Codex CLI (codex)",
		Binary:    "codex",
		BuildArgs: func(prompt string) []string { return []string{"exec", "--full-auto", "--", prompt} },
	},
	{
		ID:        "claude",
		Label:     "Claude Code (claude)",
		Binary:    "claude",
		BuildArgs: func(prompt string) []string { return []string{"--dangerously-skip-permissions", "-p", "--", prompt} },
	},
}

func buildRunnerEnv(taskKey, part string, runID int64, holder, port string) []string {
	safeKeys := []string{"PATH", "HOME", "USER", "TMPDIR", "TERM", "LANG", "LC_ALL"}
	env := make([]string, 0, len(safeKeys)+6)
	for _, k := range safeKeys {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	if port == "" {
		port = "8791"
	}
	return append(env,
		"VRN_AGENT_MODE=1",
		"VRN_TASK="+taskKey,
		"VRN_PART="+part,
		"VRN_RUN="+strconv.FormatInt(runID, 10),
		"VRN_HOLDER="+holder,
		"VRN_PORT="+port,
	)
}

func runnerPortFromHost(host string) string {
	if _, port, err := net.SplitHostPort(strings.TrimSpace(host)); err == nil && port != "" {
		return port
	}
	return "8791"
}

func runnerShortSuffix() string {
	var raw [3]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano()%1000000, 16)
	}
	return hex.EncodeToString(raw[:])
}

func runnerGitEnv() []string {
	return []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
	}
}

func (a *App) resolveRunnerTask(ctx context.Context, rawTask string) (taskID, taskKey string, err error) {
	q := dbgen.New(a.db)
	trimmed := strings.TrimSpace(rawTask)
	if trimmed == "" {
		return "", "", problem("Укажите задачу (task)")
	}
	if uuidPattern.MatchString(trimmed) {
		numPtr, numErr := q.PairGetTaskNumber(ctx, trimmed)
		if errors.Is(numErr, pgx.ErrNoRows) {
			return "", "", problem("Задача не найдена")
		}
		if numErr != nil {
			return "", "", numErr
		}
		return trimmed, fmt.Sprintf("VRN-%d", runTaskNumber(numPtr)), nil
	}
	upper := strings.ToUpper(trimmed)
	if !depTaskPattern.MatchString(upper) {
		return "", "", problem("Некорректный идентификатор задачи (ожидается VRN-N или UUID)")
	}
	num, convErr := strconv.Atoi(strings.TrimPrefix(upper, "VRN-"))
	if convErr != nil || num <= 0 {
		return "", "", problem("Некорректный номер задачи")
	}
	n32 := int32(num)
	row, rowErr := q.WorkGetTaskForCloseByNumber(ctx, &n32)
	if errors.Is(rowErr, pgx.ErrNoRows) {
		return "", "", problem("Задача не найдена")
	}
	if rowErr != nil {
		return "", "", rowErr
	}
	return row.ID, fmt.Sprintf("VRN-%d", num), nil
}

func createRunnerWorktree(ctx context.Context, repo gitcheck.Repository, taskKey, part, preset string) (wtPath, branch, baseSHA string, err error) {
	slug := fmt.Sprintf("%s-%s-%s-%s", strings.ToLower(taskKey), strings.ToLower(part), preset, runnerShortSuffix())
	branch = "runner/" + slug
	worktreesDir := filepath.Join(repo.Path, ".worktrees")
	if err = os.MkdirAll(worktreesDir, 0o755); err != nil {
		return "", "", "", fmt.Errorf("создание каталога .worktrees: %w", err)
	}
	wtPath = filepath.Join(worktreesDir, "runner-"+slug)
	addCmd := exec.CommandContext(ctx, "git", "-C", repo.Path, "worktree", "add", "-b", branch, wtPath, repo.Branch)
	addCmd.Env = runnerGitEnv()
	if out, runErr := addCmd.CombinedOutput(); runErr != nil {
		return "", "", "", problem(fmt.Sprintf("не удалось создать worktree для runner: %s", strings.TrimSpace(string(out))))
	}
	if resolved, evalErr := filepath.EvalSymlinks(wtPath); evalErr == nil {
		wtPath = resolved
	}
	baseSHA, err = repo.WorktreeHead(ctx, wtPath, branch)
	if err != nil {
		cleanupRunnerWorktree(repo.Path, wtPath, branch)
		return "", "", "", problem(err.Error())
	}
	provisionWorktreeNodeModules(ctx, repo.Path, wtPath)
	return wtPath, branch, baseSHA, nil
}

func pathsTouchWebUI(paths []string) bool {
	for _, raw := range paths {
		p := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(raw)), "./")
		if p == "web" || strings.HasPrefix(p, "web/") || p == "internal/desk/ui" || strings.HasPrefix(p, "internal/desk/ui/") {
			return true
		}
	}
	return false
}

// provisionWorktreeNodeModules clones (APFS CoW on macOS) or symlinks web/node_modules into a worktree.
func provisionWorktreeNodeModules(ctx context.Context, repoPath, wtPath string) {
	src := filepath.Join(repoPath, "web", "node_modules")
	if info, err := os.Stat(src); err != nil || !info.IsDir() {
		return
	}
	wtWeb := filepath.Join(wtPath, "web")
	if info, err := os.Stat(wtWeb); err != nil || !info.IsDir() {
		return
	}
	dst := filepath.Join(wtWeb, "node_modules")
	if _, err := os.Lstat(dst); err == nil {
		return
	}
	if runtime.GOOS == "darwin" {
		cloneCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		if exec.CommandContext(cloneCtx, "cp", "-cR", src, dst).Run() == nil {
			return
		}
		_ = os.RemoveAll(dst)
	}
	_ = os.Symlink(src, dst)
}

func cleanupRunnerWorktree(repoPath, wtPath, branch string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	env := runnerGitEnv()
	rmCmd := exec.CommandContext(ctx, "git", "-C", repoPath, "worktree", "remove", "--force", wtPath)
	rmCmd.Env = env
	_ = rmCmd.Run()
	brCmd := exec.CommandContext(ctx, "git", "-C", repoPath, "branch", "-D", branch)
	brCmd.Env = env
	_ = brCmd.Run()
}

// RunnerPresetInfo describes an allowlisted CLI agent preset and its local availability.
type RunnerPresetInfo struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Binary    string `json:"binary"`
	Available bool   `json:"available"`
}

// RunnerSession is a read-only snapshot of a Desk-launched CLI agent process.
type RunnerSession struct {
	ID        string     `json:"id"`
	Preset    string     `json:"preset"`
	TaskID    string     `json:"task_id"`
	TaskKey   string     `json:"task_key"`
	Part      string     `json:"part"`
	RunID     int64      `json:"run_id"`
	Holder    string     `json:"holder"`
	Branch    string     `json:"branch"`
	Worktree  string     `json:"worktree"`
	BaseSHA   string     `json:"base_sha"`
	Status    string     `json:"status"`
	PID       int        `json:"pid,omitempty"`
	ExitCode  *int       `json:"exit_code,omitempty"`
	Error     string     `json:"error,omitempty"`
	LogTail   string     `json:"log_tail,omitempty"`
	StartedAt time.Time  `json:"started_at"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
}

// RunnersListResponse is returned by GET /api/runners.
type RunnersListResponse struct {
	Presets []RunnerPresetInfo `json:"presets"`
	Runners []RunnerSession    `json:"runners"`
}

// RunnerLaunchRequest is the JSON payload for POST /api/runners/launch.
type RunnerLaunchRequest struct {
	Task   string `json:"task"`
	Part   string `json:"part"`
	Preset string `json:"preset"`
	Holder string `json:"holder,omitempty"`
	Prompt string `json:"prompt,omitempty"`
	Rev    int64  `json:"rev,omitempty"`
}

type runnerLogBuffer struct {
	mu       sync.Mutex
	maxBytes int
	buf      []byte
}

func newRunnerLogBuffer(maxBytes int) *runnerLogBuffer {
	if maxBytes <= 0 {
		maxBytes = runnerLogMaxBytes
	}
	return &runnerLogBuffer{maxBytes: maxBytes}
}

func (b *runnerLogBuffer) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(p) >= b.maxBytes {
		b.buf = append(b.buf[:0], p[len(p)-b.maxBytes:]...)
		return len(p), nil
	}
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.maxBytes {
		drop := len(b.buf) - b.maxBytes
		copy(b.buf, b.buf[drop:])
		b.buf = b.buf[:b.maxBytes]
	}
	return len(p), nil
}

func (b *runnerLogBuffer) Tail(maxLines int) string {
	b.mu.Lock()
	raw := string(b.buf)
	b.mu.Unlock()
	if raw == "" {
		return ""
	}
	if maxLines <= 0 {
		maxLines = runnerLogTailLines
	}
	lines := strings.Split(strings.TrimRight(raw, "\n"), "\n")
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return strings.Join(lines, "\n")
}

type runnersListInput struct {
	Task string `query:"task" required:"false" doc:"Optional filter by task UUID or VRN-N key"`
	Part string `query:"part" required:"false" doc:"Optional filter by plan part key (e.g. R1, R2)"`
}

type runnersListOutput struct {
	Body RunnersListResponse
}

type runnerLaunchInput struct {
	Body RunnerLaunchRequest
}

type runnerSessionOutput struct {
	Body RunnerSession
}

type runnerStopInput struct {
	ID string `path:"id" doc:"Runner session identifier"`
}

func (a *App) registerRunnerAPI(api huma.API, host string) {
	errs := []int{
		http.StatusBadRequest,
		http.StatusForbidden,
		http.StatusNotFound,
		http.StatusConflict,
		http.StatusInternalServerError,
	}

	huma.Register(api, huma.Operation{
		OperationID: "get-runners",
		Method:      http.MethodGet,
		Path:        "/api/runners",
		Summary:     "List CLI agent presets and active/recent Desk runner sessions (operator-only)",
		Errors:      []int{http.StatusForbidden, http.StatusInternalServerError},
	}, func(ctx context.Context, in *runnersListInput) (*runnersListOutput, error) {
		if !principalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden("Управление запусками CLI-агентов доступно только оператору.")
		}
		return &runnersListOutput{Body: a.runnerManager().list(in.Task, in.Part)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:      "post-runner-launch",
		Method:           http.MethodPost,
		Path:             "/api/runners/launch",
		Summary:          "Launch an allowlisted CLI agent inside a dedicated worktree and registered work_run (operator-only)",
		MaxBodyBytes:     maxAPIBodyBytes,
		SkipValidateBody: true,
		Errors:           errs,
	}, func(ctx context.Context, in *runnerLaunchInput) (*runnerSessionOutput, error) {
		if !principalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden("Запуск CLI-агентов из Desk доступен только оператору.")
		}
		sess, err := a.launchRunner(ctx, host, in.Body)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &runnerSessionOutput{Body: sess}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-runner-stop",
		Method:      http.MethodPost,
		Path:        "/api/runners/{id}/stop",
		Summary:     "Stop a running CLI agent process group and release its work_run (operator-only)",
		Errors:      errs,
	}, func(ctx context.Context, in *runnerStopInput) (*runnerSessionOutput, error) {
		if !principalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden("Остановка CLI-агентов из Desk доступна только оператору.")
		}
		sess, err := a.stopRunner(ctx, in.ID)
		if errors.Is(err, errRunnerNotFound) {
			return nil, huma.Error404NotFound(err.Error())
		}
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &runnerSessionOutput{Body: sess}, nil
	})
}
