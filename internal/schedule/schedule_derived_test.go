package schedule

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var testDerivedPaths = []string{
	"internal/desk/dbgen/",
	"web/openapi.json",
	"web/src/api/generated/",
}

func TestDerivedPathsCompatibleSimultaneously(t *testing.T) {
	t.Parallel()

	snap := Snapshot{
		Rev: 20,
		Tasks: []Task{
			{
				ID: "t1", Number: 1, Title: "P1 · migration A", Kind: "work", Repo: "r", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
				Parts: []PartSpec{{
					Key:   "R1",
					State: "missing",
					Paths: []string{"internal/desk/api_a.go", "internal/desk/dbgen/", "web/openapi.json", "web/src/api/generated/"},
				}},
			},
			{
				ID: "t2", Number: 2, Title: "P1 · migration B", Kind: "work", Repo: "r", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
				Parts: []PartSpec{{
					Key:   "R1",
					State: "missing",
					Paths: []string{"internal/desk/api_b.go", "internal/desk/dbgen/queries.sql.go", "web/openapi.json", "web/src/api/generated/client.ts"},
				}},
			},
		},
	}

	// Without DerivedPaths, they conflict on dbgen/, openapi.json, and generated/.
	plain := Build(t.Context(), snap, "", Options{})
	if len(plain.Compatible) != 1 || len(plain.Waiting) != 1 || plain.Waiting[0].Reasons[0].Code != "path_conflict" {
		t.Fatalf("expected conflict without DerivedPaths, got compatible=%+v waiting=%+v", plain.Compatible, plain.Waiting)
	}

	// With DerivedPaths, both parts are compatible simultaneously.
	report := Build(t.Context(), snap, "", Options{DerivedPaths: testDerivedPaths})
	if len(report.Compatible) != 2 {
		t.Fatalf("expected both tasks compatible with DerivedPaths, got compatible=%+v waiting=%+v", report.Compatible, report.Waiting)
	}
	if len(report.Waiting) != 0 {
		t.Fatalf("expected no waiting tasks, got %+v", report.Waiting)
	}
	if report.Compatible[0].Task != "VRN-1" || report.Compatible[1].Task != "VRN-2" {
		t.Fatalf("unexpected compatible order: %+v", report.Compatible)
	}
	// Declared paths must be preserved intact on output parts.
	if !slices.Contains(report.Compatible[0].Paths, "internal/desk/dbgen/") || !slices.Contains(report.Compatible[1].Paths, "web/openapi.json") {
		t.Fatalf("expected original declared paths preserved, got %+v", report.Compatible)
	}
}

func TestDerivedPathsMixedWithSourceOverlapStillConflicts(t *testing.T) {
	t.Parallel()

	snap := Snapshot{
		Rev: 21,
		Tasks: []Task{
			{
				ID: "t1", Number: 1, Title: "P1 · schema A", Kind: "work", Repo: "r", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
				Parts: []PartSpec{{
					Key:   "R1",
					State: "missing",
					Paths: []string{"internal/desk/migrations.go", "internal/desk/dbgen/", "web/openapi.json"},
				}},
			},
			{
				ID: "t2", Number: 2, Title: "P1 · schema B", Kind: "work", Repo: "r", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
				Parts: []PartSpec{{
					Key:   "R1",
					State: "missing",
					Paths: []string{"internal/desk/migrations.go", "internal/desk/dbgen/", "web/openapi.json"},
				}},
			},
		},
	}

	report := Build(t.Context(), snap, "", Options{DerivedPaths: testDerivedPaths})
	if len(report.Compatible) != 1 || report.Compatible[0].Task != "VRN-1" {
		t.Fatalf("expected only VRN-1 compatible, got %+v", report.Compatible)
	}
	if len(report.Waiting) != 1 || report.Waiting[0].Task != "VRN-2" {
		t.Fatalf("expected VRN-2 waiting, got %+v", report.Waiting)
	}
	w := report.Waiting[0]
	if len(w.Reasons) != 1 || w.Reasons[0].Code != "path_conflict" {
		t.Fatalf("expected single path_conflict reason, got %+v", w.Reasons)
	}
	wantOverlap := []string{"internal/desk/migrations.go"}
	if !slices.Equal(w.Reasons[0].Paths, wantOverlap) {
		t.Fatalf("expected only real source overlap %v, got %v", wantOverlap, w.Reasons[0].Paths)
	}
	if strings.Contains(w.UnblockHint, "dbgen/") {
		t.Fatalf("unblock hint should not reference derived path dbgen/: %q", w.UnblockHint)
	}
	if !slices.Contains(w.Paths, "internal/desk/dbgen/") {
		t.Fatalf("expected declared paths preserved on waiting item, got %v", w.Paths)
	}
}

func TestDerivedPathsActiveRunOverlap(t *testing.T) {
	t.Parallel()

	snap := Snapshot{
		Rev: 22,
		Tasks: []Task{
			{
				ID: "t1", Number: 1, Title: "P1 · active", Kind: "work", Repo: "r", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
				Runs: []Run{{ID: 100, Plan: 1, Part: "R1", Holder: "worker-1", Branch: "feat/vrn-1", Root: "/tmp/wt1"}},
				Parts: []PartSpec{{
					Key:   "R1",
					State: "missing",
					Paths: []string{"internal/desk/a.go", "internal/desk/dbgen/", "web/openapi.json"},
				}},
			},
			{
				ID: "t2", Number: 2, Title: "P1 · derived-only overlap", Kind: "work", Repo: "r", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
				Parts: []PartSpec{{
					Key:   "R1",
					State: "missing",
					Paths: []string{"internal/desk/b.go", "internal/desk/dbgen/", "web/openapi.json"},
				}},
			},
			{
				ID: "t3", Number: 3, Title: "P1 · source overlap", Kind: "work", Repo: "r", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
				Parts: []PartSpec{{
					Key:   "R1",
					State: "missing",
					Paths: []string{"internal/desk/a.go", "internal/desk/dbgen/"},
				}},
			},
		},
	}

	report := Build(t.Context(), snap, "", Options{DerivedPaths: testDerivedPaths})
	if len(report.Compatible) != 1 || report.Compatible[0].Task != "VRN-2" {
		t.Fatalf("expected VRN-2 compatible despite active run derived overlap, got %+v", report.Compatible)
	}
	if len(report.Waiting) != 1 || report.Waiting[0].Task != "VRN-3" {
		t.Fatalf("expected VRN-3 waiting on active run source overlap, got %+v", report.Waiting)
	}
	wantOverlap := []string{"internal/desk/a.go"}
	if !slices.Equal(report.Waiting[0].Reasons[0].Paths, wantOverlap) {
		t.Fatalf("expected active conflict paths %v, got %v", wantOverlap, report.Waiting[0].Reasons[0].Paths)
	}
}

func TestDerivedPathsOnlyPartParticipatesCleanly(t *testing.T) {
	t.Parallel()

	snap := Snapshot{
		Rev: 23,
		Tasks: []Task{
			{
				ID: "t1", Number: 1, Title: "P1 · regen sqlc only", Kind: "work", Repo: "r", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
				Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{"internal/desk/dbgen/"}}},
			},
			{
				ID: "t2", Number: 2, Title: "P1 · regen api only", Kind: "work", Repo: "r", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
				Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{"internal/desk/dbgen/queries.sql.go", "web/openapi.json"}}},
			},
			{
				ID: "t3", Number: 3, Title: "P1 · broad source dir", Kind: "work", Repo: "r", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
				Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{"internal/desk/"}}},
			},
		},
	}

	report := Build(t.Context(), snap, "", Options{DerivedPaths: testDerivedPaths})
	if len(report.Compatible) != 3 || len(report.Waiting) != 0 {
		t.Fatalf("expected all 3 parts compatible cleanly, got compatible=%+v waiting=%+v", report.Compatible, report.Waiting)
	}
	if !slices.Equal(report.Compatible[0].Paths, []string{"internal/desk/dbgen/"}) {
		t.Fatalf("expected derived-only part paths preserved, got %v", report.Compatible[0].Paths)
	}
}

func TestDerivedPathsPendingIndexExclusion(t *testing.T) {
	repo := initTestRepo(t)
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	baseSHA := run("rev-parse", "HEAD")
	run("checkout", "-b", "feat/vrn-1-r1")
	writeFile := func(rel, content string) {
		t.Helper()
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("internal/desk/a.go", "package desk\n")
	writeFile("internal/desk/dbgen/queries.sql.go", "package dbgen\n")
	writeFile("web/openapi.json", "{}\n")
	run("add", ".")
	run("commit", "-m", "vrn-1 r1 work")
	r1SHA := run("rev-parse", "HEAD")
	run("checkout", "main")

	snap := Snapshot{
		Rev:   30,
		Repos: map[string]Repo{"repo": {Path: repo, Branch: "main"}},
		Tasks: []Task{
			{
				ID: "t1", Number: 1, Title: "P1 · accepted unmerged", Kind: "work", Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
				Parts: []PartSpec{{
					Key:     "R1",
					State:   "accepted",
					Paths:   []string{"internal/desk/a.go", "internal/desk/dbgen/", "web/openapi.json"},
					Commits: map[string]string{"repo": r1SHA},
					Due:     []string{"repo"},
				}},
				History: []Review{{
					ID:       10,
					Plan:     1,
					Key:      "R1",
					Commits:  map[string]string{"repo": r1SHA},
					Checkout: &Checkout{Branch: "feat/vrn-1-r1", Base: baseSHA},
				}},
			},
			{
				ID: "t2", Number: 2, Title: "P1 · overlaps only derived", Kind: "work", Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
				Parts: []PartSpec{{
					Key:   "R1",
					State: "missing",
					Paths: []string{"internal/desk/b.go", "internal/desk/dbgen/", "web/openapi.json"},
				}},
			},
			{
				ID: "t3", Number: 3, Title: "P1 · overlaps source and derived", Kind: "work", Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
				Parts: []PartSpec{{
					Key:   "R1",
					State: "missing",
					Paths: []string{"internal/desk/a.go", "internal/desk/dbgen/"},
				}},
			},
		},
	}

	report := Build(t.Context(), snap, "", Options{DerivedPaths: testDerivedPaths})
	if len(report.Compatible) != 1 || report.Compatible[0].Task != "VRN-2" {
		t.Fatalf("expected VRN-2 compatible when pending overlap is derived-only, got compatible=%+v waiting=%+v", report.Compatible, report.Waiting)
	}
	if len(report.Waiting) != 1 || report.Waiting[0].Task != "VRN-3" {
		t.Fatalf("expected VRN-3 waiting on pending source overlap, got %+v", report.Waiting)
	}
	reason := report.Waiting[0].Reasons[0]
	if reason.Code != "pending_result" {
		t.Fatalf("expected pending_result reason, got %+v", reason)
	}
	wantOverlap := []string{"internal/desk/a.go"}
	if !slices.Equal(reason.Paths, wantOverlap) {
		t.Fatalf("expected pending_result overlap %v, got %v", wantOverlap, reason.Paths)
	}
}

func TestRepoDerivedPolicyPinnedAndFailClosed(t *testing.T) {
	root := initTestRepo(t)
	run := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = root
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, b)
		}
	}
	write := func(name, text string) {
		t.Helper()
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const generated = "internal/desk/dbgen/query.sql.go"
	const handwritten = "internal/desk/dbgen/compat.go"
	const valid = "derived_paths:\n  - paths: [internal/desk/dbgen/]\n    regen: make sqlc\n"
	write(derivedPolicyPath, valid)
	write(generated, "// Code generated by sqlc. DO NOT EDIT.\npackage dbgen\n")
	write(handwritten, "package dbgen\n")
	write("Makefile", "sqlc:\n\tgo run github.com/sqlc-dev/sqlc/cmd/sqlc@v1.29.0 generate\n")
	write("sqlc.yaml", "sql:\n  - schema: schema.sql\n    queries: query.sql\n")
	write("schema.sql", "CREATE TABLE widgets (id integer);\n")
	write("query.sql", "-- name: GetWidget :one\nSELECT id FROM widgets;\n")
	run("add", "--", derivedPolicyPath, "Makefile", "sqlc.yaml", "schema.sql", "query.sql", generated, handwritten)
	run("-c", "user.name=Tester", "-c", "user.email=test@example.com", "commit", "-m", "configure generator")
	run("branch", "-f", "target")
	repo := Repo{Path: root, Branch: "target"}
	write(derivedPolicyPath, valid+"  - paths: [web/openapi.json]\n")
	write("Makefile", "missing:\n\tfalse\n")
	run("add", "--", derivedPolicyPath, "Makefile")
	run("-c", "user.name=Tester", "-c", "user.email=test@example.com", "commit", "-m", "incomplete working branch")

	if got := RepoDerivedPaths(t.Context(), repo); !slices.Equal(got, []string{generated}) {
		t.Fatalf("target derived paths = %v", got)
	}
	for _, overlap := range []string{handwritten, "internal/desk/dbgen/", strings.ToUpper(generated)} {
		if got := NonDerivedOverlappingPaths([]string{"internal/desk/"}, []string{overlap}, []string{generated}); len(got) == 0 {
			t.Fatalf("unproven conflict %q was ignored", overlap)
		}
	}
	run("branch", "-f", "target")
	if got := RepoDerivedPaths(t.Context(), repo); len(got) != 0 {
		t.Fatalf("incomplete target derived paths = %v", got)
	}
}

func TestRepoDerivedPolicyThirdPartyGenerators(t *testing.T) {
	root := initTestRepo(t)
	run := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = root
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, b)
		}
	}
	write := func(name, text string) {
		t.Helper()
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	policy := strings.Join([]string{
		"version: 1",
		"derived_paths:",
		"  - paths:",
		"      - gen/proto/",
		"    regen: buf generate",
		"  - paths:",
		"      - src/generated/",
		"      - prisma/client.ts",
		"    regen: prisma generate",
		"",
	}, "\n")
	write(derivedPolicyPath, policy)
	write("proto/orders.proto", "syntax = \"proto3\";\n")
	run("add", "--", derivedPolicyPath, "proto/orders.proto")
	run("-c", "user.name=Tester", "-c", "user.email=test@example.com", "commit", "-m", "configure third-party generators")

	repo := Repo{Path: root, Branch: "main"}
	rules, err := LoadDerivedRules(t.Context(), repo, "")
	if err != nil {
		t.Fatalf("LoadDerivedRules: %v", err)
	}
	if len(rules) != 2 {
		t.Fatalf("expected 2 rules, got %+v", rules)
	}
	derived := RepoDerivedPaths(t.Context(), repo)
	for _, want := range []string{"gen/proto/", "src/generated/", "prisma/client.ts"} {
		if !slices.Contains(derived, want) {
			t.Fatalf("RepoDerivedPaths() = %v, missing %q", derived, want)
		}
	}
	if got := NonDerivedOverlappingPaths(
		[]string{"proto/a.proto", "gen/proto/orders.pb.go", "prisma/client.ts"},
		[]string{"proto/b.proto", "gen/proto/orders.pb.go", "prisma/client.ts"},
		derived,
	); len(got) != 0 {
		t.Fatalf("third-party derived paths should not conflict, got %v", got)
	}
	if got := NonDerivedOverlappingPaths(
		[]string{"proto/orders.proto", "gen/proto/orders.pb.go"},
		[]string{"proto/orders.proto", "gen/proto/orders.pb.go"},
		derived,
	); !slices.Equal(got, []string{"proto/orders.proto"}) {
		t.Fatalf("expected source conflict on proto/orders.proto, got %v", got)
	}
}

func TestParseDerivedRulesSecurityRejections(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		yaml string
	}{
		{
			name: "parent traversal",
			yaml: "derived_paths:\n  - paths: [../escape/]\n    regen: buf generate\n",
		},
		{
			name: "absolute path",
			yaml: "derived_paths:\n  - paths: [/etc/passwd]\n    regen: buf generate\n",
		},
		{
			name: "git metadata path",
			yaml: "derived_paths:\n  - paths: [.git/hooks/]\n    regen: buf generate\n",
		},
		{
			name: "glob pattern path",
			yaml: "derived_paths:\n  - paths: [gen/*.pb.go]\n    regen: buf generate\n",
		},
		{
			name: "empty paths",
			yaml: "derived_paths:\n  - paths: []\n    regen: buf generate\n",
		},
		{
			name: "empty regen",
			yaml: "derived_paths:\n  - paths: [gen/proto/]\n    regen: \"   \"\n",
		},
		{
			name: "missing regen field",
			yaml: "derived_paths:\n  - paths: [gen/proto/]\n",
		},
		{
			name: "unknown extra field",
			yaml: "derived_paths:\n  - paths: [gen/proto/]\n    regen: buf generate\n    extra: true\n",
		},
		{
			name: "sudo regen",
			yaml: "derived_paths:\n  - paths: [gen/proto/]\n    regen: sudo buf generate\n",
		},
		{
			name: "rm rf root regen",
			yaml: "derived_paths:\n  - paths: [gen/proto/]\n    regen: buf generate && rm -rf /\n",
		},
		{
			name: "command substitution dollar paren",
			yaml: "derived_paths:\n  - paths: [gen/proto/]\n    regen: buf generate $(id)\n",
		},
		{
			name: "command substitution backtick",
			yaml: "derived_paths:\n  - paths: [gen/proto/]\n    regen: buf generate `id`\n",
		},
		{
			name: "newline injection in regen",
			yaml: "derived_paths:\n  - paths: [gen/proto/]\n    regen: \"buf generate\\nid\"\n",
		},
		{
			name: "duplicate regen command",
			yaml: "derived_paths:\n  - paths: [gen/a/]\n    regen: buf generate\n  - paths: [gen/b/]\n    regen: buf generate\n",
		},
		{
			name: "builtin path bypass with custom regen",
			yaml: "derived_paths:\n  - paths: [internal/desk/dbgen/]\n    regen: echo bypass\n",
		},
		{
			name: "builtin regen with tampered paths",
			yaml: "derived_paths:\n  - paths: [internal/desk/dbgen/, extra/]\n    regen: make sqlc\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if rules, err := parseDerivedRules([]byte(tc.yaml)); err == nil {
				t.Fatalf("expected error for %s, got rules=%+v", tc.name, rules)
			}
		})
	}
}
