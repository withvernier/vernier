package integration_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/merge"
)

func newIsolatedMergeFixture(t *testing.T) (*mergeFixture, string) {
	t.Helper()
	f := newMergeFixture(t)
	dir := isolateMergeHome(t)
	// Register cleanup after isolateMergeHome so LIFO t.Cleanup drains and stops
	// background merge_prewarm before t.TempDir removes the isolated HOME cache.
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = f.app.mergeService().WaitMergePrewarmIdle(ctx)
		f.app.Close()
	})
	return f, dir
}

func TestMergeVerifyOnly(t *testing.T) {
	for _, tc := range []struct{ name, command, path string }{
		{"matches", "cat src/app.txt main.txt >dist/old.txt", ""},
		{"changed", "cat src/app.txt >dist/old.txt", "dist/old.txt"},
		{"created", "cat main.txt >dist/new.txt", "dist/new.txt"},
		{"deleted", "rm dist/old.txt", "dist/old.txt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, dir, sha, target := setupDerivedMergeScenario(t, "src/app.txt", "stale-", "main.txt", "artifact\n")
			repo := f.app.repos[f.app.project]
			writeDerivedPolicy(t, dir, repo.Key, "true", []merge.DerivedArtifactRule{
				{Triggers: []string{"src/"}, Outputs: []string{"dist/"}, Command: tc.command + " # private_value", VerifyOnly: true},
			})
			rec := f.merge(t, f.confirmation(sha))
			assertVerifyOnlyMerge(t, f, rec, target, tc.path)
		})
	}
}

func TestMergeBatchVerifyOnly(t *testing.T) {
	for _, tc := range []struct{ name, command, path string }{
		{"matches", "cat src/a.txt >dist/b.txt", ""},
		{"changed", "cat src/a.txt src/a.txt >dist/b.txt", "dist/b.txt"},
		{"created", "cat src/a.txt dist/b.txt >dist/new.txt", "dist/new.txt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, dir := newIsolatedMergeFixture(t)
			target := f.git("rev-parse", "main")
			_, a, _ := f.acceptOnWorktree(t, "source", "feat/src", "src/a.txt", "same\n", target)
			_, b, _ := f.acceptOnWorktree(t, "output", "feat/out", "dist/b.txt", "same\n", target)
			writeDerivedPolicy(t, dir, f.app.repos[f.app.project].Key, "true", []merge.DerivedArtifactRule{
				{Triggers: []string{"src/"}, Outputs: []string{"dist/"}, Command: tc.command + " # private_value", VerifyOnly: true},
			})
			req := mergeBatchHTTPRequest(t, map[string]any{
				"rev": f.Rev, "repo": f.app.project, "target": "main", "targetHead": target, "confirm_l4": true,
				"items": []map[string]any{{"source": "feat/src", "sha": a}, {"source": "feat/out", "sha": b}},
			})
			attachOperatorSession(req, f.handler, testHost)
			rec := httptest.NewRecorder()
			f.handler.ServeHTTP(rec, req)
			assertVerifyOnlyMerge(t, f, rec, target, tc.path)
		})
	}
}

func TestMergeVerifyOnlyAfterMaterialization(t *testing.T) {
	f, dir, sha, target := setupDerivedMergeScenario(t, "src/app.txt", "new\n", "main.txt", "main\n")
	writeDerivedPolicy(t, dir, f.app.repos[f.app.project].Key, "true", []merge.DerivedArtifactRule{
		{Triggers: []string{"intermediate/"}, Outputs: []string{"dist/"}, Command: "cat intermediate/value >dist/old.txt", VerifyOnly: true},
		{Triggers: []string{"src/"}, Outputs: []string{"intermediate/"}, Command: "mkdir intermediate && cp src/app.txt intermediate/value"},
	})
	assertVerifyOnlyMerge(t, f, f.merge(t, f.confirmation(sha)), target, "dist/old.txt")
}

func assertVerifyOnlyMerge(t *testing.T, f *mergeFixture, rec *httptest.ResponseRecorder, target, path string) {
	t.Helper()
	head := f.git("rev-parse", "main")
	if path == "" {
		if rec.Code != http.StatusOK || head == target {
			t.Fatalf("expected merge, HTTP %d: %s", rec.Code, rec.Body)
		}
		return
	}
	body := rec.Body.String()
	if rec.Code < 400 || !strings.Contains(body, "verify_only") || !strings.Contains(body, path) || strings.Contains(body, "private_value") || head != target {
		t.Fatalf("expected drift at %s without moving %s, got %s, HTTP %d: %s", path, target, head, rec.Code, body)
	}
}
