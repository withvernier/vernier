package coordinator

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type resolveTestCmdCase struct {
	name      string
	files     []string
	paths     []string
	goPkgs    []string
	explicit  string
	wantCmd   string
	forbidSub string
}

func seedPromptRepoFiles(t *testing.T, dir string, files []string) {
	t.Helper()
	for _, rel := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func runResolveTestCmdCases(t *testing.T, cases []resolveTestCmdCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			seedPromptRepoFiles(t, dir, tc.files)

			in := PromptInput{
				TaskKey:      "VRN-977",
				PartKey:      "R1",
				BaseRef:      "main",
				WorktreePath: dir,
				AllowedPaths: tc.paths,
				GoPackages:   tc.goPkgs,
				TestCmd:      tc.explicit,
			}
			got := resolveProjectTestCmd(in)
			if got != tc.wantCmd {
				t.Fatalf("resolveProjectTestCmd = %q, want %q", got, tc.wantCmd)
			}
			if tc.forbidSub != "" && strings.Contains(got, tc.forbidSub) {
				t.Fatalf("resolveProjectTestCmd = %q must not contain %q", got, tc.forbidSub)
			}

			prompt, err := BuildDispatchPrompt(in)
			if err != nil {
				t.Fatalf("BuildDispatchPrompt: %v", err)
			}
			if !strings.Contains(prompt, tc.wantCmd) {
				t.Fatalf("dispatch prompt missing %q:\n%s", tc.wantCmd, prompt)
			}
			if tc.forbidSub != "" && strings.Contains(prompt, tc.forbidSub) {
				t.Fatalf("dispatch prompt must not contain %q:\n%s", tc.forbidSub, prompt)
			}
		})
	}
}

func TestResolveProjectTestCmdMixedRepoClosestManifest(t *testing.T) {
	t.Parallel()
	mixedFiles := []string{
		"go.mod",
		"internal/a.go",
		"web/bun.lock",
		"web/package.json",
		"web/src/a.tsx",
		"web/src/b.tsx",
	}

	runResolveTestCmdCases(t, []resolveTestCmdCase{
		{
			name:      "mixed repo web only selects bun in web subdir without go test",
			files:     mixedFiles,
			paths:     []string{"web/src/a.tsx"},
			wantCmd:   "cd web && bun test",
			forbidSub: "go test",
		},
		{
			name:      "mixed repo multiple web files deduplicated",
			files:     mixedFiles,
			paths:     []string{"web/src/a.tsx", "web/src/b.tsx", "web/package.json"},
			wantCmd:   "cd web && bun test",
			forbidSub: "go test",
		},
		{
			name:      "mixed repo web directory path",
			files:     mixedFiles,
			paths:     []string{"web/"},
			wantCmd:   "cd web && bun test",
			forbidSub: "go test",
		},
		{
			name:      "mixed repo go only selects go test for package",
			files:     mixedFiles,
			paths:     []string{"internal/a.go"},
			wantCmd:   "go test -race ./internal",
			forbidSub: "bun test",
		},
		{
			name:    "mixed repo go and web combines deterministically",
			files:   mixedFiles,
			paths:   []string{"internal/a.go", "web/src/a.tsx"},
			wantCmd: "go test -race ./internal && (cd web && bun test)",
		},
		{
			name:    "mixed repo reverse path order yields same deterministic command",
			files:   mixedFiles,
			paths:   []string{"web/src/a.tsx", "internal/a.go"},
			goPkgs:  []string{"./internal"},
			wantCmd: "go test -race ./internal && (cd web && bun test)",
		},
		{
			name:      "explicit TestCmd always wins in mixed repo",
			files:     mixedFiles,
			paths:     []string{"internal/a.go", "web/src/a.tsx"},
			goPkgs:    []string{"./internal"},
			explicit:  "make check-all",
			wantCmd:   "make check-all",
			forbidSub: "go test",
		},
	})
}

func TestResolveProjectTestCmdSubmodulesAndFallbacks(t *testing.T) {
	t.Parallel()
	runResolveTestCmdCases(t, []resolveTestCmdCase{
		{
			name:      "root bun repo runs bun test without cd",
			files:     []string{"bun.lock", "package.json", "src/a.tsx"},
			paths:     []string{"src/a.tsx"},
			wantCmd:   "bun test",
			forbidSub: "cd ",
		},
		{
			name:      "nested package manifest inside web wins over parent bun.lock",
			files:     []string{"go.mod", "web/bun.lock", "web/packages/ui/package.json", "web/packages/ui/src/btn.tsx"},
			paths:     []string{"web/packages/ui/src/btn.tsx"},
			wantCmd:   "cd web/packages/ui && npm test",
			forbidSub: "go test",
		},
		{
			name:      "two non-root submodules use subshells in deterministic order",
			files:     []string{"web/bun.lock", "web/src/a.tsx", "api/Cargo.toml", "api/src/lib.rs"},
			paths:     []string{"web/src/a.tsx", "api/src/lib.rs"},
			wantCmd:   "(cd api && cargo test) && (cd web && bun test)",
			forbidSub: "go test -race",
		},
		{
			name:    "nested go module rebases packages cleanly",
			files:   []string{"go.mod", "internal/a.go", "tools/go.mod", "tools/cmd/b.go"},
			paths:   []string{"internal/a.go", "tools/cmd/b.go"},
			goPkgs:  []string{"./internal", "./tools/cmd"},
			wantCmd: "go test -race ./internal && (cd tools && go test -race ./cmd)",
		},
		{
			name:      "readme only repo without markers does not fall back to go test",
			files:     []string{"README.md"},
			paths:     []string{"README.md"},
			wantCmd:   neutralTestCmdFallback,
			forbidSub: "go test",
		},
	})
}

func TestResolveProjectTestCmdSameDirMultipleManifests(t *testing.T) {
	t.Parallel()
	sharedDirFiles := []string{
		"web/go.mod",
		"web/main.go",
		"web/package.json",
		"web/bun.lock",
		"web/src/add.test.ts",
		"web/src/sub.js",
		"web/README.md",
	}

	runResolveTestCmdCases(t, []resolveTestCmdCase{
		{
			name:      "same dir go and bun with only ts selects bun without go",
			files:     sharedDirFiles,
			paths:     []string{"web/src/add.test.ts"},
			wantCmd:   "cd web && bun test",
			forbidSub: "go test",
		},
		{
			name:      "same dir go and bun with multiple js and ts deduplicates bun without go",
			files:     sharedDirFiles,
			paths:     []string{"web/src/add.test.ts", "web/src/sub.js", "web/package.json"},
			wantCmd:   "cd web && bun test",
			forbidSub: "go test",
		},
		{
			name:      "same dir go and bun with only go selects go without bun",
			files:     sharedDirFiles,
			paths:     []string{"web/main.go"},
			wantCmd:   "cd web && go test -race .",
			forbidSub: "bun test",
		},
		{
			name:    "same dir go and bun with both go and ts selects both deterministically",
			files:   sharedDirFiles,
			paths:   []string{"web/main.go", "web/src/add.test.ts"},
			wantCmd: "(cd web && go test -race .) && (cd web && bun test)",
		},
		{
			name:    "same dir go and bun reverse path order and duplicates stays deterministic",
			files:   sharedDirFiles,
			paths:   []string{"web/src/add.test.ts", "web/package.json", "web/main.go"},
			wantCmd: "(cd web && go test -race .) && (cd web && bun test)",
		},
		{
			name:    "same dir go.mod and ts selects full go module and bun",
			files:   sharedDirFiles,
			paths:   []string{"web/go.mod", "web/src/add.test.ts"},
			wantCmd: "(cd web && go test -race ./...) && (cd web && bun test)",
		},
		{
			name:    "same dir neutral file falls back to closest manifest",
			files:   sharedDirFiles,
			paths:   []string{"web/README.md"},
			wantCmd: "cd web && go test -race ./...",
		},
		{
			name:      "same dir go.mod and package.json without bun.lock selects npm for ts",
			files:     []string{"web/go.mod", "web/package.json", "web/src/add.test.ts"},
			paths:     []string{"web/src/add.test.ts"},
			wantCmd:   "cd web && npm test",
			forbidSub: "go test",
		},
	})
}

func TestResolveProjectTestCmdUnmatchedPathsMergedWithManifests(t *testing.T) {
	t.Parallel()
	mixedUnmatchedFiles := []string{
		"test_calc.py",
		"other_test.py",
		"README.md",
		"web/package.json",
		"web/bun.lock",
		"web/src/add.test.ts",
	}

	runResolveTestCmdCases(t, []resolveTestCmdCase{
		{
			name:    "python without manifest plus web bun selects both",
			files:   mixedUnmatchedFiles,
			paths:   []string{"test_calc.py", "web/src/add.test.ts"},
			wantCmd: "pytest && (cd web && bun test)",
		},
		{
			name:    "web bun plus python without manifest in reverse order selects both",
			files:   mixedUnmatchedFiles,
			paths:   []string{"web/src/add.test.ts", "test_calc.py"},
			wantCmd: "pytest && (cd web && bun test)",
		},
		{
			name:      "python without manifest plus web with go.mod and bun skips go",
			files:     append(append([]string(nil), mixedUnmatchedFiles...), "web/go.mod"),
			paths:     []string{"test_calc.py", "web/src/add.test.ts"},
			wantCmd:   "pytest && (cd web && bun test)",
			forbidSub: "go test",
		},
		{
			name:      "python without manifest under root go.mod selects pytest without go",
			files:     []string{"go.mod", "test_calc.py"},
			paths:     []string{"test_calc.py"},
			wantCmd:   "pytest",
			forbidSub: "go test",
		},
		{
			name:    "multiple unmatched languages merge deduplicated in deterministic order",
			files:   append(append([]string(nil), mixedUnmatchedFiles...), "scripts/lib.rs"),
			paths:   []string{"web/src/add.test.ts", "other_test.py", "test_calc.py", "scripts/lib.rs"},
			wantCmd: "cargo test && pytest && (cd web && bun test)",
		},
		{
			name:      "neutral unmatched readme alongside web bun keeps only bun",
			files:     mixedUnmatchedFiles,
			paths:     []string{"README.md", "web/src/add.test.ts"},
			wantCmd:   "cd web && bun test",
			forbidSub: "git diff",
		},
	})
}

func TestResolveProjectTestCmdNoWorktreeMultiLanguagePaths(t *testing.T) {
	t.Parallel()
	for _, paths := range [][]string{
		{"test_calc.py", "web/src/add.test.ts"},
		{"web/src/add.test.ts", "test_calc.py"},
	} {
		got := resolveProjectTestCmd(PromptInput{
			TaskKey:      "VRN-983",
			PartKey:      "R1",
			AllowedPaths: paths,
		})
		if got != "pytest && bun test" {
			t.Fatalf("resolveProjectTestCmd(%v) = %q, want %q", paths, got, "pytest && bun test")
		}
	}
}

func TestResolveProjectTestCmdGradleExactMatching(t *testing.T) {
	t.Parallel()
	sharedFiles := []string{
		"package.json",
		"bun.lock",
		"gradlew",
		"gradlew.bat",
		"build.gradle",
		"build.gradle.kts",
		"settings.gradle",
		"settings.gradle.kts",
		"gradle.properties",
		"gradle/wrapper/gradle-wrapper.properties",
		"gradle/wrapper/gradle-wrapper.jar",
		"scripts/custom.gradle",
		"scripts/custom.gradle.kts",
		"src/Foo.java",
		"src/Bar.kt",
		"parser.test.ts",
		"gradle-parser.test.ts",
		"gradle/parser.test.ts",
		"build.gradle.ts",
	}

	runResolveTestCmdCases(t, []resolveTestCmdCase{
		{
			name:      "ts file alongside gradlew selects bun",
			files:     sharedFiles,
			paths:     []string{"parser.test.ts"},
			wantCmd:   "bun test",
			forbidSub: "gradlew",
		},
		{
			name:      "ts file with gradle substring in filename selects bun",
			files:     sharedFiles,
			paths:     []string{"gradle-parser.test.ts"},
			wantCmd:   "bun test",
			forbidSub: "gradlew",
		},
		{
			name:      "ts file inside gradle directory selects bun",
			files:     sharedFiles,
			paths:     []string{"gradle/parser.test.ts"},
			wantCmd:   "bun test",
			forbidSub: "gradlew",
		},
		{
			name:      "ts file named build.gradle.ts selects bun",
			files:     sharedFiles,
			paths:     []string{"build.gradle.ts"},
			wantCmd:   "bun test",
			forbidSub: "gradlew",
		},
		{
			name:      "build.gradle selects gradlew",
			files:     sharedFiles,
			paths:     []string{"build.gradle"},
			wantCmd:   "./gradlew test",
			forbidSub: "bun test",
		},
		{
			name:      "build.gradle.kts selects gradlew",
			files:     sharedFiles,
			paths:     []string{"build.gradle.kts"},
			wantCmd:   "./gradlew test",
			forbidSub: "bun test",
		},
		{
			name:      "settings and properties and wrapper files select gradlew",
			files:     sharedFiles,
			paths:     []string{"settings.gradle", "settings.gradle.kts", "gradlew", "gradlew.bat", "gradle.properties", "gradle/wrapper/gradle-wrapper.properties", "gradle/wrapper/gradle-wrapper.jar"},
			wantCmd:   "./gradlew test",
			forbidSub: "bun test",
		},
		{
			name:      "custom gradle extension scripts select gradlew",
			files:     sharedFiles,
			paths:     []string{"scripts/custom.gradle", "scripts/custom.gradle.kts"},
			wantCmd:   "./gradlew test",
			forbidSub: "bun test",
		},
		{
			name:      "java and kotlin files select gradlew",
			files:     sharedFiles,
			paths:     []string{"src/Foo.java", "src/Bar.kt"},
			wantCmd:   "./gradlew test",
			forbidSub: "bun test",
		},
		{
			name:    "gradle ts file combined with java selects both runners",
			files:   sharedFiles,
			paths:   []string{"gradle/parser.test.ts", "src/Foo.java"},
			wantCmd: "./gradlew test && bun test",
		},
	})
}

func TestResolveProjectTestCmdNoWorktreeGradleExactMatching(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		path string
		want string
	}{
		{path: "gradle-parser.test.ts", want: "bun test"},
		{path: "gradle/parser.test.ts", want: "bun test"},
		{path: "build.gradle", want: "./gradlew test"},
		{path: "gradle/wrapper/gradle-wrapper.properties", want: "./gradlew test"},
		{path: "gradlew/", want: neutralTestCmdFallback},
	} {
		got := resolveProjectTestCmd(PromptInput{
			TaskKey:      "VRN-986",
			PartKey:      "R2",
			AllowedPaths: []string{tc.path},
		})
		if got != tc.want {
			t.Fatalf("resolveProjectTestCmd(no worktree, %q) = %q, want %q", tc.path, got, tc.want)
		}
	}
}

func TestFormatLocalVerifyChainCmdPreservesWorktreeRootForSubdirTestCmd(t *testing.T) {
	t.Parallel()
	got := formatLocalVerifyChainCmd("cd web && bun test", "main", "")
	want := "(cd web && bun test) && vrn agent arch check -reflexion -strict && vrn agent arch check -erosion -base main && vrn agent test-guard -worktree"
	if got != want {
		t.Fatalf("formatLocalVerifyChainCmd = %q, want %q", got, want)
	}
}

func TestPromptSubmitCommandFetchesLiveRevision(t *testing.T) {
	const stubs = `EV='[{"scenario":"check"}]'
vrn() {
  case "$1 $2 $3" in
    'agent next APP-101')
      printf '%s' "$PROMPT_TEST_NEXT"
      return "${PROMPT_TEST_NEXT_EXIT:-0}"
      ;;
    'agent submit APP-101')
      printf '%s\n' "$*"
      cat
      ;;
    *) return 1 ;;
  esac
}
jq() {
  [ "$*" = '-er .rev | select(type == "number" and . > 0)' ] || return 1
  case "$(cat)" in
    '{"rev":42}') printf '%s' '42' ;;
    *) return 1 ;;
  esac
}
git() { printf '%s' 'head-sha'; }
`
	for _, tc := range []struct {
		name    string
		next    string
		exit    string
		runID   int64
		wantRun string
		wantErr bool
	}{
		{name: "active run", next: `{"rev":42}`, runID: 123, wantRun: " -run 123"},
		{name: "no run", next: `{"rev":42}`},
		{name: "missing revision", next: `{}`, wantErr: true},
		{name: "invalid revision", next: `{"rev":0}`, wantErr: true},
		{name: "failed lookup", next: `{"rev":42}`, exit: "1", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			command := formatSubmitWithEvidenceCmd("APP-101", "R1", tc.runID, 2)
			command = strings.ReplaceAll(command, "<SUMMARY>", "'verified changes'")
			cmd := exec.Command("sh", "-c", stubs+command)
			cmd.Env = append(os.Environ(), "PROMPT_TEST_NEXT="+tc.next, "PROMPT_TEST_NEXT_EXIT="+tc.exit)
			out, err := cmd.CombinedOutput()
			if tc.wantErr {
				if err == nil || strings.Contains(string(out), "agent submit") {
					t.Fatalf("expected the revision lookup to stop submission, got %q with %v", out, err)
				}
				return
			}
			want := "agent submit APP-101 -rev 42 -part R1" + tc.wantRun + " -sha head-sha -evidence - -body verified changes\n" + `[{"scenario":"check"}]`
			if err != nil || string(out) != want {
				t.Fatalf("submit command output = %q with %v, want %q", out, err, want)
			}
		})
	}
}

func seedGoPkgWithTestFiles(t *testing.T, dir, pkgRel string, testCount int) {
	t.Helper()
	files := []string{"go.mod"}
	for i := range testCount {
		files = append(files, filepath.ToSlash(filepath.Join(pkgRel, "suite_"+string(rune('a'+i/26))+string(rune('a'+i%26))+"_test.go")))
	}
	seedPromptRepoFiles(t, dir, files)
}

func TestOptimizeHeavyGoCommands(t *testing.T) {
	t.Parallel()
	smallDir, heavyDir := t.TempDir(), t.TempDir()
	seedGoPkgWithTestFiles(t, smallDir, "pkg", 4)
	seedGoPkgWithTestFiles(t, heavyDir, "internal/desk", heavyGoPackageTestFileThreshold)
	astFile := filepath.Join(heavyDir, "internal/desk/api_plugins_test.go")
	if err := os.WriteFile(astFile, []byte("package desk\nimport \"testing\"\nfunc TestMain(m *testing.M) {}\nfunc TestPluginsAPIHealth(t *testing.T) {}\nfunc TestPluginsAPIACL(t *testing.T) {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, dir, explicit, wantLocal, wantEval string
		paths                                    []string
	}{
		{"small package unchanged", smallDir, "", "go test -race ./pkg", "go test -race ./pkg", []string{"pkg/feature.go", "pkg/feature_test.go"}},
		{"heavy isolated stem regex", heavyDir, "", "go vet ./internal/desk", "go vet ./internal/desk && go test -race -timeout 120s -run 'TestTelegramBridge' ./internal/desk", []string{"internal/desk/telegram_bridge.go", "internal/desk/telegram_bridge_test.go"}},
		{"heavy isolated AST test names", heavyDir, "", "go vet ./internal/desk", "go vet ./internal/desk && go test -race -timeout 120s -run 'TestAPIPlugins|TestPluginsAPIACL|TestPluginsAPIHealth' ./internal/desk", []string{"internal/desk/api_plugins.go", "internal/desk/api_plugins_test.go"}},
		{"heavy shared hub db.go", heavyDir, "", "go vet ./internal/desk", "go test -race -timeout 180s ./internal/desk", []string{"internal/desk/db.go", "internal/desk/db_test.go"}},
		{"heavy unmatched prod file", heavyDir, "", "go vet ./internal/desk", "go test -race -timeout 180s ./internal/desk", []string{"internal/desk/telegram_bridge.go"}},
		{"heavy repo-wide wildcard", heavyDir, "", "go vet ./...", "go test -race -timeout 180s ./...", nil},
		{"explicit TestCmd preserved", heavyDir, "go test -race -timeout 45s ./internal/desk", "go test -race -timeout 45s ./internal/desk", "go test -race -timeout 45s ./internal/desk", []string{"internal/desk/telegram_bridge.go", "internal/desk/telegram_bridge_test.go"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := PromptInput{TaskKey: "VRN-1280", PartKey: "R1", BaseRef: "main", WorktreePath: tc.dir, AllowedPaths: tc.paths, TestCmd: tc.explicit, RequiredChecks: []string{"verify heavy"}}
			gotLocal, gotEval := optimizeHeavyGoCommands(in, resolveProjectTestCmd(in))
			if gotLocal != tc.wantLocal || gotEval != tc.wantEval {
				t.Fatalf("optimizeHeavyGoCommands = (%q, %q), want (%q, %q)", gotLocal, gotEval, tc.wantLocal, tc.wantEval)
			}
			wantChain, wantEvalCmd := formatLocalVerifyChainCmd(tc.wantLocal, "main", tc.dir), formatEvaluateScenarioCmd("VRN-1280", "R1", in.RequiredChecks, tc.wantEval)
			dispatch, err := BuildDispatchPrompt(in)
			if err != nil {
				t.Fatalf("BuildDispatchPrompt: %v", err)
			}
			resume, err := BuildResumePrompt(ResumePromptInput{PromptInput: in, HasProviderSession: true})
			if err != nil {
				t.Fatalf("BuildResumePrompt: %v", err)
			}
			for _, rendered := range []string{dispatch, resume} {
				if !strings.Contains(rendered, wantChain) || !strings.Contains(rendered, wantEvalCmd) {
					t.Fatalf("prompt missing chain %q or eval %q:\n%s", wantChain, wantEvalCmd, rendered)
				}
			}
		})
	}
}

func TestFormatEvaluateScenarioCmd(t *testing.T) {
	t.Parallel()
	const cmd = "go test -race ./internal/coordinator"
	cases := []struct {
		name   string
		checks []string
		want   string
	}{
		{
			name: "empty required checks falls back to default single scenario",
			want: `EV=$(vrn agent evaluate -ref HEAD -timeout 5m -scenario 'VRN-1314 R2 verification' -cmd 'go test -race ./internal/coordinator' | jq -c '[.scenario_evidence]')`,
		},
		{
			name:   "single required check keeps scenario_evidence array format",
			checks: []string{cmd},
			want:   `EV=$(vrn agent evaluate -ref HEAD -timeout 5m -scenario 'go test -race ./internal/coordinator' -cmd 'go test -race ./internal/coordinator' | jq -c '[.scenario_evidence]')`,
		},
		{
			name:   "multiple required checks use single multi-scenario evaluate invocation",
			checks: []string{"Check A", "Check B", "Check C"},
			want:   `EV=$(vrn agent evaluate -ref HEAD -timeout 5m -scenario 'Check A' -scenario 'Check B' -scenario 'Check C' -cmd 'go test -race ./internal/coordinator' | jq -c '.evidence')`,
		},
		{
			name:   "duplicate scenarios are deduplicated before formatting",
			checks: []string{"Check A", "Check A"},
			want:   `EV=$(vrn agent evaluate -ref HEAD -timeout 5m -scenario 'Check A' -cmd 'go test -race ./internal/coordinator' | jq -c '[.scenario_evidence]')`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := formatEvaluateScenarioCmd("VRN-1314", "R2", tc.checks, cmd); got != tc.want {
				t.Fatalf("formatEvaluateScenarioCmd = %q, want %q", got, tc.want)
			}
		})
	}
}
