package onboarding

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const testPrePushStdinRefs = "refs/heads/main 1111111111111111111111111111111111111111 refs/heads/main 0000000000000000000000000000000000000000\n" +
	"refs/heads/feat/vrn-993 2222222222222222222222222222222222222222 refs/heads/feat/vrn-993 3333333333333333333333333333333333333333\n"

func writeFakeVrnBinary(t *testing.T, dir string) {
	t.Helper()
	script := "#!/bin/sh\nprintf '%s' \"$*\" > \"$OUT_VRN_ARGS\"\ncat > \"$OUT_VRN\"\n"
	if err := os.WriteFile(filepath.Join(dir, "vrn"), []byte(script), 0o755); err != nil {
		t.Fatalf("write fake vrn: %v", err)
	}
}

func runPrePushHookWithFakeVrn(t *testing.T, hookPath, stdin string) (foreignOut, vrnOut, vrnArgs string) {
	t.Helper()
	binDir := t.TempDir()
	writeFakeVrnBinary(t, binDir)
	tmpDir := t.TempDir()
	outDir := t.TempDir()
	foreignPath := filepath.Join(outDir, "foreign.txt")
	vrnPath := filepath.Join(outDir, "vrn.txt")
	argsPath := filepath.Join(outDir, "args.txt")

	cmd := exec.Command("/bin/sh", hookPath)
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Env = []string{
		"PATH=" + binDir + ":" + os.Getenv("PATH"),
		"TMPDIR=" + tmpDir,
		"OUT_FOREIGN=" + foreignPath,
		"OUT_VRN=" + vrnPath,
		"OUT_VRN_ARGS=" + argsPath,
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("run %s failed: %v\noutput:\n%s", hookPath, err, string(out))
	}

	if entries, err := os.ReadDir(tmpDir); err != nil {
		t.Fatalf("read TMPDIR: %v", err)
	} else if len(entries) != 0 {
		t.Fatalf("expected TMPDIR to be cleaned up, found %d leftover entries", len(entries))
	}

	if raw, err := os.ReadFile(foreignPath); err == nil {
		foreignOut = string(raw)
	}
	rawVrn, err := os.ReadFile(vrnPath)
	if err != nil {
		t.Fatalf("read vrn output: %v", err)
	}
	rawArgs, err := os.ReadFile(argsPath)
	if err != nil {
		t.Fatalf("read vrn args: %v", err)
	}
	return foreignOut, string(rawVrn), string(rawArgs)
}

func TestPrePushHookPreservesStdinForForeignAndManagedHooks(t *testing.T) {
	hooksDir := t.TempDir()
	hookPath := filepath.Join(hooksDir, "pre-push")
	initial := "#!/bin/sh\ncat > \"$OUT_FOREIGN\"\n"
	if err := os.WriteFile(hookPath, []byte(initial), 0o755); err != nil {
		t.Fatalf("write initial hook: %v", err)
	}

	act1, err := planOrMergeOnboardingGitHook(hooksDir, "pre-push", "pre_push", false)
	if err != nil {
		t.Fatalf("first merge: %v", err)
	}
	if act1.Action != "merge" {
		t.Fatalf("expected Action=merge, got %q", act1.Action)
	}

	act2, err := planOrMergeOnboardingGitHook(hooksDir, "pre-push", "pre_push", false)
	if err != nil {
		t.Fatalf("second merge: %v", err)
	}
	if act2.Action != "unchanged" {
		t.Fatalf("expected Action=unchanged on repeat, got %q", act2.Action)
	}

	raw, err := os.ReadFile(hookPath)
	if err != nil {
		t.Fatalf("read merged hook: %v", err)
	}
	content := string(raw)
	if !strings.HasPrefix(content, "#!/bin/sh\n"+onboardingPrePushStdinBegin+"\n") {
		t.Fatalf("expected stdin preamble right after shebang, got:\n%s", content)
	}

	foreignOut, vrnOut, vrnArgs := runPrePushHookWithFakeVrn(t, hookPath, testPrePushStdinRefs)
	if foreignOut != testPrePushStdinRefs {
		t.Fatalf("foreign hook stdin mismatch:\ngot:  %q\nwant: %q", foreignOut, testPrePushStdinRefs)
	}
	if vrnOut != testPrePushStdinRefs {
		t.Fatalf("vrn hook stdin mismatch:\ngot:  %q\nwant: %q", vrnOut, testPrePushStdinRefs)
	}
	if vrnArgs != "hook --harness git --event pre_push" {
		t.Fatalf("unexpected vrn args: %q", vrnArgs)
	}
}

func TestPrePushHookUpgradesLegacyManagedBlockWithForeignCode(t *testing.T) {
	hooksDir := t.TempDir()
	hookPath := filepath.Join(hooksDir, "pre-push")
	legacy := "#!/bin/sh\n" +
		"cat > \"$OUT_FOREIGN\"\n\n" +
		onboardingGitHookBegin + "\n" +
		"if command -v vrn >/dev/null 2>&1; then\n" +
		"  vrn hook --harness git --event pre_push || exit $?\n" +
		"elif [ -x ./bin/vrn ]; then\n" +
		"  ./bin/vrn hook --harness git --event pre_push || exit $?\n" +
		"fi\n" +
		onboardingGitHookEnd + "\n"
	if err := os.WriteFile(hookPath, []byte(legacy), 0o755); err != nil {
		t.Fatalf("write legacy hook: %v", err)
	}

	act1, err := planOrMergeOnboardingGitHook(hooksDir, "pre-push", "pre_push", false)
	if err != nil {
		t.Fatalf("upgrade merge: %v", err)
	}
	if act1.Action != "merge" {
		t.Fatalf("expected Action=merge on upgrade, got %q", act1.Action)
	}

	act2, err := planOrMergeOnboardingGitHook(hooksDir, "pre-push", "pre_push", false)
	if err != nil {
		t.Fatalf("repeat after upgrade: %v", err)
	}
	if act2.Action != "unchanged" {
		t.Fatalf("expected Action=unchanged after upgrade, got %q", act2.Action)
	}

	raw, err := os.ReadFile(hookPath)
	if err != nil {
		t.Fatalf("read upgraded hook: %v", err)
	}
	content := string(raw)
	if strings.Count(content, onboardingPrePushStdinBegin) != 1 || strings.Count(content, onboardingGitHookBegin) != 1 {
		t.Fatalf("expected exactly one preamble and one managed block, got:\n%s", content)
	}

	foreignOut, vrnOut, _ := runPrePushHookWithFakeVrn(t, hookPath, testPrePushStdinRefs)
	if foreignOut != testPrePushStdinRefs || vrnOut != testPrePushStdinRefs {
		t.Fatalf("stdin mismatch after upgrade: foreign=%q vrn=%q", foreignOut, vrnOut)
	}
}

func TestPrePushHookCleanAndEdgeCases(t *testing.T) {
	t.Run("new pre-push has no preamble and passes stdin to vrn", func(t *testing.T) {
		hooksDir := t.TempDir()
		act1, err := planOrMergeOnboardingGitHook(hooksDir, "pre-push", "pre_push", false)
		if err != nil || act1.Action != "create" {
			t.Fatalf("create pre-push: act=%+v err=%v", act1, err)
		}
		act2, err := planOrMergeOnboardingGitHook(hooksDir, "pre-push", "pre_push", false)
		if err != nil || act2.Action != "unchanged" {
			t.Fatalf("repeat new pre-push: act=%+v err=%v", act2, err)
		}
		hookPath := filepath.Join(hooksDir, "pre-push")
		raw, err := os.ReadFile(hookPath)
		if err != nil {
			t.Fatalf("read new pre-push: %v", err)
		}
		if strings.Contains(string(raw), onboardingPrePushStdinBegin) {
			t.Fatalf("new pre-push must not contain stdin preamble:\n%s", string(raw))
		}
		_, vrnOut, vrnArgs := runPrePushHookWithFakeVrn(t, hookPath, testPrePushStdinRefs)
		if vrnOut != testPrePushStdinRefs || vrnArgs != "hook --harness git --event pre_push" {
			t.Fatalf("clean pre-push mismatch: out=%q args=%q", vrnOut, vrnArgs)
		}
	})

	t.Run("existing pre-push with comments and managed block only gets no preamble", func(t *testing.T) {
		hooksDir := t.TempDir()
		hookPath := filepath.Join(hooksDir, "pre-push")
		onlyManaged := "#!/bin/sh\n# local comment only\n" + onboardingGitHookBegin + "\nvrn hook --harness git --event pre_push\n" + onboardingGitHookEnd + "\n"
		if err := os.WriteFile(hookPath, []byte(onlyManaged), 0o755); err != nil {
			t.Fatalf("write hook: %v", err)
		}
		act, err := planOrMergeOnboardingGitHook(hooksDir, "pre-push", "pre_push", false)
		if err != nil || act.Action != "merge" {
			t.Fatalf("merge: act=%+v err=%v", act, err)
		}
		raw, err := os.ReadFile(hookPath)
		if err != nil {
			t.Fatalf("read hook: %v", err)
		}
		if strings.Contains(string(raw), onboardingPrePushStdinBegin) {
			t.Fatalf("managed-only pre-push must not contain stdin preamble:\n%s", string(raw))
		}
	})

	t.Run("pre-commit with foreign code never gets pre-push preamble", func(t *testing.T) {
		hooksDir := t.TempDir()
		hookPath := filepath.Join(hooksDir, "pre-commit")
		if err := os.WriteFile(hookPath, []byte("#!/bin/sh\necho foreign\n"), 0o755); err != nil {
			t.Fatalf("write pre-commit: %v", err)
		}
		act, err := planOrMergeOnboardingGitHook(hooksDir, "pre-commit", "pre_commit", false)
		if err != nil || act.Action != "merge" {
			t.Fatalf("merge pre-commit: act=%+v err=%v", act, err)
		}
		raw, err := os.ReadFile(hookPath)
		if err != nil {
			t.Fatalf("read pre-commit: %v", err)
		}
		if strings.Contains(string(raw), onboardingPrePushStdinBegin) {
			t.Fatalf("pre-commit must not contain stdin preamble:\n%s", string(raw))
		}
	})
}

func TestPrePushHookShebangHandling(t *testing.T) {
	t.Run("non-POSIX shebang gets no preamble", func(t *testing.T) {
		hooksDir := t.TempDir()
		hookPath := filepath.Join(hooksDir, "pre-push")
		if err := os.WriteFile(hookPath, []byte("#!/usr/bin/env python3\nprint('hi')\n"), 0o755); err != nil {
			t.Fatalf("write python hook: %v", err)
		}
		if _, err := planOrMergeOnboardingGitHook(hooksDir, "pre-push", "pre_push", false); err != nil {
			t.Fatalf("merge python hook: %v", err)
		}
		raw, err := os.ReadFile(hookPath)
		if err != nil {
			t.Fatalf("read python hook: %v", err)
		}
		if strings.Contains(string(raw), onboardingPrePushStdinBegin) {
			t.Fatalf("non-POSIX hook must not contain stdin preamble:\n%s", string(raw))
		}
	})

	t.Run("env bash shebang inserts preamble after shebang", func(t *testing.T) {
		hooksDir := t.TempDir()
		hookPath := filepath.Join(hooksDir, "pre-push")
		if err := os.WriteFile(hookPath, []byte("#!/usr/bin/env bash\ncat > \"$OUT_FOREIGN\"\n"), 0o755); err != nil {
			t.Fatalf("write bash hook: %v", err)
		}
		act1, err := planOrMergeOnboardingGitHook(hooksDir, "pre-push", "pre_push", false)
		if err != nil || act1.Action != "merge" {
			t.Fatalf("first merge: act=%+v err=%v", act1, err)
		}
		act2, err := planOrMergeOnboardingGitHook(hooksDir, "pre-push", "pre_push", false)
		if err != nil || act2.Action != "unchanged" {
			t.Fatalf("second merge: act=%+v err=%v", act2, err)
		}
		raw, err := os.ReadFile(hookPath)
		if err != nil {
			t.Fatalf("read bash hook: %v", err)
		}
		if !strings.HasPrefix(string(raw), "#!/usr/bin/env bash\n"+onboardingPrePushStdinBegin+"\n") {
			t.Fatalf("expected preamble after env bash shebang, got:\n%s", string(raw))
		}
	})

	t.Run("no shebang inserts preamble at start and stays idempotent", func(t *testing.T) {
		hooksDir := t.TempDir()
		hookPath := filepath.Join(hooksDir, "pre-push")
		if err := os.WriteFile(hookPath, []byte("cat > \"$OUT_FOREIGN\"\n"), 0o755); err != nil {
			t.Fatalf("write shebangless hook: %v", err)
		}
		act1, err := planOrMergeOnboardingGitHook(hooksDir, "pre-push", "pre_push", false)
		if err != nil || act1.Action != "merge" {
			t.Fatalf("first merge: act=%+v err=%v", act1, err)
		}
		act2, err := planOrMergeOnboardingGitHook(hooksDir, "pre-push", "pre_push", false)
		if err != nil || act2.Action != "unchanged" {
			t.Fatalf("second merge: act=%+v err=%v", act2, err)
		}
		raw, err := os.ReadFile(hookPath)
		if err != nil {
			t.Fatalf("read shebangless hook: %v", err)
		}
		if !strings.HasPrefix(string(raw), onboardingPrePushStdinBegin+"\n") {
			t.Fatalf("expected preamble at file start, got:\n%s", string(raw))
		}
		foreignOut, vrnOut, _ := runPrePushHookWithFakeVrn(t, hookPath, testPrePushStdinRefs)
		if foreignOut != testPrePushStdinRefs || vrnOut != testPrePushStdinRefs {
			t.Fatalf("shebangless stdin mismatch: foreign=%q vrn=%q", foreignOut, vrnOut)
		}
	})
}
