package transaction_test

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/gitcheck"
)

func TestResultRiskLimits(t *testing.T) {
	for lines, tier := range map[int]reviewpolicy.RiskTier{200: reviewpolicy.RiskLow, 201: reviewpolicy.RiskMedium, 500: reviewpolicy.RiskMedium, 501: reviewpolicy.RiskHigh, 600: reviewpolicy.RiskHigh} {
		got := reviewpolicy.ResultRisk(gitcheck.DiffStats{Paths: []string{"docs/example.md"}, Lines: lines})
		if got.Tier != tier || got.Source != "measured" || got.ChangedLines != lines {
			t.Fatal(got)
		}
	}
	for path, tier := range map[string]reviewpolicy.RiskTier{"docs/example.md": reviewpolicy.RiskMedium, "internal/hook/x.go": reviewpolicy.RiskHigh} {
		p := reviewpolicy.ResultRisk(gitcheck.DiffStats{Paths: []string{path}, Unknown: true})
		if p.Tier != tier || p.LightweightEligible || p.Source != "unknown" {
			t.Fatal(p)
		}
	}
	historical := reviewpolicy.ComputeRisks(json.RawMessage(`{"tasks":[{"history":[{"id":1,"key":"R1","commits":{"repo":"sha"},"paths":["a.md"]}]}]}`))
	if historical["review:1"].Route != reviewpolicy.RouteStandard {
		t.Fatal(historical)
	}
}

func TestStateMeasuredResultRisk(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	id := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Объём"}, 200)
	f.post(t, Command{Action: "plan", Task: id, Rows: []Criteria{{Text: "Документация", Paths: []string{"example.md"}}}}, 200)
	plan := f.Tasks[0].Request
	f.post(t, Command{Action: "approve", ID: plan}, 200)
	start := Command{Rev: f.Rev, Action: "start", Task: id, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: f.git("rev-parse", "HEAD")}
	run := acceptedAction(t, postFeature(f.handler, start)).Run
	f.read(t)
	if err := os.WriteFile(filepath.Join(repo.Path, "example.md"), []byte(strings.Repeat("x\n", 600)), 0600); err != nil {
		t.Fatal(err)
	}
	f.git("add", "example.md")
	f.git("commit", "-m", "docs: example")
	f.post(t, Command{Action: "submit", Task: id, Part: start.Part, Root: start.Root, Branch: start.Branch, Run: run, SHA: f.git("rev-parse", "HEAD"), Body: "Проверено"}, 200)
	result := f.Tasks[0].Parts[0].Request
	req := httptest.NewRequest("GET", origin+"/api/state", nil)
	req.Header.Set("X-VRN-Desk", "1")
	attachOperatorSession(req, f.handler, testHost)
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	var snap StateSnapshot
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &snap) != nil {
		t.Fatal(rec.Code)
	}
	p := snap.Risks["review:"+strconv.FormatInt(result, 10)]
	if p.Route != reviewpolicy.RouteStrict || p.ChangedLines != 600 || p.Source != "measured" || p.FileCount != 1 {
		t.Fatal(p)
	}
	if snap.Risks["task:"+id].Route != reviewpolicy.RouteStrict {
		t.Fatal("task risk stayed low")
	}
	if snap.Risks["review:"+strconv.FormatInt(plan, 10)].Source != "plan" {
		t.Fatal("plan overwritten")
	}
}

func TestResultRiskMixedBuild(t *testing.T) {
	const built = "internal/desk/ui/style.css"
	for path, tier := range map[string]reviewpolicy.RiskTier{"docs/example.md": reviewpolicy.RiskMedium, "internal/security/x.go": reviewpolicy.RiskHigh} {
		p := reviewpolicy.ResultRisk(gitcheck.DiffStats{Paths: []string{path, built, "blob"}, Lines: 3, MeasuredFiles: 1, Added: 2, Removed: 1, BuiltPaths: []string{built}, UnmeasuredPaths: []string{"blob"}, Unknown: true})
		raw, err := json.Marshal(p)
		var saved reviewpolicy.RiskProfile
		if err != nil || json.Unmarshal(raw, &saved) != nil || saved.Source != "unknown" || saved.Tier != tier || saved.LightweightEligible ||
			saved.FileCount != 3 || saved.MeasuredFiles != 1 || saved.Added != 2 || saved.Removed != 1 || saved.ChangedLines != 3 ||
			len(saved.BuiltPaths) != 1 || saved.BuiltPaths[0] != built || len(saved.UnmeasuredPaths) != 1 || saved.UnmeasuredPaths[0] != "blob" {
			t.Fatal(saved, err)
		}
	}
}

func TestNumericBundleKeepsStrictRoute(t *testing.T) {
	paths := []string{"internal/desk/ui/app.js"}
	p := reviewpolicy.ResultRisk(gitcheck.DiffStats{Paths: paths, BuiltPaths: paths, BuiltLines: 501})
	if p.Route != reviewpolicy.RouteStrict || p.ChangedLines != 0 || p.Source != "unknown" {
		t.Fatal(p)
	}
}
