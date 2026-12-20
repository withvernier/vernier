package delivery_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"vernier/internal/desk/desktest"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
	"vernier/internal/jira"
)

type questionView struct {
	ID         int64
	Options    []string
	Answer     string
	AnsweredAt string `json:"answered_at"`
	Obsolete   bool
}

type publicationView struct{ Issue, Body, Server, Status, Comment string }

type featureState struct {
	Rev     int64
	Letters []questionView
	Tasks   []struct {
		History []struct {
			ID          int64
			Decision    string
			Publication *publicationView
		}
	}
}

func operatorCookieForHandler(h http.Handler, host string) *http.Cookie {
	req := httptest.NewRequest(http.MethodGet, "http://"+host+"/", nil)
	req.Host = host
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == operatorSessionCookieName {
			return ck
		}
	}
	return nil
}

func attachOperatorSession(req *http.Request, h http.Handler, host string) {
	if ck := operatorCookieForHandler(h, host); ck != nil {
		req.AddCookie(ck)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
	}
}

func readFeatures(t *testing.T, h http.Handler) featureState {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, origin+"/api/state", nil)
	req.Header.Set("X-VRN-Desk", "1")
	attachOperatorSession(req, h, testHost)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var view struct{ Data featureState }
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil || rec.Code != 200 || view.Data.Rev < 1 {
		t.Fatalf("state failed: HTTP %d: %v", rec.Code, err)
	}
	return view.Data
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

func featureProject(t *testing.T, server string) *App {
	t.Helper()
	if stateQuery == "" {
		stateQuery = desktest.ReadDeskSQL(t, "state.sql")
	}
	_, pool := pgSuite.Database(t, desktest.Project)
	root, err := os.MkdirTemp("/tmp", "ctx-features-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	t.Setenv("HOME", root)
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_JIRA_URL", server)
	t.Setenv("VRN_JIRA_TOKEN", "")
	if server != "" {
		t.Setenv("VRN_JIRA_TOKEN", "test-only")
	}
	var jiraClient *jira.Client
	if server != "" {
		jiraClient, err = jira.FromEnv()
		if err != nil {
			t.Fatal(err)
		}
	}
	repoDir := filepath.Join(root, "empty")
	initRepo := exec.Command("git", "init", "-b", "main", "--template=", repoDir)
	initRepo.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + root, "GIT_CONFIG_NOSYSTEM=1"}
	if err := initRepo.Run(); err != nil {
		t.Fatal(err)
	}
	repo, err := gitcheck.Open(t.Context(), repoDir, "main")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO ctx_next.desk_project(id, repo, branch) VALUES (1, $1, 'main') ON CONFLICT (id) DO UPDATE SET repo=$1, branch='main'`, repo.Key); err != nil {
		if !strings.Contains(err.Error(), "desk_project") {
			t.Fatal(err)
		}
	}
	return &App{
		db:       pool,
		authRoot: filepath.Join(root, "desk"),
		project:  repo.Key,
		repos:    map[string]gitcheck.Repository{repo.Key: repo},
		jira:     jiraClient,
	}
}

func TestQuestionRevision(t *testing.T) {
	app := featureProject(t, "")
	c := client{handler: app.Handler(testHost)}
	c.read(t)
	id := c.post(t, Command{Action: "create", Title: "Test question"}, 200)
	ask := Command{Action: "ask", Task: id, Title: "Format", Body: "Choose one"}
	for _, bad := range [][]string{{"one"}, {"one", " ONE "}, {"valid", " "}, {"line\nbreak", "ok"}} {
		ask.Options = bad
		c.post(t, ask, 400)
	}
	issue := func() int64 {
		t.Helper()
		ask.Options = []string{" CSV ", "Excel"}
		ask.Rev = c.Rev
		result := acceptedAction(t, postFeature(c.handler, ask))
		c.read(t)
		v := readFeatures(t, c.handler)
		if result.Task != id || result.Letter <= 0 || len(v.Letters) == 0 || v.Letters[0].ID != result.Letter || v.Letters[0].Obsolete || !slices.Equal(v.Letters[0].Options, []string{"CSV", "Excel"}) {
			t.Fatalf("wrong question %v, letters %+v", result, v.Letters)
		}
		return result.Letter
	}
	first := issue()
	answer := Command{Action: "answer", ID: first, Answer: "unsupported"}
	c.post(t, answer, 409)
	answer.Answer = "Excel"
	c.post(t, answer, 200)
	answer.Answer = "CSV"
	c.post(t, answer, 409)
	if c.Tasks[0].State != "needs_plan" {
		t.Fatal("answer changed plan approval")
	}
	c.post(t, Command{Action: "plan", Task: id, Rows: []Criteria{{Text: "Preserve rows"}}}, 200)
	c.post(t, Command{Action: "approve", ID: c.Tasks[0].Request}, 200)
	second := issue()
	staleRev := c.Rev
	c.post(t, Command{Action: "plan", Task: id, Rows: []Criteria{{Text: "Preserve rows and columns"}}}, 200)
	answer.ID, answer.Rev = second, staleRev
	c.post(t, answer, 409)
	answer.Rev = 0
	c.post(t, answer, 409)
	v := readFeatures(t, c.handler)
	if len(v.Letters) != 2 || c.Tasks[0].Plan != 2 {
		t.Fatal("unexpected question or plan count")
	}
	latest, completed := v.Letters[0], v.Letters[1]
	if latest.ID != second || !latest.Obsolete || latest.Answer != "" || latest.AnsweredAt != "" {
		t.Fatalf("unanswered question was not retired: %+v", latest)
	}
	if completed.ID != first || completed.Answer != "Excel" || completed.AnsweredAt == "" || completed.Obsolete {
		t.Fatalf("missing earlier decision: %+v", completed)
	}
	c.post(t, Command{Action: "approve", ID: c.Tasks[0].Request}, 200)
	c.post(t, answer, 409)
	c.post(t, Command{Action: "submit", Task: id, Part: "R1", Body: "Check", Issue: "TEST-1", JiraBody: "Not connected"}, 400)

}

func TestJiraPublication(t *testing.T) {
	const draft = "  Отчет проверен.\nТолько этот текст.  "
	var calls atomic.Int32
	var test4Calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var payload map[string]string
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer test-only" || json.NewDecoder(r.Body).Decode(&payload) != nil || len(payload) != 1 || payload["body"] != draft {
			t.Error("unexpected Jira request")
		}
		switch r.URL.Path {
		case "/rest/api/2/issue/TEST-2/comment":
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"id":"456"}`)
		case "/rest/api/2/issue/TEST-3/comment":
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"id":`)
		case "/rest/api/2/issue/TEST-4/comment":
			if test4Calls.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"id":"789"}`)
		case "/rest/api/2/issue/TEST-5/comment":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			t.Errorf("unexpected publication path %q", r.URL.Path)
		}
	}))
	t.Cleanup(server.Close)
	app := featureProject(t, server.URL)
	c := client{handler: app.Handler(testHost)}
	c.read(t)
	id := c.post(t, Command{Action: "create", Title: "Test publication", Repo: "none"}, 200)
	c.post(t, Command{Action: "plan", Task: id, Rows: []Criteria{{Text: "Check totals"}}}, 200)
	plan := c.Tasks[0].Request
	c.post(t, Command{Action: "approve", ID: plan, Publish: true}, 409)
	c.post(t, Command{Action: "approve", ID: plan}, 200)
	for _, tc := range []struct {
		name, issue, status, comment string
		publish                      bool
		wantCalls                    int32
	}{
		{"draft", "TEST-1", "draft", "", false, 0},
		{"sent", "TEST-2", "sent", "456", true, 1},
		{"unknown_malformed_201", "TEST-3", "unknown", "", true, 1},
		{"sent_after_503_retry", "TEST-4", "sent", "789", true, 2},
		{"unknown_no_retry_500", "TEST-5", "unknown", "", true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := calls.Load()
			submit := Command{Action: "submit", Task: id, Part: "R1", Body: "Local details", Issue: tc.issue, JiraBody: draft, Rev: c.Rev}
			res := acceptedAction(t, postFeature(c.handler, submit))
			c.read(t)
			if res.Request == 0 || res.Request != c.Tasks[0].Parts[0].Request || calls.Load() != before {
				t.Fatal("submit must only create a draft")
			}
			check := func(decision, status, comment string) {
				t.Helper()
				v := readFeatures(t, c.handler)
				current := v.Tasks[0].History[0]
				want := publicationView{Issue: tc.issue, Body: draft, Server: server.URL, Status: status, Comment: comment}
				if current.ID != res.Request || current.Decision != decision || current.Publication == nil || *current.Publication != want {
					t.Fatalf("publication %+v for request %+v, want %+v", current.Publication, current, want)
				}
			}
			check("", "draft", "")
			c.post(t, Command{Action: "return", ID: res.Request, Body: "Fix", Publish: true}, 400)
			check("", "draft", "")
			approval := Command{Action: "approve", ID: res.Request, Publish: tc.publish, Rev: c.Rev}
			results := make(chan *httptest.ResponseRecorder, 2)
			for range 2 {
				go func() { results <- postFeature(c.handler, approval) }()
			}
			ok, conflict := <-results, <-results
			if ok.Code == 409 {
				ok, conflict = conflict, ok
			}
			got := acceptedAction(t, ok)
			if conflict.Code != 409 {
				t.Fatalf("concurrent second approval: HTTP %d", conflict.Code)
			}
			if tc.publish && (got.Delivery != tc.status || got.Request != res.Request) || !tc.publish && got.Delivery != "" {
				t.Fatalf("unexpected receipt: %+v", got)
			}
			c.read(t)
			c.post(t, Command{Action: "approve", ID: res.Request, Publish: true}, 409)
			check("approve", tc.status, tc.comment)
			if n := calls.Load() - before; n != tc.wantCalls {
				t.Fatalf("got %d calls, want %d", n, tc.wantCalls)
			}
		})
	}
}
