package coordination_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/transaction"
)

type operatorLocaleRuntimeHost struct{}

func (operatorLocaleRuntimeHost) ListenPort() string     { return "8791" }
func (operatorLocaleRuntimeHost) OperatorToken() string  { return "" }
func (operatorLocaleRuntimeHost) ConnectorToken() string { return "" }

func exerciseOperatorLocaleMiddleware(svc *coordination.Services, role deskkit.PrincipalRole, path, ui, language string) context.Context {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("X-VRN-Desk", ui)
	req.Header.Set("Accept-Language", language)
	req = req.WithContext(deskkit.WithPrincipal(req.Context(), deskkit.Principal{Role: role}))
	var ctx context.Context
	svc.OperatorLocaleMiddleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		ctx = r.Context()
	})).ServeHTTP(httptest.NewRecorder(), req)
	return ctx
}

func setOperatorLocaleTestEnvironment(t *testing.T) {
	t.Helper()
	for _, key := range []string{"VRN_LANG", "LC_ALL", "LC_MESSAGES"} {
		t.Setenv(key, "")
	}
	t.Setenv("LANG", "ja_JP.UTF-8")
	t.Setenv("VRN_PROMPTS_DIR", t.TempDir())
}

func TestOperatorLocaleDispatchAndResume(t *testing.T) {
	setOperatorLocaleTestEnvironment(t)
	svc := &coordination.Services{Host: coordination.Host{RuntimeHost: operatorLocaleRuntimeHost{}}}
	sup := svc.AttachCoordinatorSupervisor()
	d := coordination.CoordinatorDispatch{TaskKey: "VRN-1158", PartKey: "R3"}
	worktree := t.TempDir()
	const coordinatorPath = "/api/coordinator/status"
	operator := deskkit.RoleOperator
	for _, tc := range []struct {
		role                     deskkit.PrincipalRole
		path, ui, language, want string
		requestScoped            bool
	}{
		{operator, coordinatorPath, "1", "", "Japanese (ja)", false},
		{operator, coordinatorPath, "1", "en;q=0.2, fr-CA;q=0.9", "French (fr)", false},
		{operator, coordinatorPath, "1", "", "French (fr)", false},
		{operator, coordinatorPath, "1", "xx-ZZ, *;q=0.5, es;q=0", "French (fr)", false},
		{operator, coordinatorPath, "", "de", "German (de)", true},
		{operator, coordinatorPath, "", "de", "French (fr)", false},
		{operator, "/api/state", "1", "de", "French (fr)", false},
		{deskkit.RoleAgent, coordinatorPath, "1", "de", "French (fr)", false},
		{deskkit.RoleConnector, coordinatorPath, "1", "de", "French (fr)", false},
		{deskkit.RoleUnknown, coordinatorPath, "1", "de", "French (fr)", false},
		{operator, coordinatorPath, "1", "en", "English (en)", false},
	} {
		requestCtx := exerciseOperatorLocaleMiddleware(svc, tc.role, tc.path, tc.ui, tc.language)
		ctx := t.Context()
		if tc.requestScoped {
			ctx = requestCtx
		}
		prompt, err := sup.BuildPrompt(ctx, nil, d, "task", 1, "worker", worktree, "coord/worker", "main")
		assertOperatorLocalePrompt(t, "dispatch", prompt, err, tc.want)
		for _, native := range []bool{false, true} {
			prompt, err := sup.BuildResumePrompt(ctx, nil, d, d, "task", 1, "worker", worktree, "coord/worker", "main", "", "", native)
			assertOperatorLocalePrompt(t, "resume", prompt, err, tc.want)
		}
	}
}

func TestOperatorLocaleBackgroundPlan(t *testing.T) {
	setOperatorLocaleTestEnvironment(t)
	f, _, _ := newSupervisorFixture(t)
	allowTestBinaries(f, "/bin/sh")
	saveShellProfile(t, f, "plan-sh", "Planning runner", "cat\nprintf 'CWD=ready\\n'")
	exerciseOperatorLocaleMiddleware(f.app.coordination(), deskkit.RoleOperator, "/api/coordinator/status", "1", "fr")

	var task transaction.Result
	f.mustOperatorJSON(t, http.MethodPost, "/api/action", Command{
		Action: "create", Title: "Task to plan", Body: "Task description", Repo: f.app.project, Rev: f.currentRev(t),
	}, &task)
	dispatch := startTestPlanDispatch(t, f, task.Task, true)
	assertOperatorLocalePrompt(t, "plan", waitForPlanPrompt(t, f, dispatch.ID), nil, "French (fr)")
	waitForDispatchTerminal(t, f, dispatch.ID, 10*time.Second)
}

func assertOperatorLocalePrompt(t *testing.T, kind, prompt string, err error, language string) {
	t.Helper()
	if err != nil {
		t.Fatalf("build %s prompt: %v", kind, err)
	}
	if !strings.Contains(prompt, "Preferred operator locale is "+language) {
		t.Fatalf("%s prompt missing locale %s:\n%s", kind, language, prompt)
	}
}
