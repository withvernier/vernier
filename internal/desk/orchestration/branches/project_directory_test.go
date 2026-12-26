package branches_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/desk/orchestration/branches"
	"vernier/internal/desk/project"
)

const directoryNorth = "f4bf4b98-8029-46b2-a0b8-8ee8eaeb2169"
const directorySouth = "3ab7ed39-45b1-4aeb-8440-f6f1307a1874"

func TestLocalProjectDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	a := App{identity: branches.ProjectIdentity{ProjectID: directoryNorth}}
	if branchesFor(&a).ProjectDirectory(testHost) != nil {
		t.Fatal("missing registry")
	}
	dir := filepath.Join(home, ".vernier")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "projects.json")
	entries := []branches.ProjectEntry{{ID: directoryNorth, Name: "Север", Port: 19876}, {ID: directorySouth, Name: "Юг", Port: 19877}}
	data, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if got := branchesFor(&a).ProjectDirectory(testHost); len(got) != 2 || got[0] != entries[0] || got[1] != entries[1] {
		t.Fatal("wrong registry")
	}
	if branchesFor(&a).ProjectDirectory("127.0.0.1:19877") != nil || branchesFor(&a).ProjectDirectory("localhost:19876") != nil {
		t.Fatal("unexpected listener")
	}
	if err = os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if branchesFor(&a).ProjectDirectory(testHost) != nil {
		t.Fatal("public file accepted")
	}
	if err = os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(path+".old", path); err != nil {
		t.Fatal(err)
	}
	if branchesFor(&a).ProjectDirectory(testHost) != nil {
		t.Fatal("symlink accepted")
	}
	for _, bad := range []string{
		"[]", string(data) + " []", strings.ReplaceAll(string(data), directoryNorth, directorySouth),
		strings.ReplaceAll(string(data), "19877", "19876"), strings.ReplaceAll(string(data), "19877", "65536"),
		strings.ReplaceAll(string(data), "Юг", "север"), strings.ReplaceAll(string(data), directorySouth, "bad"),
		strings.ReplaceAll(string(data), directoryNorth, "13010b0f-36a8-4597-ab94-57bb07faf555"),
		strings.ReplaceAll(string(data), "Юг", "Юг\u202e"), strings.ReplaceAll(string(data), `"port":`, `"url":"invalid","port":`),
	} {
		if project.ParseDirectory([]byte(bad), directoryNorth, testHost) != nil {
			t.Fatal("malformed or foreign registry accepted")
		}
	}
}

func preserveGoCacheBeforeHomeOverride(t *testing.T) {
	t.Helper()
	var missing []string
	for _, key := range []string{"GOMODCACHE", "GOCACHE", "GOPATH"} {
		if strings.TrimSpace(os.Getenv(key)) == "" {
			missing = append(missing, key)
		}
	}
	if len(missing) == 0 {
		return
	}
	args := append([]string{"env", "-json"}, missing...)
	raw, err := exec.CommandContext(t.Context(), "go", args...).Output()
	if err != nil {
		t.Fatalf("resolve go env %v: %v", missing, err)
	}
	var resolved map[string]string
	if err := json.Unmarshal(raw, &resolved); err != nil {
		t.Fatalf("decode go env %v: %v", missing, err)
	}
	for _, key := range missing {
		if val := strings.TrimSpace(resolved[key]); val != "" {
			t.Setenv(key, val)
		}
	}
}

func TestProjectDestination(t *testing.T) {
	preserveGoCacheBeforeHomeOverride(t)
	t.Setenv("HOME", t.TempDir())
	repo := initTestGitRepo(t)
	a := identityProject(t, newTempDeskDir(t, "ctx-north-"), repo)
	defer a.Close()
	b := identityProject(t, newTempDeskDir(t, "ctx-south-"), repo)
	defer b.Close()
	prefix := "/p/" + a.identity.ProjectID
	call := func(h http.Handler, method, path string, allowed bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, origin+path, strings.NewReader("{}"))
		if allowed {
			req.Header.Set("X-VRN-Desk", "1")
			attachOperatorSession(req, h, testHost)
		}
		req.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	north, south := a.Handler(testHost), b.Handler(testHost)
	for _, path := range []string{"/", "/api/state", "/api/revision"} {
		for _, base := range []string{"", prefix} {
			rec := call(north, "GET", base+path, true)
			if rec.Code != 200 {
				t.Fatalf("%s HTTP %d: %s", path, rec.Code, rec.Body)
			}
			if path == "/api/state" && !strings.Contains(rec.Body.String(), a.identity.ProjectID) {
				t.Fatal("project missing")
			}
		}
	}
	if rec := call(north, "GET", prefix+"/api/state", false); rec.Code != 403 {
		t.Fatalf("missing header accepted: %d", rec.Code)
	}
	for _, tc := range [][2]string{{"GET", "/"}, {"GET", "/api/state"}, {"GET", "/api/events"}, {"GET", "/files/1/doc.pdf"}, {"POST", "/api/action"}, {"POST", "/api/git/merge"}} {
		rec := call(south, tc[0], prefix+tc[1], true)
		if rec.Code != 404 || !strings.Contains(rec.Body.String(), "Проект недоступен") || strings.Contains(rec.Body.String(), b.identity.ProjectID) {
			t.Fatalf("wrong destination %s: %d", tc[1], rec.Code)
		}
	}
}
