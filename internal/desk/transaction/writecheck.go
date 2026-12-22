package transaction

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/merge"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
	"vernier/internal/security"
)

type WriteRequest struct {
	Rev          int64    `json:"rev" required:"false"`
	Run          int64    `json:"run" required:"false"`
	Plan         int      `json:"plan" required:"false"`
	Task         string   `json:"task" required:"false"`
	Part         string   `json:"part" required:"false"`
	Repo         string   `json:"repo" required:"false"`
	Root         string   `json:"root" required:"false"`
	Branch       string   `json:"branch" required:"false"`
	SHA          string   `json:"sha" required:"false"`
	Holder       string   `json:"holder,omitempty"`
	Paths        []string `json:"paths" required:"false"`
	RemoteClient bool     `json:"remote_client,omitempty" required:"false"`
	RemoteRef    string   `json:"remote_ref,omitempty" required:"false"`
}

type CheckWriteResponse struct {
	Allowed   bool                `json:"allowed"`
	Rev       int64               `json:"rev"`
	Part      string              `json:"part"`
	Run       int64               `json:"run"`
	Holder    string              `json:"holder"`
	PathHints []openspec.PathHint `json:"path_hints,omitempty"`
}

type writeScopeProblemError struct {
	Status    int                 `json:"status"`
	Title     string              `json:"title"`
	Detail    string              `json:"detail"`
	PathHints []openspec.PathHint `json:"path_hints,omitempty"`
}

func (e *writeScopeProblemError) Error() string  { return e.Detail }
func (e *writeScopeProblemError) GetStatus() int { return e.Status }
func (e *writeScopeProblemError) ContentType(string) string {
	return "application/problem+json"
}

// A check is a point-in-time answer to the connected tool. It never advances the desk revision
// and never acquires a lock on global desk_meta, checking only per-task freshness and run validity.
func (a *Services) CheckWrite(ctx context.Context, in WriteRequest) (CheckWriteResponse, error) {
	if in.Rev < 1 || in.Run < 1 ||
		in.Task == "" || in.Part == "" || in.Plan < 1 || in.Repo != a.Project || len(in.Paths) == 0 {
		return CheckWriteResponse{}, deskkit.BadRequest("Проверьте проект, запуск, версию плана и все пути операции.")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var scope runScope
	err := pgx.BeginTxFunc(ctx, a.DB, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		wtx := Work{ctx, tx, a}
		b, err := wtx.activeRunBinding(Command{
			Task: in.Task, Run: in.Run, Part: in.Part,
			Root: in.Root, Branch: in.Branch, SHA: in.SHA, Holder: in.Holder,
		})
		if err != nil {
			return err
		}
		if b.plan != in.Plan || b.updatedRev > in.Rev {
			return stale
		}
		if err := wtx.CheckCritical(in.Task, in.Part); err != nil {
			return err
		}
		if err := wtx.CheckRunTaint(in.Run, in.Task, security.ActionCheckWrite); err != nil {
			return err
		}
		scope = b
		return nil
	})
	remoteRef := strings.TrimSpace(in.RemoteRef)
	remote := in.RemoteClient || remoteRef != ""
	if remoteRef != "" {
		if err := validateRemoteRunRef(in.Run, remoteRef); err != nil {
			return CheckWriteResponse{}, deskkit.BadRequest(err.Error())
		}
	}
	if err == nil && !remote {
		err = a.verifyRunWorktreeHead(ctx, scope, in.Part, in.SHA)
	}
	if errors.Is(err, ErrTaintBlocked) {
		return CheckWriteResponse{}, deskkit.Forbidden(err.Error(), err)
	}
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, stale) {
		return CheckWriteResponse{}, deskkit.Conflict("Проверка "+in.Part+" устарела. Сверьте запуск и план через next.", err)
	}
	if err != nil {
		return CheckWriteResponse{}, err
	}
	var (
		scopeErr error
		hints    []openspec.PathHint
	)
	if remote {
		scopeErr = checkRemoteRelativeWritePaths(scope.paths, in.Paths)
	} else {
		scopeErr = gitcheck.CheckWritePaths(scope.root, scope.paths, in.Paths)
		hints = openspec.ResolvePathHintsFromDir(scope.root, in.Paths)
	}
	if scopeErr != nil {
		detail := in.Part + ": " + scopeErr.Error() + ". Проверьте пути, зафиксируйте находку через vrn agent discover или согласуйте новый план."
		if summary := openspec.FormatPathHintsSummary(hints); summary != "" {
			detail += " " + summary + "."
		}
		return CheckWriteResponse{}, &writeScopeProblemError{
			Status:    http.StatusBadRequest,
			Title:     http.StatusText(http.StatusBadRequest),
			Detail:    detail,
			PathHints: hints,
		}
	}
	return CheckWriteResponse{
		Allowed:   true,
		Rev:       in.Rev,
		Part:      in.Part,
		Run:       in.Run,
		Holder:    scope.holder,
		PathHints: hints,
	}, nil
}

const remoteRunRefPrefix = "refs/vernier/runs/"

func isRemoteStartCommand(c Command) bool {
	return strings.EqualFold(strings.TrimSpace(c.Source), "remote")
}

func commandRemoteRef(c Command) string {
	target := strings.TrimSpace(c.Target)
	if strings.HasPrefix(target, remoteRunRefPrefix) {
		return target
	}
	if strings.EqualFold(strings.TrimSpace(c.Source), "remote") {
		return target
	}
	return ""
}

func isRemoteSubmitCommand(c Command) bool {
	return strings.HasPrefix(strings.TrimSpace(c.Target), remoteRunRefPrefix) ||
		strings.EqualFold(strings.TrimSpace(c.Source), "remote")
}

func validateRemoteRunRef(runID int64, ref string) error {
	ref = strings.TrimSpace(ref)
	if runID <= 0 {
		return errors.New("некорректный идентификатор запуска для remote_ref")
	}
	want := fmt.Sprintf("%s%d", remoteRunRefPrefix, runID)
	if ref != want {
		return fmt.Errorf("некорректный remote_ref %q: ожидается %s", ref, want)
	}
	return nil
}

func configuredGitRemote(ctx context.Context, repoPath string) string {
	if strings.TrimSpace(repoPath) == "" {
		return ""
	}
	remote := strings.TrimSpace(os.Getenv("VRN_GIT_REMOTE"))
	if remote == "" {
		remote = "origin"
	}
	runCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "git",
		"-C", repoPath,
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"config", "--get", "remote."+remote+".url",
	)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"LC_ALL=C",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
	}
	out, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(out)) == "" {
		return ""
	}
	return remote
}

func fetchServerRefFromRemote(ctx context.Context, repoPath, refspec string) error {
	if strings.TrimSpace(refspec) == "" {
		return errors.New("не задан refspec для git fetch")
	}
	remote := configuredGitRemote(ctx, repoPath)
	if remote == "" {
		return errors.New("удалённый репозиторий не настроен")
	}
	fetchCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(fetchCtx, "git",
		"-C", repoPath,
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"fetch", "--no-tags", "--", remote, refspec,
	)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	return cmd.Run()
}

func revParseServerRefCommit(ctx context.Context, repoPath, ref string) (string, error) {
	if strings.TrimSpace(repoPath) == "" || strings.TrimSpace(ref) == "" {
		return "", errors.New("не задан репозиторий или ссылка Git")
	}
	runCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "git",
		"-C", repoPath,
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"rev-parse", "--verify", "--quiet", ref+"^{commit}",
	)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"LC_ALL=C",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ALLOW_PROTOCOL=",
		"GIT_NO_LAZY_FETCH=1",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_OPTIONAL_LOCKS=0",
	}
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("ссылка %s не найдена в серверном Git", ref)
	}
	sha := strings.TrimSpace(string(out))
	if !GitSHAPattern.MatchString(sha) {
		return "", fmt.Errorf("ссылка %s не указывает на корректный коммит", ref)
	}
	return sha, nil
}

func resolveServerRefCommit(ctx context.Context, repoPath, ref string) (string, error) {
	sha, err := revParseServerRefCommit(ctx, repoPath, ref)
	if err == nil {
		return sha, nil
	}
	ref = strings.TrimSpace(ref)
	if ref != "" && fetchServerRefFromRemote(ctx, repoPath, "+"+ref+":"+ref) == nil {
		if fetched, retryErr := revParseServerRefCommit(ctx, repoPath, ref); retryErr == nil {
			return fetched, nil
		}
	}
	return "", err
}

func ffRemoteBranchIfClean(ctx context.Context, repoPath, branch string) {
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	env := append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	headCmd := exec.CommandContext(runCtx, "git", "-C", repoPath, "-c", "core.hooksPath=/dev/null", "symbolic-ref", "--short", "HEAD")
	headCmd.Env = env
	if out, err := headCmd.Output(); err != nil || strings.TrimSpace(string(out)) != branch {
		return
	}
	statusCmd := exec.CommandContext(runCtx, "git", "-C", repoPath, "-c", "core.hooksPath=/dev/null", "status", "--porcelain")
	statusCmd.Env = env
	if out, err := statusCmd.Output(); err != nil || strings.TrimSpace(string(out)) != "" {
		return
	}
	mergeCmd := exec.CommandContext(runCtx, "git", "-C", repoPath, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false",
		"merge", "--ff-only", "--no-edit", "--no-stat", "FETCH_HEAD")
	mergeCmd.Env = env
	_ = mergeCmd.Run()
}

func fetchRemoteStartCommit(ctx context.Context, r gitcheck.Repository, c Command) {
	if remoteRef := commandRemoteRef(c); remoteRef != "" {
		if fetchServerRefFromRemote(ctx, r.Path, "+"+remoteRef+":"+remoteRef) == nil && r.CheckCommit(ctx, c.SHA) == nil {
			return
		}
	}
	if branch := strings.TrimSpace(r.Branch); branch != "" {
		if fetchServerRefFromRemote(ctx, r.Path, "refs/heads/"+branch+":refs/heads/"+branch) == nil && r.CheckCommit(ctx, c.SHA) == nil {
			return
		}
		if fetchServerRefFromRemote(ctx, r.Path, branch) == nil {
			ffRemoteBranchIfClean(ctx, r.Path, branch)
			if r.CheckCommit(ctx, c.SHA) == nil {
				return
			}
		}
	}
	for _, refspec := range []string{strings.TrimSpace(c.Branch), c.SHA} {
		if refspec == "" || refspec == strings.TrimSpace(r.Branch) {
			continue
		}
		if refspec == c.SHA && !GitSHAPattern.MatchString(c.SHA) {
			continue
		}
		if fetchServerRefFromRemote(ctx, r.Path, refspec) == nil && r.CheckCommit(ctx, c.SHA) == nil {
			return
		}
	}
}

func verifyRemoteStartCommit(ctx context.Context, r gitcheck.Repository, c Command) (string, error) {
	if strings.TrimSpace(c.Root) == "" || strings.TrimSpace(c.Branch) == "" || strings.TrimSpace(c.Branch) == r.Branch {
		return "", errors.New("нужна рабочая ветка и каталог запуска")
	}
	if err := r.CheckCommit(ctx, c.SHA); err != nil {
		fetchRemoteStartCommit(ctx, r, c)
		if retryErr := r.CheckCommit(ctx, c.SHA); retryErr != nil {
			return "", retryErr
		}
	}
	return c.SHA, nil
}

func verifyRemoteRunSubmitCommit(ctx context.Context, r gitcheck.Repository, b runScope, runID int64, part, sha, remoteRef string) (string, error) {
	if err := validateRemoteRunRef(runID, remoteRef); err != nil {
		return "", problem(part + ": " + err.Error())
	}
	refSHA, err := resolveServerRefCommit(ctx, r.Path, remoteRef)
	if err != nil {
		return "", problem(part + ": " + err.Error() + ". Выполните git push в " + remoteRef + ".")
	}
	if refSHA != sha && fetchServerRefFromRemote(ctx, r.Path, "+"+remoteRef+":"+remoteRef) == nil {
		if refreshed, retryErr := revParseServerRefCommit(ctx, r.Path, remoteRef); retryErr == nil {
			refSHA = refreshed
		}
	}
	if refSHA != sha {
		return "", problem(part + ": SHA в " + remoteRef + " не совпадает с переданным -sha.")
	}
	if err := r.CheckCommit(ctx, sha); err != nil {
		return "", problem(part + ": " + err.Error())
	}
	if !r.Contains(ctx, b.base, sha) {
		return "", problem(part + ": HEAD изменился или не содержит исходный коммит запуска. Сверьте ветку и SHA.")
	}
	return refSHA, nil
}

func remoteCandidateStillCurrent(ctx context.Context, r gitcheck.Repository, d gitcheck.Divergence, sha, remoteRef string) bool {
	if d.Target != r.Branch || d.BranchSHA != sha || d.TargetSHA == "" {
		return false
	}
	target, err := r.Head(ctx, r.Branch)
	if err != nil || target != d.TargetSHA {
		return false
	}
	if remoteRef != "" {
		refSHA, err := resolveServerRefCommit(ctx, r.Path, remoteRef)
		return err == nil && refSHA == sha
	}
	return r.CheckCommit(ctx, sha) == nil
}

func isRemoteBranchTipMismatchErr(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, stale) || strings.Contains(err.Error(), "вершины веток изменились")
}

func remoteCandidateInput(ctx context.Context, c Command, r gitcheck.Repository, submitting bool) merge.Candidate {
	cand := candidateFromCommand(c)
	if !submitting {
		if targetHead, err := r.Head(ctx, r.Branch); err == nil && targetHead == c.SHA {
			cand.Branch = r.Branch
		}
	}
	return cand
}

func preflightCandidateForCommand(
	ctx context.Context,
	q *dbgen.Queries,
	c Command,
	r gitcheck.Repository,
	scope []string,
	submitting, isRemote bool,
	remoteRef string,
) (gitcheck.Divergence, string, error) {
	if !isRemote {
		return preflightCandidate(ctx, q, c, r, scope, submitting)
	}
	parts, err := merge.LoadPendingParts(ctx, q, r, reviewpolicy.JSONPathsToStrings)
	if err != nil {
		return gitcheck.Divergence{}, "", err
	}
	digest := merge.PendingPartsDigest(parts)
	d, err := merge.EvaluateCandidate(ctx, remoteCandidateInput(ctx, c, r, submitting), r, scope, parts, submitting)
	if isRemoteBranchTipMismatchErr(err) && remoteCandidateStillCurrent(ctx, r, d, c.SHA, remoteRef) {
		return d, digest, nil
	}
	return d, digest, err
}

func checkCandidateForCommand(w Work, c Command, r gitcheck.Repository, scope []string, submitting, isRemote bool, remoteRef string) error {
	if !isRemote {
		return w.checkCandidate(c, r, scope, submitting)
	}
	parts, err := merge.LoadPendingParts(w.Context, dbgen.New(w.Tx), r, reviewpolicy.JSONPathsToStrings)
	if err != nil {
		return err
	}
	if pf := ActionPreflightFromContext(w.Context); pf.matchesCandidate(c, r.Key, scope, submitting) {
		if pf.candDigest == merge.PendingPartsDigest(parts) {
			if pf.candErr != nil {
				return pf.candErr
			}
			if !remoteCandidateStillCurrent(w.Context, r, pf.candDiv, c.SHA, remoteRef) {
				return stale
			}
			return nil
		}
	}
	d, err := merge.EvaluateCandidate(w.Context, remoteCandidateInput(w.Context, c, r, submitting), r, scope, parts, submitting)
	if isRemoteBranchTipMismatchErr(err) && remoteCandidateStillCurrent(w.Context, r, d, c.SHA, remoteRef) {
		return nil
	}
	return err
}

// checkRemoteRelativeWritePaths validates client-supplied relative write paths purely against
// allowed scope rules without touching the client's filesystem.
func checkRemoteRelativeWritePaths(scope, paths []string) error {
	if len(paths) == 0 {
		return errors.New("укажите все пути для записи")
	}
	allowed, err := gitcheck.NormalizeScope(scope)
	if err != nil {
		return err
	}
	allowedSet := make(map[string]bool, len(allowed))
	for _, entry := range allowed {
		allowedSet[entry] = true
	}
	for _, raw := range paths {
		norm, err := normalizeAndValidateRemoteRelativePath(raw)
		if err != nil {
			return err
		}
		if !remoteScopeContains(allowedSet, norm) {
			return fmt.Errorf("путь %q вне утверждённой области изменений", raw)
		}
	}
	return nil
}

func normalizeAndValidateRemoteRelativePath(raw string) (string, error) {
	if raw == "" || strings.TrimSpace(raw) != raw || !utf8.ValidString(raw) {
		return "", fmt.Errorf("недопустимый путь %q в рабочем дереве", raw)
	}
	for _, r := range raw {
		if unicode.IsControl(r) {
			return "", fmt.Errorf("недопустимый путь %q в рабочем дереве", raw)
		}
	}
	if strings.Contains(raw, "\\") || filepath.IsAbs(raw) || strings.HasPrefix(raw, "/") || (len(raw) >= 2 && raw[1] == ':') {
		return "", fmt.Errorf("недопустимый абсолютный путь %q: удалённый клиент должен передавать относительный путь", raw)
	}
	name := raw
	for strings.HasPrefix(name, "./") && len(name) > 2 {
		name = name[2:]
	}
	if name == "" || name == "." || name == ".." {
		return "", fmt.Errorf("недопустимый путь %q в рабочем дереве", raw)
	}
	trimmed := strings.TrimSuffix(name, "/")
	if trimmed == "" {
		return "", fmt.Errorf("недопустимый путь %q в рабочем дереве", raw)
	}
	for seg := range strings.SplitSeq(trimmed, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.EqualFold(seg, ".git") {
			return "", fmt.Errorf("недопустимый путь %q в рабочем дереве", raw)
		}
	}
	return name, nil
}

func remoteScopeContains(allowed map[string]bool, name string) bool {
	if allowed[name] {
		return true
	}
	for i, r := range name {
		if r == '/' && allowed[name[:i+1]] {
			return true
		}
	}
	return false
}

func DecodeRunPaths(raw json.RawMessage) ([]string, error) { return deskkit.DecodeRunPaths(raw) }
func RunTaskNumber(p *int32) int                           { return deskkit.RunTaskNumber(p) }
func FormatOverlapPaths(paths []string) string             { return deskkit.FormatOverlapPaths(paths) }

func (a *Services) verifyRunWorktreeHead(ctx context.Context, b runScope, part, sha string) error {
	r, _ := a.RepoForBranch(b.repo, b.targetBranch)
	head, err := r.WorktreeHead(ctx, b.root, b.branch)
	if err != nil {
		return problem(part + ": " + err.Error() + ". Проверьте next.")
	}
	if head != sha || !r.Contains(ctx, b.base, head) {
		return problem(part + ": HEAD изменился или не содержит исходный коммит запуска. Сверьте ветку и SHA.")
	}
	return nil
}
