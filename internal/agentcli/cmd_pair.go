package agentcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
)

func init() {
	operatorOnlyCommands["pair"] = true
}

const pairHelpText = `Использование:
  vrn pair start --title "TITLE" --paths "a,b" [--branch NAME] [--holder NAME]
  vrn pair finish [--run ID] [--summary "TEXT"] [--auto-merge] --checks-passed=true|false
  vrn pair abort [--run ID]

В --paths существующие каталоги распознаются автоматически. Для нового каталога добавьте / в конце пути (например, src/).

Интерактивный операторский режим pair fast-track (только для оператора, недоступен агенту).`

// RunOperatorPair executes operator-only `vrn pair start|finish|abort`.
func RunOperatorPair(ctx context.Context, port int, args []string, out io.Writer) error {
	if WantsHelp(args) || len(args) == 0 {
		_, err := fmt.Fprintln(out, pairHelpText)
		if len(args) == 0 {
			return errors.New("укажите подкоманду: vrn pair <start|finish|abort>")
		}
		return err
	}
	sub := args[0]
	rest := args[1:]
	tok := loadOperatorBearerToken()
	c := localWithActor(port, "operator")
	defer c.http.CloseIdleConnections()

	var (
		res object
		err error
	)
	switch sub {
	case "start":
		res, err = c.pairStartCmd(ctx, tok, rest)
	case "finish":
		res, err = c.pairFinishCmd(ctx, tok, rest)
	case "abort":
		res, err = c.pairAbortCmd(ctx, tok, rest)
	default:
		return fmt.Errorf("неизвестная подкоманда vrn pair %q (доступны: start, finish, abort)", sub)
	}
	return writeJSONOut(out, res, err)
}

func loadOperatorBearerToken() string {
	if envTok := strings.TrimSpace(os.Getenv("VRN_OPERATOR_TOKEN")); len(envTok) >= 16 {
		return envTok
	}
	candidates := []string{}
	if dir := strings.TrimSpace(os.Getenv("VRN_DATA_DIR")); dir != "" {
		candidates = append(candidates, filepath.Join(dir, "operator.token"))
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates,
			filepath.Join(home, ".vernier", "operator.token"),
			filepath.Join(home, ".vernier-demo", "operator.token"),
		)
	}
	for _, path := range candidates {
		if raw, err := os.ReadFile(path); err == nil {
			if tok := strings.TrimSpace(string(raw)); len(tok) >= 32 {
				return tok
			}
		}
	}
	return ""
}

func (c client) doJSONRequest(ctx context.Context, method, path, bearer string, payload any) (object, error) {
	var data []byte
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		data = raw
	}
	res, err := c.doDesk(ctx, method, path, data, bearer)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		if detail := refusalReason(res); detail != "" {
			return nil, errors.New(detail)
		}
		return nil, fmt.Errorf("%s %s: HTTP %d", method, path, res.StatusCode)
	}
	var out object
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&out); err != nil {
		return nil, errors.New("не удалось прочитать ответ Vernier")
	}
	return out, nil
}

func runLocalGit(ctx context.Context, dir string, args ...string) (string, error) {
	gCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(gCtx, "git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

func slugifyPairBranch(title string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(title) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			prevDash = false
		case unicode.IsSpace(r) || r == '-' || r == '_' || r == '/':
			if !prevDash && b.Len() > 0 {
				b.WriteByte('-')
				prevDash = true
			}
		}
		if b.Len() >= 28 {
			break
		}
	}
	slug := strings.Trim(b.String(), "-")
	if slug == "" {
		slug = "session"
	}
	return fmt.Sprintf("pair/%s-%d", slug, time.Now().Unix()%100000)
}

func ensurePairWorktree(ctx context.Context, cwd, requestedBranch, title string) (root, branch, baseSHA string, created bool, err error) {
	top, err := runLocalGit(ctx, cwd, "rev-parse", "--path-format=absolute", "--show-toplevel")
	if err != nil {
		return "", "", "", false, err
	}
	if resolved, e := filepath.EvalSymlinks(top); e == nil {
		top = resolved
	}
	gitDir, err := runLocalGit(ctx, top, "rev-parse", "--path-format=absolute", "--git-dir")
	if err != nil {
		return "", "", "", false, err
	}
	if resolved, e := filepath.EvalSymlinks(gitDir); e == nil {
		gitDir = resolved
	}
	commonDir, err := runLocalGit(ctx, top, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", "", "", false, err
	}
	if resolved, e := filepath.EvalSymlinks(commonDir); e == nil {
		commonDir = resolved
	}
	curBranch, _ := runLocalGit(ctx, top, "branch", "--show-current")

	isLinkedWorktree := gitDir != commonDir
	if isLinkedWorktree && curBranch != "" && curBranch != "main" && curBranch != "master" &&
		(requestedBranch == "" || requestedBranch == curBranch) {
		head, err := runLocalGit(ctx, top, "rev-parse", "HEAD")
		if err != nil {
			return "", "", "", false, err
		}
		return top, curBranch, head, false, nil
	}

	branch = strings.TrimSpace(requestedBranch)
	if branch == "" {
		branch = slugifyPairBranch(title)
	}
	dirName := strings.NewReplacer("/", "-", " ", "-").Replace(branch)
	repoBase := top
	if isLinkedWorktree {
		repoBase = filepath.Dir(commonDir)
	}
	wtRoot := filepath.Join(repoBase, ".worktrees", dirName)
	if err := os.MkdirAll(filepath.Dir(wtRoot), 0o755); err != nil {
		return "", "", "", false, err
	}
	if _, err := runLocalGit(ctx, repoBase, "worktree", "add", "-b", branch, wtRoot, "HEAD"); err != nil {
		return "", "", "", false, err
	}
	if resolved, e := filepath.EvalSymlinks(wtRoot); e == nil {
		wtRoot = resolved
	}
	head, err := runLocalGit(ctx, wtRoot, "rev-parse", "HEAD")
	if err != nil {
		return "", "", "", false, err
	}
	return wtRoot, branch, head, true, nil
}

func (c client) pairStartCmd(ctx context.Context, tok string, args []string) (object, error) {
	f := flags("pair start")
	title := f.String("title", "", "")
	var pathsRaw multiFlag
	f.Var(&pathsRaw, "paths", "")
	branch := f.String("branch", "", "")
	holder := f.String("holder", "operator", "")
	if err := f.Parse(args); err != nil {
		return nil, err
	}
	var paths []string
	for _, raw := range pathsRaw {
		for item := range strings.SplitSeq(raw, ",") {
			if p := strings.TrimSpace(item); p != "" {
				paths = append(paths, p)
			}
		}
	}
	if strings.TrimSpace(*title) == "" || len(paths) == 0 {
		return nil, errors.New("укажите --title и --paths (через запятую)")
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	wtRoot, wtBranch, baseSHA, created, err := ensurePairWorktree(ctx, cwd, *branch, *title)
	if err != nil {
		return nil, err
	}
	res, err := c.doJSONRequest(ctx, http.MethodPost, "/api/pair/start", tok, object{
		"title":    strings.TrimSpace(*title),
		"paths":    paths,
		"root":     wtRoot,
		"branch":   wtBranch,
		"base_sha": baseSHA,
		"holder":   strings.TrimSpace(*holder),
	})
	if err != nil {
		return nil, err
	}
	res["worktree_path"] = wtRoot
	res["worktree_created"] = created
	return res, nil
}

func (c client) resolveActivePairRunID(ctx context.Context, tok, cwd string) (int64, error) {
	q := url.Values{}
	q.Set("worktree", cwd)
	resp, err := c.doJSONRequest(ctx, http.MethodGet, "/api/hook/binding?"+q.Encode(), tok, nil)
	if err != nil {
		return 0, err
	}
	raw, err := json.Marshal(resp["bindings"])
	if err != nil {
		return 0, err
	}
	var bindings []struct {
		RunID       int64  `json:"run_id"`
		SessionMode string `json:"session_mode"`
	}
	if err := json.Unmarshal(raw, &bindings); err != nil {
		return 0, err
	}
	for _, b := range bindings {
		if b.SessionMode == "pair" && b.RunID > 0 {
			return b.RunID, nil
		}
	}
	return 0, errors.New("активный pair-запуск для текущего каталога не найден; передайте --run ID")
}

func (c client) pairFinishCmd(ctx context.Context, tok string, args []string) (object, error) {
	f := flags("pair finish")
	runID := f.Int64("run", 0, "")
	summary := f.String("summary", "", "")
	sha := f.String("sha", "", "")
	autoMerge := f.Bool("auto-merge", false, "")
	checksPassed := f.String("checks-passed", "", "")
	escalate := f.Bool("escalate", false, "")
	if err := f.Parse(args); err != nil {
		return nil, err
	}
	if *checksPassed != "true" && *checksPassed != "false" {
		return nil, errors.New("укажите результат проверок: --checks-passed=true или --checks-passed=false")
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	id := *runID
	if id <= 0 {
		id, err = c.resolveActivePairRunID(ctx, tok, cwd)
		if err != nil {
			return nil, err
		}
	}
	headSHA := strings.TrimSpace(*sha)
	if headSHA == "" {
		headSHA, err = runLocalGit(ctx, cwd, "rev-parse", "HEAD")
		if err != nil {
			return nil, err
		}
	}

	payload := object{
		"run_id":              id,
		"sha":                 headSHA,
		"summary":             strings.TrimSpace(*summary),
		"checks_passed":       *checksPassed == "true",
		"auto_merge":          *autoMerge,
		"escalation_override": *escalate,
	}
	if _, statErr := os.Stat(filepath.Join(cwd, "openspec", "architecture.yaml")); statErr == nil {
		if reflOut, reflErr := archCheckCommand([]string{"-reflexion", "-dir", cwd}); reflErr == nil {
			if okVal, ok := reflOut["ok"].(bool); ok {
				payload["reflexion_ok"] = okVal
			}
		} else {
			payload["reflexion_ok"] = false
		}
	}
	if *autoMerge {
		// Pair finish has a shared 20s budget for acceptance and final-tree checks.
		httpClient := *c.http
		httpClient.Timeout = 25 * time.Second
		c.http = &httpClient
	}
	return c.doJSONRequest(ctx, http.MethodPost, "/api/pair/finish", tok, payload)
}

func (c client) pairAbortCmd(ctx context.Context, tok string, args []string) (object, error) {
	f := flags("pair abort")
	runID := f.Int64("run", 0, "")
	if err := f.Parse(args); err != nil {
		return nil, err
	}
	id := *runID
	if id <= 0 {
		cwd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		id, err = c.resolveActivePairRunID(ctx, tok, cwd)
		if err != nil {
			return nil, err
		}
	}
	return c.doJSONRequest(ctx, http.MethodPost, "/api/pair/abort", tok, object{"run_id": id})
}

func (c client) waveCmd(ctx context.Context, args []string, in io.Reader) (object, error) {
	if len(args) == 0 {
		return nil, errors.New("использование: vrn agent wave <spawn|status> [флаги]")
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "spawn":
		f := flags("wave spawn")
		parentRun := f.Int64("parent-run", 0, "")
		workersRaw := f.String("workers", "", "")
		workersFile := f.String("workers-file", "", "")
		if err := f.Parse(rest); err != nil {
			return nil, err
		}
		if *parentRun <= 0 {
			return nil, errors.New("укажите --parent-run ID")
		}
		var data []byte
		var err error
		switch {
		case strings.TrimSpace(*workersFile) != "":
			if *workersFile == "-" {
				data, err = io.ReadAll(io.LimitReader(in, 1<<20))
			} else {
				data, err = os.ReadFile(*workersFile)
			}
		case strings.TrimSpace(*workersRaw) == "-":
			data, err = io.ReadAll(io.LimitReader(in, 1<<20))
		case strings.TrimSpace(*workersRaw) != "":
			data = []byte(*workersRaw)
		default:
			return nil, errors.New("укажите --workers JSON или --workers-file PATH")
		}
		if err != nil {
			return nil, err
		}
		var workers []any
		if err := json.Unmarshal(data, &workers); err != nil {
			return nil, fmt.Errorf("некорректный JSON воркеров: %w", err)
		}
		return c.doJSONRequest(ctx, http.MethodPost, "/api/waves/spawn", "", object{
			"parent_run_id": *parentRun,
			"workers":       workers,
		})
	case "status":
		f := flags("wave status")
		waveFlag := f.String("wave", "", "")
		if err := f.Parse(rest); err != nil {
			return nil, err
		}
		waveID := strings.TrimSpace(*waveFlag)
		if waveID == "" && f.NArg() == 1 {
			waveID = strings.TrimSpace(f.Arg(0))
		}
		if waveID == "" {
			return nil, errors.New("укажите wave_id: vrn agent wave status <wave_id>")
		}
		return c.doJSONRequest(ctx, http.MethodGet, "/api/waves/"+url.PathEscape(waveID), "", nil)
	default:
		return nil, fmt.Errorf("неизвестная подкоманда wave %q (доступны: spawn, status)", sub)
	}
}

type multiFlag []string

func (m *multiFlag) String() string { return strconv.Itoa(len(*m)) }
func (m *multiFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}
