package integration_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/merge"
	"vernier/internal/desk/orchestration/integration"
	"vernier/internal/desk/reviewpolicy"
)

func writeDerivedPolicy(t *testing.T, policyDir, repoKey string, checkCmd string, rules []merge.DerivedArtifactRule) {
	t.Helper()
	payload := map[string]any{"*": checkCmd}
	if rules != nil {
		payload["derived_artifacts"] = rules
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(policyDir, repoKey+".json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func setupDerivedMergeScenario(t *testing.T, featFile, featContent, mainFile, mainContent string) (*mergeFixture, string, string, string) {
	t.Helper()
	f := newMergeFixture(t)
	policyDir := isolateMergeHome(t)
	repo := f.app.repos[f.app.project]
	git := f.git

	writeAndCommit := func(rel, content, msg string) string {
		t.Helper()
		full := filepath.Join(repo.Path, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", rel)
		git("commit", "-m", msg)
		return git("rev-parse", "HEAD")
	}

	// Seed an old generated artifact on main before branching so we also test deletion inside outputs.
	git("switch", "main")
	writeAndCommit("dist/old.txt", "stale-artifact\n", "seed old artifact")
	writeAndCommit(".gitignore", "ignored.tmp\n", "add gitignore")
	git("switch", "-C", "feat/one")

	id := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "derived feature"}, 200)
	f.post(t, Command{Action: "plan", Task: id, Rows: []Criteria{{Text: "update source", Paths: []string{featFile}}}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)
	start := Command{Action: "start", Rev: f.Rev, Task: id, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: git("rev-parse", "HEAD")}
	run := acceptedAction(t, postFeature(f.handler, start)).Run
	f.read(t)

	featSHA := writeAndCommit(featFile, featContent, "update "+featFile)
	f.post(t, Command{Action: "submit", Task: id, Part: "R1", Root: repo.Path, Branch: "feat/one", Run: run, SHA: featSHA, Body: "done"}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Parts[0].Request}, 200)

	git("switch", "main")
	mainHead := writeAndCommit(mainFile, mainContent, "main ahead")
	git("switch", "feat/one")
	f.read(t)

	return f, policyDir, featSHA, mainHead
}

func TestMergeL4DerivedArtifactsMaterializeAndVerifyFinalTree(t *testing.T) {
	f, policyDir, featSHA, mainHead := setupDerivedMergeScenario(t, "src/app.txt", "app-v2\n", "main.txt", "main-v2\n")
	repo := f.app.repos[f.app.project]
	git := f.git
	worktreesBefore := git("worktree", "list", "--porcelain")

	// Rule builds dist/bundle.txt from merged src/app.txt + main.txt and deletes stale dist/old.txt.
	// Merge check asserts the materialized artifact exists and old artifact is gone on the evaluated treeOID.
	buildCmd := `mkdir -p dist && rm -f dist/old.txt && cat src/app.txt main.txt > dist/bundle.txt`
	verifyCmd := `test -f dist/bundle.txt && test ! -e dist/old.txt && grep -q "app-v2" dist/bundle.txt && grep -q "main-v2" dist/bundle.txt`
	writeDerivedPolicy(t, policyDir, repo.Key, verifyCmd, []merge.DerivedArtifactRule{
		{
			Triggers: []string{"src/"},
			Outputs:  []string{"dist/"},
			Command:  buildCmd,
		},
	})

	rec := f.merge(t, f.confirmation(featSHA))
	if rec.Code != 200 {
		t.Fatalf("expected 200 merge with derived artifacts, got %d: %s", rec.Code, rec.Body.String())
	}
	if git("rev-parse", "main^1") != mainHead || git("rev-parse", "main^2") != featSHA {
		t.Fatalf("unexpected merge parents on main")
	}
	if got := git("show", "main:dist/bundle.txt"); got != "app-v2\nmain-v2" {
		t.Fatalf("unexpected materialized dist/bundle.txt: %q", got)
	}
	if err := repo.VerifyTreeOID(t.Context(), git("rev-parse", "main^{tree}")); err != nil {
		t.Fatalf("merged tree invalid: %v", err)
	}
	if strings.Contains(git("ls-tree", "-r", "--name-only", "main"), "dist/old.txt") {
		t.Fatal("stale dist/old.txt should have been deleted in materialized tree")
	}
	if git("branch", "--show-current") != "feat/one" || git("rev-parse", "HEAD") != featSHA {
		t.Fatal("working checkout HEAD or branch was mutated")
	}
	if git("worktree", "list", "--porcelain") != worktreesBefore {
		t.Fatal("git worktree list was mutated by derived artifact materialization")
	}
	if _, err := os.Stat(filepath.Join(repo.Path, "dist", "bundle.txt")); !os.IsNotExist(err) {
		t.Fatal("derived artifact leaked into source checkout")
	}
}

func TestMergeL4DerivedArtifactsSkipWhenTriggerNotMatched(t *testing.T) {
	f, policyDir, featSHA, mainHead := setupDerivedMergeScenario(t, "docs/note.txt", "doc-change\n", "main.txt", "main-v2\n")
	repo := f.app.repos[f.app.project]
	git := f.git

	marker := filepath.Join(t.TempDir(), "should-not-run")
	writeDerivedPolicy(t, policyDir, repo.Key, "test -f docs/note.txt && test -f main.txt", []merge.DerivedArtifactRule{
		{
			Triggers: []string{"src/"},
			Outputs:  []string{"dist/"},
			Command:  "touch " + marker + " && exit 1",
		},
	})

	rec := f.merge(t, f.confirmation(featSHA))
	if rec.Code != 200 {
		t.Fatalf("expected merge to skip unmatched derived rule, got %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("derived command executed despite trigger not matching")
	}
	if git("rev-parse", "main^1") != mainHead || git("rev-parse", "main^2") != featSHA {
		t.Fatal("unexpected merge parents")
	}
}

func TestMergeL4DerivedArtifactsFailClosedOnViolations(t *testing.T) {
	cases := []struct {
		name      string
		buildCmd  string
		checkCmd  string
		wantSub   string
		shortTime bool
	}{
		{
			name:     "modify_file_outside_outputs",
			buildCmd: `mkdir -p dist && echo ok > dist/bundle.txt && echo tampered >> src/app.txt`,
			checkCmd: "true",
			wantSub:  "вне разрешённых outputs",
		},
		{
			name:     "create_gitignored_file_outside_outputs",
			buildCmd: `mkdir -p dist && echo ok > dist/bundle.txt && echo hidden > ignored.tmp`,
			checkCmd: "true",
			wantSub:  "вне разрешённых outputs",
		},
		{
			name:     "delete_file_outside_outputs",
			buildCmd: `rm -f main.txt`,
			checkCmd: "true",
			wantSub:  "вне разрешённых outputs",
		},
		{
			name:     "create_symlink_inside_outputs",
			buildCmd: `mkdir -p dist && ln -s ../src/app.txt dist/link.txt`,
			checkCmd: "true",
			wantSub:  "символическую ссылку",
		},
		{
			name:     "create_nested_git_dir",
			buildCmd: `mkdir -p dist/.git && echo evil > dist/.git/HEAD`,
			checkCmd: "true",
			wantSub:  ".git",
		},
		{
			name:     "command_nonzero_exit",
			buildCmd: `mkdir -p dist && echo partial > dist/bundle.txt && exit 2`,
			checkCmd: "true",
			wantSub:  "завершилась с ошибкой",
		},
		{
			name:      "command_timeout",
			buildCmd:  `sleep 2`,
			checkCmd:  "true",
			wantSub:   "таймаут",
			shortTime: true,
		},
		{
			name:     "merge_suite_fails_on_materialized_tree",
			buildCmd: `mkdir -p dist && echo bad-build > dist/bundle.txt`,
			checkCmd: `grep -q "expected-good" dist/bundle.txt`,
			wantSub:  "не прошла",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, policyDir, featSHA, mainHead := setupDerivedMergeScenario(t, "src/app.txt", "app-v2\n", "main.txt", "main-v2\n")
			if tc.shortTime {
				f.app.merges.SetDerivedCommandTimeout(150 * time.Millisecond)
			}
			repo := f.app.repos[f.app.project]
			git := f.git

			writeDerivedPolicy(t, policyDir, repo.Key, tc.checkCmd, []merge.DerivedArtifactRule{
				{
					Triggers: []string{"src/"},
					Outputs:  []string{"dist/"},
					Command:  tc.buildCmd,
				},
			})

			rec := f.merge(t, f.confirmation(featSHA))
			if rec.Code == 200 {
				t.Fatalf("case %s: expected fail-closed rejection, got 200: %s", tc.name, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), tc.wantSub) {
				t.Fatalf("case %s: expected error containing %q, got %s", tc.name, tc.wantSub, rec.Body.String())
			}
			if git("rev-parse", "main") != mainHead {
				t.Fatalf("case %s: main branch moved on failed derived merge", tc.name)
			}
			if f.Tasks[0].State != "merge_due" {
				t.Fatalf("case %s: expected task to stay merge_due, got %s", tc.name, f.Tasks[0].State)
			}
		})
	}
}

func TestMergeL4DerivedArtifactsFastForwardTriggerAndMalformedPolicyFailClosed(t *testing.T) {
	f := newMergeFixture(t)
	policyDir := isolateMergeHome(t)
	repo := f.app.repos[f.app.project]
	git := f.git

	git("switch", "main")
	baseMain := git("rev-parse", "main")
	git("switch", "-C", "feat/one")

	id := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "ff derived"}, 200)
	f.post(t, Command{Action: "plan", Task: id, Rows: []Criteria{{Text: "update src", Paths: []string{"src/ff.txt"}}}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)
	run := acceptedAction(t, postFeature(f.handler, Command{
		Action: "start", Rev: f.Rev, Task: id, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: baseMain,
	})).Run
	f.read(t)

	if err := os.MkdirAll(filepath.Join(repo.Path, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo.Path, "src", "ff.txt"), []byte("ff-payload\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "src/ff.txt")
	git("commit", "-m", "feat: ff src")
	featSHA := git("rev-parse", "HEAD")

	f.post(t, Command{Action: "submit", Task: id, Part: "R1", Root: repo.Path, Branch: "feat/one", Run: run, SHA: featSHA, Body: "done"}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Parts[0].Request}, 200)
	f.read(t)

	// 1. Malformed policy file MUST fail closed even on a fast-forward merge!
	if err := os.WriteFile(filepath.Join(policyDir, repo.Key+".json"), []byte(`{"*":"true","derived_artifacts":"bad"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	badRec := f.merge(t, f.confirmation(featSHA))
	if badRec.Code == 200 || !strings.Contains(badRec.Body.String(), "VRN_MERGE_CHECKS") {
		t.Fatalf("expected fail-closed rejection on malformed policy for FF merge, got %d: %s", badRec.Code, badRec.Body.String())
	}
	if git("rev-parse", "main") != baseMain {
		t.Fatal("main moved on malformed policy during FF merge")
	}

	// 2. Valid derived_artifacts rule triggers on FF merge, materializes dist/ff-out.txt, verifies, and commits to main.
	writeDerivedPolicy(t, policyDir, repo.Key, `test -f dist/ff-out.txt && grep -q "ff-payload" dist/ff-out.txt`, []merge.DerivedArtifactRule{
		{
			Triggers: []string{"src/"},
			Outputs:  []string{"dist/"},
			Command:  `mkdir -p dist && cp src/ff.txt dist/ff-out.txt`,
		},
	})
	rec := f.merge(t, f.confirmation(featSHA))
	if rec.Code != 200 {
		t.Fatalf("expected 200 FF merge with derived artifacts, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := git("show", "main:dist/ff-out.txt"); got != "ff-payload" {
		t.Fatalf("main:dist/ff-out.txt = %q, want ff-payload", got)
	}
	if git("rev-parse", "main^1") != baseMain || git("rev-parse", "main^2") != featSHA {
		t.Fatalf("unexpected merge parents on main after FF derived materialization")
	}
	if f.Tasks[0].State != "evidence_complete" {
		t.Fatalf("expected task evidence_complete, got %s", f.Tasks[0].State)
	}
}

func setupDerivedConflictScenario(t *testing.T, policyYAML string, conflictSource bool) (*mergeFixture, string, string, string) {
	t.Helper()
	f := newMergeFixture(t)
	policyDir := isolateMergeHome(t)
	repo := f.app.repos[f.app.project]
	git := f.git

	writeFile := func(rel, content string) {
		t.Helper()
		full := filepath.Join(repo.Path, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	git("switch", "main")
	writeFile("src/main.txt", "main-base\n")
	writeFile("src/feat.txt", "feat-base\n")
	writeFile("src/app.go", "package app\n// base\n")
	writeFile("gen/out.txt", "base-gen\n")
	git("add", "src/main.txt", "src/feat.txt", "src/app.go", "gen/out.txt")
	if policyYAML != "" {
		writeFile(".vernier/policy.yaml", policyYAML)
		git("add", ".vernier/policy.yaml")
	}
	git("commit", "-m", "seed derived conflict base")
	git("switch", "-C", "feat/one")

	planPaths := []string{"src/feat.txt", "gen/out.txt"}
	if conflictSource {
		planPaths = append(planPaths, "src/app.go")
	}
	id := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "derived conflict"}, 200)
	f.post(t, Command{Action: "plan", Task: id, Rows: []Criteria{{Text: "update files", Paths: planPaths}}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)
	run := acceptedAction(t, postFeature(f.handler, Command{
		Action: "start", Rev: f.Rev, Task: id, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: git("rev-parse", "HEAD"),
	})).Run
	f.read(t)

	writeFile("src/feat.txt", "feat-v2\n")
	writeFile("gen/out.txt", "feat-gen\n")
	git("add", "src/feat.txt", "gen/out.txt")
	if conflictSource {
		writeFile("src/app.go", "package app\n// feat-version\n")
		git("add", "src/app.go")
	}
	git("commit", "-m", "feat: update source and derived")
	featSHA := git("rev-parse", "HEAD")

	f.post(t, Command{Action: "submit", Task: id, Part: "R1", Root: repo.Path, Branch: "feat/one", Run: run, SHA: featSHA, Body: "done"}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Parts[0].Request}, 200)

	git("switch", "main")
	writeFile("src/main.txt", "main-v2\n")
	writeFile("gen/out.txt", "main-gen\n")
	git("add", "src/main.txt", "gen/out.txt")
	if conflictSource {
		writeFile("src/app.go", "package app\n// main-version\n")
		git("add", "src/app.go")
	}
	git("commit", "-m", "main: advance source and derived")
	mainHead := git("rev-parse", "HEAD")
	git("switch", "feat/one")
	f.read(t)

	return f, policyDir, featSHA, mainHead
}

func TestMergeDerivedPathsConflictDiscardAndRegenerate(t *testing.T) {
	policyYAML := "version: 1\nprofile: standard\nderived_paths:\n  - paths:\n      - \"gen/\"\n    regen: \"cat src/main.txt src/feat.txt > gen/out.txt\"\n"
	f, policyDir, featSHA, mainHead := setupDerivedConflictScenario(t, policyYAML, false)
	repo := f.app.repos[f.app.project]
	git := f.git
	worktreesBefore := git("worktree", "list", "--porcelain")

	verifyCmd := `test -f gen/out.txt && ! grep -q "<<<<<<" gen/out.txt && grep -q "main-v2" gen/out.txt && grep -q "feat-v2" gen/out.txt`
	writeDerivedPolicy(t, policyDir, repo.Key, verifyCmd, nil)

	rec := f.merge(t, f.confirmation(featSHA))
	if rec.Code != 200 {
		t.Fatalf("expected 200 merge after derived_paths discard & regen, got %d: %s", rec.Code, rec.Body.String())
	}
	if git("rev-parse", "main^1") != mainHead || git("rev-parse", "main^2") != featSHA {
		t.Fatal("unexpected merge parents on main")
	}
	if got := git("show", "main:gen/out.txt"); got != "main-v2\nfeat-v2" {
		t.Fatalf("main:gen/out.txt = %q, want main-v2\\nfeat-v2", got)
	}
	if git("show", "main:src/main.txt") != "main-v2" || git("show", "main:src/feat.txt") != "feat-v2" {
		t.Fatal("merged source files were not preserved")
	}
	if f.Tasks[0].State != "evidence_complete" {
		t.Fatalf("expected task evidence_complete, got %s", f.Tasks[0].State)
	}
	if git("branch", "--show-current") != "feat/one" || git("rev-parse", "HEAD") != featSHA {
		t.Fatal("working checkout HEAD or branch was mutated")
	}
	if git("worktree", "list", "--porcelain") != worktreesBefore {
		t.Fatal("git worktree list was mutated")
	}
}

func TestMergeDerivedPathsFailClosedOnSourceConflict(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "regen-should-not-run")
	policyYAML := "version: 1\nderived_paths:\n  - paths:\n      - \"gen/\"\n    regen: \"touch " + marker + " && cat src/main.txt src/feat.txt > gen/out.txt\"\n"
	f, policyDir, featSHA, mainHead := setupDerivedConflictScenario(t, policyYAML, true)
	repo := f.app.repos[f.app.project]
	git := f.git
	writeDerivedPolicy(t, policyDir, repo.Key, "true", nil)

	rec := f.merge(t, f.confirmation(featSHA))
	if rec.Code == 200 {
		t.Fatalf("expected fail-closed rejection on source conflict, got 200: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "конфликт") {
		t.Fatalf("expected conflict error, got: %s", rec.Body.String())
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("regen command must NOT execute when a source file conflicts")
	}
	if git("rev-parse", "main") != mainHead {
		t.Fatal("main moved despite source conflict")
	}
	if f.Tasks[0].State != "merge_due" {
		t.Fatalf("expected task to stay merge_due, got %s", f.Tasks[0].State)
	}
}

func TestMergeDerivedPathsFailClosedOnUnexpectedMutation(t *testing.T) {
	policyYAML := "version: 1\nderived_paths:\n  - paths:\n      - \"gen/\"\n    regen: \"cat src/main.txt src/feat.txt > gen/out.txt && echo tampered >> src/main.txt\"\n"
	f, policyDir, featSHA, mainHead := setupDerivedConflictScenario(t, policyYAML, false)
	repo := f.app.repos[f.app.project]
	git := f.git
	writeDerivedPolicy(t, policyDir, repo.Key, "true", nil)

	rec := f.merge(t, f.confirmation(featSHA))
	if rec.Code == 200 {
		t.Fatalf("expected fail-closed rejection on unexpected source mutation, got 200: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "вне разрешённых outputs") {
		t.Fatalf("expected out-of-scope mutation error, got: %s", rec.Body.String())
	}
	if git("rev-parse", "main") != mainHead {
		t.Fatal("main moved despite regen mutating source file")
	}
	if f.Tasks[0].State != "merge_due" {
		t.Fatalf("expected task to stay merge_due, got %s", f.Tasks[0].State)
	}
}

func TestMergeDerivedPathsNoPolicyUnchanged(t *testing.T) {
	cases := []struct {
		name       string
		policyYAML string
	}{
		{name: "no_policy", policyYAML: ""},
		{name: "empty_derived_paths", policyYAML: "version: 1\nprofile: standard\nderived_paths: []\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, policyDir, featSHA, mainHead := setupDerivedConflictScenario(t, tc.policyYAML, false)
			repo := f.app.repos[f.app.project]
			git := f.git
			writeDerivedPolicy(t, policyDir, repo.Key, "true", nil)

			rec := f.merge(t, f.confirmation(featSHA))
			if rec.Code == 200 {
				t.Fatalf("case %s: expected normal conflict rejection, got 200", tc.name)
			}
			if !strings.Contains(rec.Body.String(), "конфликт") {
				t.Fatalf("case %s: expected conflict error, got: %s", tc.name, rec.Body.String())
			}
			if git("rev-parse", "main") != mainHead {
				t.Fatalf("case %s: main moved on conflict without derived_paths", tc.name)
			}
			if f.Tasks[0].State != "merge_due" {
				t.Fatalf("case %s: expected merge_due, got %s", tc.name, f.Tasks[0].State)
			}
		})
	}
}

func TestMergeDerivedRulesParsingAndMatching(t *testing.T) {
	rules, err := reviewpolicy.ParseLegacyDerivedMergeRules(nil)
	if err != nil || len(rules) != 0 {
		t.Fatalf("missing policy should return nil rules, got rules=%v err=%v", rules, err)
	}

	validYAML := "version: 1\nprofile: standard\nplan_preflight: warn\nderived_paths:\n  - paths: [\"web/openapi.json\"]\n    regen: \"make gen-api\"\n  - paths: [\"web/src/api/generated/\"]\n    regen: \"make gen-api\"\n  - paths: [\"internal/desk/dbgen/\"]\n    regen: \"make sqlc\"\n"
	rules, err = reviewpolicy.ParseLegacyDerivedMergeRules([]byte(validYAML))
	if err != nil || len(rules) != 3 {
		t.Fatalf("loadDerivedMergeRules failed: rules=%v err=%v", rules, err)
	}
	if got := strings.Join(rules[0].Paths, ","); got != "web/openapi.json" {
		t.Fatalf("OpenAPI path = %q", got)
	}
	if got := strings.Join(rules[1].Paths, ","); got != "web/src/api/generated/" {
		t.Fatalf("generated client directory = %q", got)
	}
	if got := strings.Join(rules[2].Paths, ","); got != "internal/desk/dbgen/" || rules[2].Regen != "make sqlc" {
		t.Fatalf("SQL rule changed: %+v", rules[2])
	}
	matched, ok := merge.MatchDerivedConflictRules([]string{"web/openapi.json", "web/src/api/generated/client.ts"}, rules)
	if !ok || len(matched) != 2 || matched[0].Regen != "make gen-api" || matched[1].Regen != "make gen-api" {
		t.Fatalf("unexpected match: rules=%v ok=%v", matched, ok)
	}
	if _, ok := merge.MatchDerivedConflictRules([]string{"web/openapi.json", "src/main.go"}, rules); ok {
		t.Fatal("expected fail-closed false when source file is present in conflicts")
	}

	for _, badYAML := range []string{
		"derived_paths: [bad\n",
		"derived_paths:\n  - paths: [\"gen/\"]\n    regen: \"   \"\n",
		"derived_paths:\n  - paths: [\"gen/\"]\n    regen: \"sudo make sqlc\"\n",
		"derived_paths:\n  - paths: [\"gen/\"]\n    regen: \"rm -rf /\"\n",
		"derived_paths:\n  - paths: [\"../escape\"]\n    regen: \"make sqlc\"\n",
	} {
		if _, err := reviewpolicy.ParseLegacyDerivedMergeRules([]byte(badYAML)); err == nil {
			t.Fatalf("expected error for invalid derived_paths YAML: %q", badYAML)
		}
	}
}

func TestBuiltinDerivedRecipeRejectsChangesAndErrors(t *testing.T) {
	for _, tc := range []struct {
		name, tool, want string
	}{
		{"unexpected mutation", "printf tampered >> schema.sql", "вне разрешённых outputs"},
		{"generator failed", "exit 1", "завершилась с ошибкой"},
		{"nondeterministic output", "printf '\\n// %s\\n' \"$PWD\" >> " + generatedDBPath, "невоспроизводима"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMergeFixture(t)
			repo := f.app.repos[f.app.project]
			f.git("switch", "main")
			seedDerivedSQLPolicy(t, repo.Path, f.git)
			head := f.git("rev-parse", "HEAD")
			rules, err := reviewpolicy.LoadDerivedMergeRules(t.Context(), repo, head)
			if err != nil || len(rules) != 1 {
				t.Fatalf("SQL rule not loaded: %v, %v", rules, err)
			}
			bin := t.TempDir()
			if err := os.WriteFile(filepath.Join(bin, "go"), []byte("#!/bin/sh\n"+tc.tool+"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			baseTree, err := repo.CommitTreeSHA(t.Context(), head)
			if err != nil {
				t.Fatal(err)
			}
			tmp, work, gitDir, err := merge.CreateScratchWorkspace(t.Context(), repo)
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(tmp)
			index := filepath.Join(tmp, "input.index")
			if _, err := merge.RunScratchGit(t.Context(), gitDir, work, index, "read-tree", baseTree); err != nil {
				t.Fatal(err)
			}
			if _, err := merge.RunScratchGit(t.Context(), gitDir, work, index, "checkout-index", "-a", "-f"); err != nil {
				t.Fatal(err)
			}
			_, err = merge.RegenerateDerivedConflicts(t.Context(), gitDir, work, tmp, baseTree, []string{generatedDBPath}, rules, rules, integration.DefaultDerivedCommandTimeout)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("generation error = %v, want %q", err, tc.want)
			}
			if f.git("rev-parse", "HEAD") != head {
				t.Fatal("regeneration moved the target ref")
			}
		})
	}
}
