package integration_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vernier/internal/desk/merge"
)

func TestMergeMigrationGuard(t *testing.T) {
	const dir = "internal/desk/sql/migrations/extra/"
	const targetFile = dir + "042_target.sql"
	const sourceFile = dir + "42_source.sql"
	const sql = "SELECT 1;\n"

	t.Run("fast-forward", func(t *testing.T) {
		f, policyDir := newIsolatedMergeFixture(t)
		writeDerivedPolicy(t, policyDir, f.app.project, "true", nil)
		f.git("switch", "main")
		target := writeWorktreeCommit(t, f.app.repos[f.app.project].Path, targetFile, sql, "add target migration")
		f.git("switch", "feat/one")
		_, sha, _ := f.acceptOnWorktree(t, "add source migration", "feat/migration", sourceFile, sql, target)
		input := f.confirmation(sha)
		input["source"] = "feat/migration"

		rec := f.merge(t, input)
		assertMergeMigrationBlocked(t, f, rec, target, targetFile, sourceFile)
	})

	t.Run("three-way", func(t *testing.T) {
		f, policyDir, sha, target := setupDerivedMergeScenario(t, sourceFile, sql, targetFile, sql)
		writeDerivedPolicy(t, policyDir, f.app.project, "true", nil)
		rec := f.merge(t, f.confirmation(sha))
		assertMergeMigrationBlocked(t, f, rec, target, targetFile, sourceFile)
	})

	t.Run("materialized tree", func(t *testing.T) {
		f, policyDir, sha, target := setupDerivedMergeScenario(t, "src/app.txt", "new\n", targetFile, sql)
		writeDerivedPolicy(t, policyDir, f.app.project, "true", []merge.DerivedArtifactRule{{
			Triggers: []string{"src/"},
			Outputs:  []string{sourceFile},
			Command:  "cp " + targetFile + " " + sourceFile,
		}})

		rec := f.merge(t, f.confirmation(sha))
		assertMergeMigrationBlocked(t, f, rec, target, targetFile, sourceFile)
	})

	t.Run("batch", func(t *testing.T) {
		f, policyDir := newIsolatedMergeFixture(t)
		writeDerivedPolicy(t, policyDir, f.app.project, "true", nil)
		target := f.git("rev-parse", "main")
		_, first, _ := f.acceptOnWorktree(t, "first migration", "feat/first", targetFile, sql, target)
		_, second, _ := f.acceptOnWorktree(t, "second migration", "feat/second", sourceFile, sql, target)
		rec := postMergeBatch(t, f, batchPayload(f.Rev, f.app.project, target, []map[string]any{
			{"source": "feat/first", "sha": first},
			{"source": "feat/second", "sha": second},
		}))
		assertMergeMigrationBlocked(t, f, rec, target, targetFile, sourceFile)
	})

	t.Run("distinct versions", func(t *testing.T) {
		f, policyDir, sha, target := setupDerivedMergeScenario(t, dir+"043_source.sql", sql, targetFile, sql)
		writeDerivedPolicy(t, policyDir, f.app.project, "true", nil)
		rec := f.merge(t, f.confirmation(sha))
		if rec.Code != http.StatusOK || f.git("rev-parse", "main") == target {
			t.Fatalf("expected merge with distinct versions, HTTP %d: %s", rec.Code, rec.Body)
		}
	})
}

func assertMergeMigrationBlocked(t *testing.T, f *mergeFixture, rec *httptest.ResponseRecorder, target, first, second string) {
	t.Helper()
	body := rec.Body.String()
	if rec.Code < 400 || rec.Code >= 500 || !strings.Contains(body, "version 42:") ||
		!strings.Contains(body, first) || !strings.Contains(body, second) {
		t.Fatalf("expected duplicate version with both paths, HTTP %d: %s", rec.Code, body)
	}
	if head := f.git("rev-parse", "main"); head != target {
		t.Fatalf("rejected merge moved main from %s to %s", target, head)
	}
}
