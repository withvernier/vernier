package integration_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMergeOpenTargetAfterSync(t *testing.T) {
	f := newMergeFixture(t)
	accepted := f.accept(t, "accepted")
	f.git("switch", "main")
	f.git("commit", "--allow-empty", "-m", "rebuild")
	f.git("switch", "feat/one")
	f.git("merge", "--no-ff", "-m", "sync", "main")
	sync := f.git("rev-parse", "HEAD")
	f.git("switch", "main")
	f.read(t)
	input := f.confirmation(accepted)
	f.reject(t, input)
	input["syncHead"] = sync
	f.reject(t, input)
	input["updateCheckout"] = true
	input["syncHead"] = accepted
	f.reject(t, input)
	input["syncHead"] = sync
	rec := f.merge(t, input)
	if rec.Code != 200 || f.git("rev-parse", "main") != sync || f.Tasks[0].State != "evidence_complete" || f.Tasks[0].History[0].Proof != sync {
		t.Fatal(rec.Code, rec.Body.String(), f.Tasks)
	}
}

func TestCheckoutMergeRequiresCurrentModeAndCleanTarget(t *testing.T) {
	f := newMergeFixture(t)
	accepted := f.accept(t, "accepted")
	input := f.confirmation(accepted)
	input["updateCheckout"] = true
	f.reject(t, input)
	f.git("switch", "main")
	root := f.app.repos[f.app.project].Path
	file := filepath.Join(root, "local")
	if err := os.WriteFile(file, []byte("local"), 0600); err != nil {
		t.Fatal(err)
	}
	f.git("add", "local")
	f.reject(t, input)
	if f.git("show", ":local") != "local" {
		t.Fatal("staged file changed")
	}
	f.git("restore", "--staged", "local")
	f.applyMerge(t, input, true)
	if got, err := os.ReadFile(file); err != nil || string(got) != "local" {
		t.Fatal("local file changed")
	}
}

func TestOpenThreeWayMergeRejectsOldTab(t *testing.T) {
	f := newMergeFixture(t)
	accepted := f.accept(t, "accepted")
	f.git("switch", "main")
	f.git("commit", "--allow-empty", "-m", "other change")
	f.read(t)
	old := f.confirmation(accepted)
	before := f.git("rev-parse", "HEAD")
	rec := f.merge(t, old)
	if (rec.Code != 400 && rec.Code != 409) || !strings.Contains(rec.Body.String(), "Перезагрузите страницу") ||
		f.git("rev-parse", "HEAD") != before || f.Tasks[0].State != "merge_due" {
		t.Fatalf("old tab: %d %s", rec.Code, rec.Body)
	}
	old["updateCheckout"] = true
	rec = f.merge(t, old)
	if rec.Code != 200 || f.git("rev-parse", "HEAD^1") != before || f.git("rev-parse", "HEAD^2") != accepted ||
		f.Tasks[0].State != "evidence_complete" {
		t.Fatalf("new confirmation: %d %s", rec.Code, rec.Body)
	}
}
