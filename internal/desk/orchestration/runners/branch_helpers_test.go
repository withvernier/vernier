package runners_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	deskruntime "vernier/internal/desk/runtime"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
)

type ProjectBranchSwitchRequest struct {
	Branch         string `json:"branch"`
	CreateFromBase bool   `json:"create_from_base" required:"false"`
	SyncCheckout   bool   `json:"sync_checkout" required:"false"`
}

type ProjectBranchSwitchResponse struct {
	BaseBranch   string `json:"base_branch"`
	ActiveBranch string `json:"active_branch"`
}

type branchMirrorHandle struct{ app *App }

func branchesFor(a *App) branchMirrorHandle { return branchMirrorHandle{app: a} }

func (b branchMirrorHandle) ActiveBranch() string { return b.app.activeBranchName() }

func (a *App) activeBranchName() string {
	a.branchMu.RLock()
	b := a.activeBranch
	a.branchMu.RUnlock()
	if b != "" {
		return b
	}
	if r, ok := a.repos[a.project]; ok && strings.TrimSpace(r.Branch) != "" {
		return strings.TrimSpace(r.Branch)
	}
	return "main"
}

func (a *App) registerBranchAndPairAPI(api huma.API) {
	deskruntime.RegisterPairAPI(api, deskruntime.PairHandlers{
		Start: a.transactions().PairStart, Finish: a.transactions().PairFinish, Abort: a.transactions().PairAbort,
	})
	deskruntime.RegisterWaveAPI(api, deskruntime.WaveHandlers{
		Spawn: a.transactions().WaveSpawn, Status: a.transactions().WaveStatus,
	})
	huma.Register(api, huma.Operation{
		OperationID: "post-project-branch", Method: http.MethodPost, Path: "/api/project/branch",
	}, func(ctx context.Context, in *struct{ Body ProjectBranchSwitchRequest }) (*struct{ Body ProjectBranchSwitchResponse }, error) {
		var updated dbgen.SetProjectActiveBranchRow
		var nextRev int64
		err := pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
			q := dbgen.New(tx)
			var txErr error
			updated, txErr = q.SetProjectActiveBranch(ctx, dbgen.SetProjectActiveBranchParams{
				Repo:         a.project,
				ActiveBranch: strings.TrimSpace(in.Body.Branch),
			})
			if txErr != nil {
				return txErr
			}
			nextRev, txErr = q.BumpDeskRev(ctx)
			return txErr
		})
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		a.branchMu.Lock()
		a.baseBranch = strings.TrimSpace(updated.BaseBranch)
		a.activeBranch = strings.TrimSpace(updated.ActiveBranch)
		a.branchMu.Unlock()
		a.stream.Publish(deskkit.StreamEvent{Rev: nextRev, Kind: "git"})
		return &struct{ Body ProjectBranchSwitchResponse }{Body: ProjectBranchSwitchResponse{
			BaseBranch: updated.BaseBranch, ActiveBranch: updated.ActiveBranch,
		}}, nil
	})
}

func (a *App) tryPairAutoMerge(ctx context.Context, repo gitcheck.Repository, finish deskruntime.PairFinishResponse, _ string, sha string) (bool, error) {
	branch := strings.TrimSpace(repo.Branch)
	if branch == "" {
		branch = a.activeBranchName()
	}
	ref := "refs/heads/" + branch
	env := []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	anc := exec.CommandContext(ctx, "git", "-C", repo.Path, "merge-base", "--is-ancestor", ref, sha)
	anc.Env = env
	if out, err := anc.CombinedOutput(); err != nil {
		return false, fmt.Errorf("not fast-forward onto %s: %w (%s)", branch, err, strings.TrimSpace(string(out)))
	}
	upd := exec.CommandContext(ctx, "git", "-C", repo.Path, "update-ref", ref, sha)
	upd.Env = env
	if out, err := upd.CombinedOutput(); err != nil {
		return false, fmt.Errorf("update-ref %s: %w (%s)", ref, err, strings.TrimSpace(string(out)))
	}
	if err := dbgen.New(a.db).PairInsertMergeLog(ctx, dbgen.PairInsertMergeLogParams{
		Repo: repo.Key, Branch: branch, AppliedSha: sha, SourceSha: sha,
		TaskID: finish.TaskID, RequestID: finish.RequestID,
	}); err != nil {
		return false, err
	}
	return true, nil
}

func gitInDir(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return desktest.RunGit(t, dir, args...)
}

func commitFileInWorktree(t *testing.T, dir, rel, content, msg string) string {
	t.Helper()
	return desktest.WriteAndCommit(t, dir, rel, content, msg)
}

func attachOperatorSession(req *http.Request, h http.Handler, host string) {
	if ck := operatorCookieForHandler(h, host); ck != nil {
		req.AddCookie(ck)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
	}
}

func postFeature(h http.Handler, cmd Command) *httptest.ResponseRecorder {
	raw, err := json.Marshal(cmd)
	if err != nil {
		panic(err)
	}
	req := httptest.NewRequest(http.MethodPost, origin+"/api/action", bytes.NewReader(raw))
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", origin)
	attachOperatorSession(req, h, testHost)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func acceptedAction(t *testing.T, rec *httptest.ResponseRecorder) transaction.Result {
	t.Helper()
	var result transaction.Result
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &result) != nil {
		t.Fatalf("action failed: HTTP %d: %s", rec.Code, rec.Body)
	}
	return result
}

func criticalAccept(t *testing.T, c *client, cmd Command) transaction.Result {
	t.Helper()
	cmd.Rev = c.Rev
	result := acceptedAction(t, postFeature(c.handler, cmd))
	c.read(t)
	return result
}
