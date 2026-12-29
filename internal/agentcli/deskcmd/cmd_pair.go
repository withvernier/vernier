package deskcmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"vernier/internal/agentcli/codecheck"
	"vernier/internal/agentcli/deskclient"
	"vernier/internal/gitcheck"
)

// PairPreviewOut receives the pre-acceptance commit list and aggregate diff summary.
var PairPreviewOut io.Writer = os.Stderr

const pairHelpText = `Использование:
  vrn pair start --title "TITLE" --paths "a,b" [--branch NAME] [--root DIR] [--base-sha SHA] [--repo KEY] [--holder NAME]
  vrn pair finish [--run ID] [--summary "TEXT"] [--auto-merge] --checks-passed=true|false
  vrn pair abort [--run ID]

В --paths существующие каталоги распознаются автоматически. Для нового каталога добавьте / в конце пути (например, src/).

Интерактивный операторский режим pair fast-track (только для оператора, недоступен агенту).`

// RunOperatorPair executes operator-only `vrn pair start|finish|abort`.
func RunOperatorPair(ctx context.Context, port int, args []string, out io.Writer) error {
	if deskclient.WantsHelpFunc(args) || len(args) == 0 {
		_, err := fmt.Fprintln(out, pairHelpText)
		if len(args) == 0 {
			return errors.New("укажите подкоманду: vrn pair <start|finish|abort>")
		}
		return err
	}
	c := deskclient.LocalWithActor(port, "operator") //nolint:contextcheck // deskclient.LocalWithActor takes no context
	defer c.Close()
	return RunOperatorPairWithClient(c, ctx, args, out)
}

// RunOperatorPairWithClient executes operator-only `vrn pair start|finish|abort` using an explicit local or remote client.
func RunOperatorPairWithClient(c deskclient.Client, ctx context.Context, args []string, out io.Writer) error {
	if deskclient.WantsHelpFunc(args) || len(args) == 0 {
		_, err := fmt.Fprintln(out, pairHelpText)
		if len(args) == 0 {
			return errors.New("укажите подкоманду: vrn pair <start|finish|abort>")
		}
		return err
	}
	if c.ConfigErr != nil {
		return c.ConfigErr
	}
	sub := args[0]
	rest := args[1:]

	var (
		res object
		err error
	)
	switch sub {
	case "start":
		res, err = pairStartCmd(c, ctx, "", rest)
	case "finish":
		res, err = PairFinishCmd(c, ctx, "", rest)
	case "abort":
		res, err = pairAbortCmd(c, ctx, "", rest)
	default:
		return fmt.Errorf("неизвестная подкоманда vrn pair %q (доступны: start, finish, abort)", sub)
	}
	return writeJSONOut(out, res, err)
}

func LoadOperatorBearerToken() string {
	return deskclient.LocalOperatorToken()
}

func doJSONRequest(c deskclient.Client, ctx context.Context, method, path, bearer string, payload any) (object, error) {
	var data []byte
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		data = raw
	}
	res, err := c.DoDesk(ctx, method, path, data, bearer)
	if err != nil {
		return nil, deskclient.UnwrapProjectIsolationError(err)
	}
	defer res.Body.Close()

	if reason, authErr := deskclient.InspectAuthStatus(res, method, path, c.IsRemote()); authErr != nil {
		return nil, authErr
	} else if res.StatusCode != http.StatusOK {
		if reason == "" && res.StatusCode != http.StatusForbidden {
			reason = deskclient.RefusalReason(res)
		}
		if reason != "" {
			return nil, errors.New(reason)
		}
		if res.StatusCode >= 500 {
			return nil, fmt.Errorf("%w: HTTP %d", deskclient.ErrTemporary, res.StatusCode)
		}
		return nil, fmt.Errorf("%s %s: HTTP %d", method, path, res.StatusCode)
	}
	var out object
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&out); err != nil {
		return nil, errors.New("не удалось прочитать ответ Vernier")
	}
	return out, nil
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
	top, err := deskclient.RunLocalGit(ctx, cwd, "rev-parse", "--path-format=absolute", "--show-toplevel")
	if err != nil {
		return "", "", "", false, err
	}
	if resolved, e := filepath.EvalSymlinks(top); e == nil {
		top = resolved
	}
	gitDir, err := deskclient.RunLocalGit(ctx, top, "rev-parse", "--path-format=absolute", "--git-dir")
	if err != nil {
		return "", "", "", false, err
	}
	if resolved, e := filepath.EvalSymlinks(gitDir); e == nil {
		gitDir = resolved
	}
	commonDir, err := deskclient.RunLocalGit(ctx, top, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", "", "", false, err
	}
	if resolved, e := filepath.EvalSymlinks(commonDir); e == nil {
		commonDir = resolved
	}
	curBranch, _ := deskclient.RunLocalGit(ctx, top, "branch", "--show-current")

	isLinkedWorktree := gitDir != commonDir
	if isLinkedWorktree && curBranch != "" && curBranch != "main" && curBranch != "master" &&
		(requestedBranch == "" || requestedBranch == curBranch) {
		head, err := deskclient.RunLocalGit(ctx, top, "rev-parse", "HEAD")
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
	if _, err := deskclient.RunLocalGit(ctx, repoBase, "worktree", "add", "-b", branch, wtRoot, "HEAD"); err != nil {
		return "", "", "", false, err
	}
	if resolved, e := filepath.EvalSymlinks(wtRoot); e == nil {
		wtRoot = resolved
	}
	head, err := deskclient.RunLocalGit(ctx, wtRoot, "rev-parse", "HEAD")
	if err != nil {
		return "", "", "", false, err
	}
	return wtRoot, branch, head, true, nil
}

func pairStartCmd(c deskclient.Client, ctx context.Context, tok string, args []string) (object, error) {
	if c.ConfigErr != nil {
		return nil, c.ConfigErr
	}
	f := deskclient.Flags("pair start")
	title := f.String("title", "", "")
	var pathsRaw multiFlag
	f.Var(&pathsRaw, "paths", "")
	branch := f.String("branch", "", "")
	rootFlag := f.String("root", "", "")
	baseSHAFlag := f.String("base-sha", "", "")
	repoFlag := f.String("repo", "", "")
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
	var (
		wtRoot, wtBranch, baseSHA string
		created                   bool
		err                       error
	)
	if explicitRoot := strings.TrimSpace(*rootFlag); explicitRoot != "" {
		wtRoot = explicitRoot
		wtBranch = strings.TrimSpace(*branch)
		if wtBranch == "" {
			return nil, errors.New("при указании --root укажите --branch")
		}
		baseSHA = strings.TrimSpace(*baseSHAFlag)
	} else {
		cwd, cwdErr := os.Getwd()
		if cwdErr != nil {
			return nil, cwdErr
		}
		wtRoot, wtBranch, baseSHA, created, err = ensurePairWorktree(ctx, cwd, *branch, *title)
		if err != nil {
			if c.IsRemote() {
				return nil, fmt.Errorf("для удалённого vrn-desk укажите --root и --branch (или запустите команду из локального Git-репозитория): %w", err)
			}
			return nil, err
		}
	}
	payload := object{
		"title":    strings.TrimSpace(*title),
		"paths":    paths,
		"root":     wtRoot,
		"branch":   wtBranch,
		"base_sha": baseSHA,
		"holder":   strings.TrimSpace(*holder),
	}
	if repo := strings.TrimSpace(*repoFlag); repo != "" {
		payload["repo"] = repo
	}
	res, err := doJSONRequest(c, ctx, http.MethodPost, "/api/pair/start", tok, payload)
	if err != nil {
		return nil, err
	}
	res["worktree_path"] = wtRoot
	res["worktree_created"] = created
	return res, nil
}

type pairBinding struct {
	RunID        int64  `json:"run_id"`
	SessionMode  string `json:"session_mode"`
	WorktreePath string `json:"worktree_path"`
	Branch       string `json:"branch"`
	BaseSHA      string `json:"base_sha"`
}

func fetchPairBindings(c deskclient.Client, ctx context.Context, tok string, q url.Values) ([]pairBinding, error) {
	path := "/api/hook/binding"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	resp, err := doJSONRequest(c, ctx, http.MethodGet, path, tok, nil)
	if err != nil {
		return nil, err
	}
	var all []pairBinding
	if raw, ok := resp["bindings"]; ok && raw != nil {
		if b, err := json.Marshal(raw); err == nil {
			_ = json.Unmarshal(b, &all)
		}
	}
	if len(all) == 0 {
		if raw, ok := resp["binding"]; ok && raw != nil {
			if b, err := json.Marshal(raw); err == nil {
				var single pairBinding
				if json.Unmarshal(b, &single) == nil && single.RunID > 0 {
					all = append(all, single)
				}
			}
		}
	}
	out := make([]pairBinding, 0, len(all))
	for _, b := range all {
		if b.SessionMode == "pair" && b.RunID > 0 {
			out = append(out, b)
		}
	}
	return out, nil
}

func resolveActivePairBinding(c deskclient.Client, ctx context.Context, tok, cwd string) (pairBinding, error) {
	q := url.Values{}
	q.Set("worktree", cwd)
	matched, err := fetchPairBindings(c, ctx, tok, q)
	if err != nil {
		return pairBinding{}, err
	}
	if len(matched) > 0 {
		return matched[0], nil
	}
	active, err := fetchPairBindings(c, ctx, tok, nil)
	if err != nil {
		return pairBinding{}, err
	}
	if len(active) == 1 {
		return active[0], nil
	}
	if len(active) > 1 {
		ids := make([]string, 0, len(active))
		for _, b := range active {
			ids = append(ids, strconv.FormatInt(b.RunID, 10))
		}
		return pairBinding{}, fmt.Errorf("найдено несколько активных pair-запусков (%s); укажите --run ID", strings.Join(ids, ", "))
	}
	return pairBinding{}, errors.New("активный pair-запуск для текущего каталога не найден; передайте --run ID")
}

func resolvePairBindingByRun(c deskclient.Client, ctx context.Context, tok string, runID int64) (pairBinding, bool, error) {
	q := url.Values{}
	q.Set("run", strconv.FormatInt(runID, 10))
	matched, err := fetchPairBindings(c, ctx, tok, q)
	if err != nil {
		if errors.Is(err, deskclient.ErrUnauthorized) || errors.Is(err, deskclient.ErrProjectIsolationMismatch) {
			return pairBinding{}, false, err
		}
		return pairBinding{}, false, nil
	}
	for _, b := range matched {
		if b.RunID == runID {
			return b, true, nil
		}
	}
	return pairBinding{}, false, nil
}

func hasGitDir(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(path, ".git"))
	return err == nil
}

func shortGitSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func renderPairFinishPreview(ctx context.Context, w io.Writer, targetDir, baseSHA, headSHA string) {
	if w == nil || !isExistingDir(targetDir) {
		return
	}
	baseSHA = strings.TrimSpace(baseSHA)
	headSHA = strings.TrimSpace(headSHA)
	if baseSHA == "" || headSHA == "" {
		return
	}
	prev, err := (gitcheck.Repository{Path: targetDir}).PairRangePreview(ctx, baseSHA, headSHA)
	if err != nil {
		_, _ = fmt.Fprintf(w, "Предпросмотр диапазона pair (%s..%s): %v\n", shortGitSHA(baseSHA), shortGitSHA(headSHA), err)
		return
	}
	_, _ = fmt.Fprintf(w, "Предпросмотр результата pair (%s..%s, коммитов: %d):\n", shortGitSHA(baseSHA), shortGitSHA(headSHA), len(prev.Commits))
	for i, c := range prev.Commits {
		_, _ = fmt.Fprintf(w, "  %d. %s %s\n", i+1, shortGitSHA(c.SHA), c.Subject)
	}
	if strings.TrimSpace(prev.DiffStat) != "" {
		_, _ = fmt.Fprintf(w, "Совокупный diff (%s..%s):\n%s\n", shortGitSHA(baseSHA), shortGitSHA(headSHA), prev.DiffStat)
	}
}

func isExistingDir(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func PairFinishCmd(c deskclient.Client, ctx context.Context, tok string, args []string) (object, error) {
	if c.ConfigErr != nil {
		return nil, c.ConfigErr
	}
	f := deskclient.Flags("pair finish")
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
	var binding pairBinding
	worktreeDir := ""
	headSHA := strings.TrimSpace(*sha)
	if id <= 0 {
		var err error
		binding, err = resolveActivePairBinding(c, ctx, tok, cwd)
		if err != nil {
			return nil, err
		}
		id = binding.RunID
		worktreeDir = strings.TrimSpace(binding.WorktreePath)
	} else if headSHA == "" || c.IsRemote() || isExistingDir(filepath.Join(cwd, "openspec")) || hasGitDir(cwd) {
		resolved, ok, bindErr := resolvePairBindingByRun(c, ctx, tok, id)
		if bindErr != nil {
			return nil, bindErr
		}
		if ok {
			binding = resolved
			worktreeDir = strings.TrimSpace(resolved.WorktreePath)
		}
	}
	localWorktree := isExistingDir(worktreeDir)
	useLocalCheckout := localWorktree || !c.IsRemote()
	targetDir := cwd
	if localWorktree {
		targetDir = worktreeDir
	}
	if headSHA == "" {
		if localWorktree || (*runID <= 0 && !c.IsRemote()) {
			headSHA, err = deskclient.RunLocalGit(ctx, targetDir, "rev-parse", "HEAD")
			if err != nil {
				return nil, err
			}
		}
	}
	if useLocalCheckout {
		renderPairFinishPreview(ctx, PairPreviewOut, targetDir, binding.BaseSHA, headSHA)
	}

	payload := object{
		"run_id":              id,
		"sha":                 headSHA,
		"summary":             strings.TrimSpace(*summary),
		"checks_passed":       *checksPassed == "true",
		"auto_merge":          *autoMerge,
		"escalation_override": *escalate,
	}
	if useLocalCheckout {
		if _, statErr := os.Stat(filepath.Join(targetDir, "openspec", "architecture.yaml")); statErr == nil {
			if reflOut, reflErr := codecheck.RunArchCheck(codecheck.ArchCheckOptions{Reflexion: true, Dir: targetDir}); reflErr == nil { //nolint:contextcheck // codecheck.RunArchCheck takes no context
				if okVal, ok := reflOut["ok"].(bool); ok {
					payload["reflexion_ok"] = okVal
				}
			} else {
				payload["reflexion_ok"] = false
			}
		}
	}
	if *autoMerge && c.HTTP != nil {
		// Pair finish has a shared 20s budget for acceptance and final-tree checks.
		minTimeout := 25 * time.Second
		if c.IsRemote() {
			minTimeout = 45 * time.Second
		}
		if c.HTTP.Timeout > 0 && c.HTTP.Timeout < minTimeout {
			httpClient := *c.HTTP
			httpClient.Timeout = minTimeout
			c.HTTP = &httpClient
		}
	}
	return doJSONRequest(c, ctx, http.MethodPost, "/api/pair/finish", tok, payload)
}

func pairAbortCmd(c deskclient.Client, ctx context.Context, tok string, args []string) (object, error) {
	if c.ConfigErr != nil {
		return nil, c.ConfigErr
	}
	f := deskclient.Flags("pair abort")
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
		binding, err := resolveActivePairBinding(c, ctx, tok, cwd)
		if err != nil {
			return nil, err
		}
		id = binding.RunID
	}
	return doJSONRequest(c, ctx, http.MethodPost, "/api/pair/abort", tok, object{"run_id": id})
}

func RunWaveSpawn(c deskclient.Client, ctx context.Context, parentRun int64, workersRaw, workersFile string, in io.Reader) (object, error) {
	if parentRun <= 0 {
		return nil, errors.New("укажите --parent-run ID")
	}
	var data []byte
	var err error
	switch {
	case strings.TrimSpace(workersFile) != "":
		if workersFile == "-" {
			data, err = io.ReadAll(io.LimitReader(in, 1<<20))
		} else {
			data, err = os.ReadFile(workersFile)
		}
	case strings.TrimSpace(workersRaw) == "-":
		data, err = io.ReadAll(io.LimitReader(in, 1<<20))
	case strings.TrimSpace(workersRaw) != "":
		data = []byte(workersRaw)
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
	return doJSONRequest(c, ctx, http.MethodPost, "/api/waves/spawn", "", object{
		"parent_run_id": parentRun,
		"workers":       workers,
	})
}

func RunWaveStatus(c deskclient.Client, ctx context.Context, waveFlag, waveArg string) (object, error) {
	waveID := strings.TrimSpace(waveFlag)
	if waveID == "" {
		waveID = strings.TrimSpace(waveArg)
	}
	if waveID == "" {
		return nil, errors.New("укажите wave_id: vrn agent wave status <wave_id>")
	}
	return doJSONRequest(c, ctx, http.MethodGet, "/api/waves/"+url.PathEscape(waveID), "", nil)
}
