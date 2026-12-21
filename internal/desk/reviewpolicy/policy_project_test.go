package reviewpolicy

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"vernier/internal/desk/riskpath"
)

func TestPolicyProjectTaskPrefixParsing(t *testing.T) {
	t.Parallel()

	t.Run("missing project section defaults to VRN", func(t *testing.T) {
		pol, err := ParsePolicyYAML([]byte("version: 1\nprofile: standard\n"))
		if err != nil {
			t.Fatalf("ParsePolicyYAML: %v", err)
		}
		if pol.Project.TaskPrefix != riskpath.DefaultTaskPrefix || pol.EffectiveTaskPrefix() != "VRN" {
			t.Fatalf("got project=%+v effective=%q, want VRN", pol.Project, pol.EffectiveTaskPrefix())
		}
	})

	t.Run("empty project or empty task_prefix defaults to VRN", func(t *testing.T) {
		for _, raw := range []string{
			"version: 1\nproject: {}\n",
			"version: 1\nproject:\n  task_prefix: \"\"\n",
			"version: 1\nproject:\n  task_prefix: \"   \"\n",
		} {
			pol, err := ParsePolicyYAML([]byte(raw))
			if err != nil {
				t.Fatalf("ParsePolicyYAML(%q): %v", raw, err)
			}
			if pol.Project.TaskPrefix != "VRN" {
				t.Fatalf("ParsePolicyYAML(%q) task_prefix = %q, want VRN", raw, pol.Project.TaskPrefix)
			}
		}
	})

	t.Run("valid task_prefix is normalized to uppercase", func(t *testing.T) {
		for raw, want := range map[string]string{
			"RINT":       "RINT",
			"rint":       "RINT",
			"  proj2  ":  "PROJ2",
			"AB":         "AB",
			"a123456789": "A123456789",
		} {
			yamlDoc := []byte("version: 1\nproject:\n  task_prefix: \"" + raw + "\"\n")
			pol, err := ParsePolicyYAML(yamlDoc)
			if err != nil {
				t.Fatalf("ParsePolicyYAML(%q): %v", raw, err)
			}
			if pol.Project.TaskPrefix != want || pol.EffectiveTaskPrefix() != want {
				t.Fatalf("ParsePolicyYAML(%q) = %q, want %q", raw, pol.Project.TaskPrefix, want)
			}
		}
	})

	t.Run("invalid task_prefix fails closed", func(t *testing.T) {
		for _, bad := range []string{"bad-prefix", "A", "1ABC", "ABCDEFGHIJK", "ПРЖ", "VRN;DROP"} {
			yamlDoc := []byte("version: 1\nproject:\n  task_prefix: \"" + bad + "\"\n")
			if _, err := ParsePolicyYAML(yamlDoc); err == nil {
				t.Fatalf("ParsePolicyYAML(%q) expected error, got nil", bad)
			}
		}
	})

	t.Run("unknown field in project section rejected by KnownFields", func(t *testing.T) {
		yamlDoc := []byte("version: 1\nproject:\n  task_prefix: RINT\n  unknown_key: true\n")
		if _, err := ParsePolicyYAML(yamlDoc); err == nil {
			t.Fatal("ParsePolicyYAML expected unknown field error, got nil")
		}
	})
}

func TestLoadTaskPrefix(t *testing.T) {
	t.Parallel()

	t.Run("empty repo root returns default", func(t *testing.T) {
		got, err := LoadTaskPrefix("   ")
		if err != nil {
			t.Fatalf("LoadTaskPrefix(empty): %v", err)
		}
		if got != "VRN" {
			t.Fatalf("LoadTaskPrefix(empty) = %q, want VRN", got)
		}
	})

	t.Run("repo without policy file returns default", func(t *testing.T) {
		dir := t.TempDir()
		got, err := LoadTaskPrefix(dir)
		if err != nil {
			t.Fatalf("LoadTaskPrefix(no file): %v", err)
		}
		if got != "VRN" {
			t.Fatalf("LoadTaskPrefix(no file) = %q, want VRN", got)
		}
	})

	t.Run("repo with valid project.task_prefix returns normalized prefix", func(t *testing.T) {
		dir := t.TempDir()
		writePolicyFile(t, dir, "version: 1\nproject:\n  task_prefix: rint\n")
		got, err := LoadTaskPrefix(dir)
		if err != nil {
			t.Fatalf("LoadTaskPrefix(valid): %v", err)
		}
		if got != "RINT" {
			t.Fatalf("LoadTaskPrefix(valid) = %q, want RINT", got)
		}
	})

	t.Run("repo with policy without project returns default", func(t *testing.T) {
		dir := t.TempDir()
		writePolicyFile(t, dir, "version: 1\nprofile: strict\n")
		got, err := LoadTaskPrefix(dir)
		if err != nil {
			t.Fatalf("LoadTaskPrefix(no project): %v", err)
		}
		if got != "VRN" {
			t.Fatalf("LoadTaskPrefix(no project) = %q, want VRN", got)
		}
	})

	t.Run("repo with invalid task_prefix returns error and LoadRepoPolicy fails closed", func(t *testing.T) {
		dir := t.TempDir()
		writePolicyFile(t, dir, "version: 1\nproject:\n  task_prefix: bad-prefix\n")
		if _, err := LoadTaskPrefix(dir); err == nil {
			t.Fatal("LoadTaskPrefix(invalid) expected error, got nil")
		}
		pol := LoadRepoPolicy(dir)
		if !pol.Invalid || pol.Profile != FailClosedPolicyProfile || pol.Project.TaskPrefix != "VRN" {
			t.Fatalf("LoadRepoPolicy(invalid) = %+v, want fail-closed policy", pol)
		}
	})
}

func TestTaskKeyRegexp(t *testing.T) {
	t.Parallel()

	reDefault := TaskKeyRegexp("")
	reVRN := TaskKeyRegexp("vrn")
	reFallback := TaskKeyRegexp("bad-prefix")
	if reDefault != reVRN || reDefault != reFallback {
		t.Fatal("TaskKeyRegexp must cache and reuse compiled regexp by normalized prefix")
	}

	if got := reDefault.FindStringSubmatch("fix VRN-910 and VRN-42"); len(got) != 2 || got[0] != "VRN-910" || got[1] != "910" {
		t.Fatalf("unexpected match for VRN: %v", got)
	}
	for _, nonMatch := range []string{"VRN-0", "VRN-01", "AVRN-1", "VRN-1A", "RINT-910", "vrn-910"} {
		if reDefault.MatchString(nonMatch) {
			t.Errorf("TaskKeyRegexp(VRN) unexpectedly matched %q", nonMatch)
		}
	}

	reRINT := TaskKeyRegexp(" rint ")
	if reRINT == reDefault {
		t.Fatal("distinct prefixes must not share regexp instance")
	}
	if got := reRINT.FindStringSubmatch("Task RINT-168 ready"); len(got) != 2 || got[0] != "RINT-168" || got[1] != "168" {
		t.Fatalf("unexpected match for RINT: %v", got)
	}
	if reRINT.MatchString("VRN-168") {
		t.Fatal("TaskKeyRegexp(RINT) must not match VRN-168")
	}

	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got := TaskKeyRegexp("PROJ2"); !got.MatchString("PROJ2-7") {
				t.Errorf("concurrent TaskKeyRegexp(PROJ2) failed to match")
			}
		}()
	}
	wg.Wait()
}

func writePolicyFile(t *testing.T, repoRoot, content string) {
	t.Helper()
	dir := filepath.Join(repoRoot, ".vernier")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "policy.yaml"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
