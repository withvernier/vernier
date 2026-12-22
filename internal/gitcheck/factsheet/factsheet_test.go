package factsheet

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type testRepo struct {
	t   *testing.T
	dir string
}

func newTestRepo(t *testing.T) *testRepo {
	t.Helper()
	r := &testRepo{t: t, dir: t.TempDir()}
	r.git("init", "-b", "main", "--template=")
	return r
}

func (r *testRepo) git(args ...string) string {
	r.t.Helper()
	cmd := exec.CommandContext(r.t.Context(), "git", append([]string{
		"-C", r.dir,
		"-c", "user.name=test",
		"-c", "user.email=test@example.invalid",
		"-c", "core.hooksPath=/dev/null",
		"-c", "commit.gpgSign=false",
	}, args...)...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r *testRepo) write(rel, body string) {
	r.t.Helper()
	full := filepath.Join(r.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

func (r *testRepo) commit(msg string) string {
	r.t.Helper()
	r.git("add", "-A")
	r.git("commit", "-m", msg)
	return r.git("rev-parse", "HEAD")
}

func seedUnwiredFixture(r *testRepo) (base, head string) {
	r.t.Helper()
	r.write("go.mod", "module example.com/app\n\ngo 1.24\n")
	r.write("pkg/core/core.go", "package core\n\nfunc Existing() int { return 1 }\n")
	r.write("pkg/app/main.go", "package app\n\nimport \"example.com/app/pkg/core\"\n\nfunc Use() int { return core.Existing() }\n")
	r.write("web/src/client.ts", "export function loadHome() { return fetch('/api/home') }\n")
	base = r.commit("base")

	r.write("pkg/core/core.go", `package core

// WiredHelper is called from pkg/app.
func WiredHelper() int { return 1 }

// TestOnlyHelper is only called from core_test.go.
func TestOnlyHelper() int { return 2 }

// DeadExport has zero references anywhere.
func DeadExport() int { return 3 }

type Widget struct{}

func (Widget) String() string { return "widget" }
func (Widget) Close() error   { return nil }
`)
	r.write("pkg/core/core_test.go", "package core\nimport \"testing\"\nfunc TestOnly(t *testing.T) { if TestOnlyHelper() != 2 { t.Fatal(\"bad\") } }\n")
	r.write("pkg/app/main.go", "package app\n\nimport \"example.com/app/pkg/core\"\n\nfunc Use() int { return core.WiredHelper() }\n")
	r.write("pkg/core/models.gen.go", "package core\nfunc GeneratedSymbol() {}\n")
	r.write("web/src/index.ts", "export const BarrelConst = 1\n")
	r.write("web/src/util.ts", "export function deadTsUtil() { return 1 }\nexport function usedTsUtil() { return 2 }\n")
	r.write("web/src/client.ts", "import { usedTsUtil } from './util'\nexport function loadHome() { usedTsUtil(); return fetch('/api/wired') }\n")
	r.write("pkg/api/routes.go", `package api

import "net/http"

func Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/wired", func(w http.ResponseWriter, r *http.Request) {})
	mux.HandleFunc("POST /api/orphan", func(w http.ResponseWriter, r *http.Request) {})
}
`)
	r.write("sql/migrations/001_init.sql", `
CREATE TABLE IF NOT EXISTS wired_items (id INT PRIMARY KEY);
CREATE TABLE orphan_events (id INT PRIMARY KEY);
`)
	r.write("sql/queries/items.sql", `
-- name: GetWiredItem :one
SELECT id FROM wired_items WHERE id = $1;

-- name: DeleteOrphanEvent :exec
DELETE FROM wired_items WHERE id = $1;
`)
	r.write("internal/desk/dbgen/items.sql.go", "package dbgen\nfunc DeleteOrphanEvent() {}\n")
	r.write("pkg/store/store.go", "package store\nfunc Load() string { return \"GetWiredItem\" }\n")
	head = r.commit("add exports routes and sql")
	return base, head
}

func TestBuild_UnwiredExportsRoutesAndSQL(t *testing.T) {
	t.Parallel()
	r := newTestRepo(t)
	base, head := seedUnwiredFixture(r)

	sheet, err := Build(t.Context(), Input{RepoDir: r.dir, BaseSHA: base, HeadSHA: head})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if sheet.Incomplete {
		t.Fatalf("expected complete factsheet, got incomplete: %s", sheet.IncompleteReason)
	}

	unwiredMap := map[string]UnwiredExport{}
	for _, u := range sheet.UnwiredExports {
		unwiredMap[u.File+":"+u.Symbol] = u
	}
	if got, ok := unwiredMap["pkg/core/core.go:TestOnlyHelper"]; !ok || got.Status != "test_only" || got.ProdRefs != 0 || got.TestRefs != 1 {
		t.Errorf("expected TestOnlyHelper test_only, got %+v (all=%+v)", got, sheet.UnwiredExports)
	}
	if got, ok := unwiredMap["pkg/core/core.go:DeadExport"]; !ok || got.Status != "unwired" || got.ProdRefs != 0 || got.TestRefs != 0 {
		t.Errorf("expected DeadExport unwired, got %+v", got)
	}
	if got, ok := unwiredMap["web/src/util.ts:deadTsUtil"]; !ok || got.Status != "unwired" {
		t.Errorf("expected deadTsUtil unwired, got %+v", got)
	}
	for _, unexpected := range []string{
		"pkg/core/core.go:WiredHelper",
		"pkg/core/core.go:Widget.String",
		"pkg/core/core.go:Widget.Close",
		"pkg/core/models.gen.go:GeneratedSymbol",
		"web/src/index.ts:BarrelConst",
		"web/src/util.ts:usedTsUtil",
	} {
		if _, found := unwiredMap[unexpected]; found {
			t.Errorf("unexpected unwired export %q in %+v", unexpected, sheet.UnwiredExports)
		}
	}
	if len(sheet.UnwiredRoutes) != 1 || sheet.UnwiredRoutes[0].Path != "/api/orphan" || sheet.UnwiredRoutes[0].Method != "POST" {
		t.Errorf("expected only POST /api/orphan unwired route, got %+v", sheet.UnwiredRoutes)
	}

	sqlMap := map[string]string{}
	for _, s := range sheet.UnwiredSQL {
		sqlMap[s.Kind+":"+s.Name] = s.File
	}
	if _, ok := sqlMap["sql_table:orphan_events"]; !ok {
		t.Errorf("expected orphan_events unwired table, got %+v", sheet.UnwiredSQL)
	}
	if _, ok := sqlMap["sqlc_query:DeleteOrphanEvent"]; !ok {
		t.Errorf("expected DeleteOrphanEvent unwired sqlc query (dbgen excluded), got %+v", sheet.UnwiredSQL)
	}
	if _, ok := sqlMap["sql_table:wired_items"]; ok {
		t.Errorf("wired_items should not be unwired: %+v", sheet.UnwiredSQL)
	}
	if _, ok := sqlMap["sqlc_query:GetWiredItem"]; ok {
		t.Errorf("GetWiredItem should not be unwired: %+v", sheet.UnwiredSQL)
	}
}

func TestBuild_UnwiredSQLTableZeroRefs(t *testing.T) {
	t.Parallel()
	r := newTestRepo(t)
	r.write("go.mod", "module example.com/sqlapp\n\ngo 1.24\n")
	base := r.commit("base")

	r.write("sql/migrations/002_audit.sql", "CREATE TABLE unused_audit_log (id INT PRIMARY KEY);\n")
	head := r.commit("add unused table")

	sheet, err := Build(t.Context(), Input{RepoDir: r.dir, BaseSHA: base, HeadSHA: head})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(sheet.UnwiredSQL) != 1 || sheet.UnwiredSQL[0].Kind != "sql_table" || sheet.UnwiredSQL[0].Name != "unused_audit_log" {
		t.Fatalf("expected unused_audit_log unwired sql_table, got %+v", sheet.UnwiredSQL)
	}
}

func TestBuild_ImpactEvalAndManifests(t *testing.T) {
	t.Parallel()
	r := newTestRepo(t)
	r.write("go.mod", "module example.com/imp\n\ngo 1.24\n\nrequire github.com/acme/lib v1.0.0\n")
	r.write("pkg/lib/lib.go", "package lib\nfunc Value() int { return 1 }\n")
	r.write("pkg/consumer/consumer.go", "package consumer\nimport (\n\t\"example.com/imp/pkg/lib\"\n\t\"github.com/acme/lib\"\n)\nfunc Run() int { _ = lib.Value(); return 0 }\n")
	r.write("pkg/other/other.go", "package other\nfunc Keep() int { return 1 }\n")
	r.write("web/package.json", `{"name":"web","dependencies":{"zod":"^3.20.0"}}`)
	r.write("web/src/schema/user.ts", "import { z } from 'zod'\nexport const UserSchema = z.string()\n")
	r.write("web/src/pages/home.ts", "import { UserSchema } from '../schema/user'\nexport const ok = UserSchema\n")
	base := r.commit("base")

	// Modify pkg/lib, go.mod (Go version + lib bump), web/package.json (zod bump), web/src/schema/user.ts.
	r.write("go.mod", "module example.com/imp\n\ngo 1.25\n\nrequire github.com/acme/lib v1.1.0\n")
	r.write("pkg/lib/lib.go", "package lib\nfunc Value() int { return 2 }\n")
	r.write("web/package.json", `{"name":"web","dependencies":{"zod":"^3.24.0"}}`)
	r.write("web/src/schema/user.ts", "import { z } from 'zod'\nexport const UserSchema = z.string().min(1)\n")
	head := r.commit("bump deps and update lib")

	sheet, err := Build(t.Context(), Input{
		RepoDir: r.dir,
		BaseSHA: base,
		HeadSHA: head,
		EvalOutcomes: []EvalOutcomeInput{
			{Command: "go test -short -race ./pkg/lib", Passed: true, TestsRun: 2, TestsPassed: 2},
		},
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	ie := sheet.ImpactEval
	if !slices.Contains(ie.ChangedPackages, "pkg/lib") || !slices.Contains(ie.ChangedPackages, "web/src/schema") {
		t.Errorf("unexpected ChangedPackages: %+v", ie.ChangedPackages)
	}
	if !slices.Contains(ie.DownstreamPackages, "pkg/consumer") || !slices.Contains(ie.DownstreamPackages, "web/src/pages") {
		t.Errorf("expected pkg/consumer and web/src/pages downstream, got %+v", ie.DownstreamPackages)
	}
	if !slices.Contains(ie.EvaluatedPackages, "pkg/lib") {
		t.Errorf("expected pkg/lib evaluated, got %+v", ie.EvaluatedPackages)
	}
	if slices.Contains(ie.UnevaluatedChangedPackages, "pkg/lib") {
		t.Errorf("pkg/lib should be evaluated: %+v", ie.UnevaluatedChangedPackages)
	}
	if !slices.Contains(ie.UnevaluatedChangedPackages, "web/src/schema") {
		t.Errorf("expected web/src/schema unevaluated, got %+v", ie.UnevaluatedChangedPackages)
	}
	if !slices.Contains(ie.UnevaluatedDownstreamPackages, "pkg/consumer") {
		t.Errorf("expected pkg/consumer unevaluated downstream, got %+v", ie.UnevaluatedDownstreamPackages)
	}
	if !slices.Contains(ie.ManifestChangesUnevaluated, "go.mod") || !slices.Contains(ie.ManifestChangesUnevaluated, "web/package.json") {
		t.Errorf("expected both go.mod and web/package.json unevaluated, got %+v", ie.ManifestChangesUnevaluated)
	}
	var sawGoModWide bool
	for _, md := range ie.ManifestDeltas {
		if md.File == "go.mod" && md.ModuleWide && slices.Contains(md.ChangedDeps, "github.com/acme/lib") && slices.Contains(md.AffectedPkgs, "pkg/consumer") {
			sawGoModWide = true
		}
	}
	if !sawGoModWide {
		t.Errorf("expected module_wide go.mod delta affecting pkg/consumer, got %+v", ie.ManifestDeltas)
	}
}

func TestBuild_SurfaceSideEffectsTruncationAndClaims(t *testing.T) {
	t.Parallel()
	r := newTestRepo(t)
	r.write("go.mod", "module example.com/surf\n\ngo 1.24\n")
	r.write("pkg/api/api.go", `package api

func Keep() int { return 1 }
func RemoveMe() {}
func ChangeSig(a int) int { return a }
`)
	r.write("pkg/other/other.go", "package other\nfunc Untouched() int { return 1 }\n")
	base := r.commit("base")

	// Generate > 30 surface changes to verify truncation, plus external import & all 4 side-effect categories.
	var sb strings.Builder
	sb.WriteString(`package api

import (
	"net"
	"net/http"
	"os"
	"os/exec"

	"github.com/example/extpkg"
)

func Keep() int { return 1 }
func ChangeSig(a int, b string) (int, error) {
	_ = extpkg.Version
	_ = os.Getenv("API_SECRET")
	_ = exec.Command("ls")
	_ = os.WriteFile("/tmp/x", nil, 0o600)
	_, _ = http.Get("https://example.invalid")
	_, _ = net.Dial("tcp", "127.0.0.1:80")
	return a, nil
}
`)
	for i := range 35 {
		fmt.Fprintf(&sb, "func ExtraExport%02d() int { return %d }\n", i, i)
	}
	r.write("pkg/api/api.go", sb.String())
	r.write("web/src/io.ts", `import { spawn } from "node:child_process"
import fs from "node:fs"
export function runEffects() {
	const v = process.env.TOKEN || Bun.env.TOKEN
	const p = Bun.spawn(["echo", v || ""])
	fs.writeFileSync("/tmp/a", "x")
	void spawn
	void p
	return fetch("/api/ping")
}
`)
	head := r.commit("surface and side effects")

	body := strings.Join([]string{
		"Обновил `pkg/api/api.go` и `pkg/missing/ghost.go`.",
		"Поправил `ChangeSig` и несуществующий `TotallyFakeSymbol`.",
		"Все тесты прошли: 25 tests passed.",
		"API не менялся, non-breaking release.",
	}, "\n")

	started := time.Now()
	sheet, err := Build(t.Context(), Input{
		RepoDir: r.dir,
		BaseSHA: base,
		HeadSHA: head,
		Body:    body,
		EvalOutcomes: []EvalOutcomeInput{
			{Packages: []string{"pkg/api"}, Passed: true, TestsRun: 4, TestsPassed: 4},
		},
	})
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if elapsed >= 5*time.Second {
		t.Errorf("Build took %v, want < 5s", elapsed)
	}
	t.Logf("factsheet.Build duration=%dms (wall=%v)", sheet.DurationMs, elapsed)

	// Surface delta assertions.
	if !sheet.Surface.Truncated || len(sheet.Surface.Changes) != MaxSurfaceDelta || sheet.Surface.TotalChanges < 37 || !sheet.Surface.HasBreaking {
		t.Errorf("unexpected Surface delta: total=%d len=%d truncated=%v breaking=%v",
			sheet.Surface.TotalChanges, len(sheet.Surface.Changes), sheet.Surface.Truncated, sheet.Surface.HasBreaking)
	}
	if !slices.Contains(sheet.Surface.AddedExternalImports, "github.com/example/extpkg") ||
		!slices.Contains(sheet.Surface.AddedExternalImports, "node:child_process") {
		t.Errorf("expected external imports detected, got %+v", sheet.Surface.AddedExternalImports)
	}

	// Side-effect categories: env, exec, fs, net.
	cats := map[string]bool{}
	for _, hit := range sheet.SideEffects {
		cats[hit.Category] = true
	}
	for _, wantCat := range []string{"env", "exec", "fs", "net"} {
		if !cats[wantCat] {
			t.Errorf("missing side-effect category %q in %+v", wantCat, sheet.SideEffects)
		}
	}

	// All 5 claim mismatch kinds must trigger.
	claimKinds := map[string]bool{}
	for _, c := range sheet.Claims {
		claimKinds[c.Kind] = true
	}
	for _, wantKind := range []string{
		"nonexistent_path_claim",
		"symbol_not_in_diff",
		"test_count_mismatch",
		"broad_test_claim_narrow_eval",
		"api_unchanged_contradicted",
	} {
		if !claimKinds[wantKind] {
			t.Errorf("missing expected claim mismatch %q in %+v", wantKind, sheet.Claims)
		}
	}
}

func TestBuild_TimeoutFailsOpen(t *testing.T) {
	t.Parallel()
	r := newTestRepo(t)
	r.write("pkg/a/a.go", "package a\nfunc A() {}\n")
	base := r.commit("base")
	r.write("pkg/a/a.go", "package a\nfunc A() {}\nfunc B() {}\n")
	head := r.commit("head")

	sheet, err := Build(t.Context(), Input{
		RepoDir: r.dir,
		BaseSHA: base,
		HeadSHA: head,
		Timeout: time.Nanosecond,
	})
	if err != nil {
		t.Fatalf("expected fail-open nil error on timeout, got %v", err)
	}
	if !sheet.Incomplete || sheet.IncompleteReason != "timeout" {
		t.Fatalf("expected Incomplete=true reason=timeout, got %+v", sheet)
	}
}

func TestBuild_ValidClaimsAndSubdirEvalCommandsProduceNoFalsePositives(t *testing.T) {
	t.Parallel()
	r := newTestRepo(t)
	r.write("go.mod", "module example.com/clean\n\ngo 1.24\n")
	r.write("pkg/svc/svc.go", "package svc\nfunc Compute(x int) int { return x }\n")
	r.write("web/src/api.ts", "export function load() { return fetch('/api/v1/ok') }\n")
	base := r.commit("base")

	r.write("pkg/svc/svc.go", "package svc\nfunc Compute(x int) int { return x + 1 }\n")
	r.write("web/src/api.ts", "export function load() { return fetch('/api/v1/ok') }\nexport function helper() { return load() }\n")
	head := r.commit("internal update")

	sheet, err := Build(t.Context(), Input{
		RepoDir: r.dir,
		BaseSHA: base,
		HeadSHA: head,
		Body:    "Обновил `pkg/svc/svc.go` и `Compute`. Все тесты прошли: 5 tests passed. API не менялся.",
		EvalOutcomes: []EvalOutcomeInput{
			{Command: "go test -race ./pkg/svc && cd web && bun test src/api.ts", Passed: true, TestsRun: 5, TestsPassed: 5},
		},
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(sheet.ImpactEval.UnevaluatedChangedPackages) != 0 {
		t.Errorf("expected all changed packages evaluated, got %+v (eval=%+v)", sheet.ImpactEval.UnevaluatedChangedPackages, sheet.ImpactEval.EvaluatedPackages)
	}
	if len(sheet.Claims) != 0 {
		t.Errorf("expected zero claim mismatches for truthful body, got %+v", sheet.Claims)
	}
}
