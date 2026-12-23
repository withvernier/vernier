package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/coordinator"
)

const privateMarker = "loopmine-private-fixture"

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "--test-loopmine-cli" {
		os.Args = slices.Delete(os.Args, 1, 2)
		main()
		return
	}
	os.Exit(m.Run())
}

func TestCLIMinesLocalRunsOffline(t *testing.T) {
	dir := t.TempDir()
	provider := `{"type":"error","message":"` + privateMarker + `"}
{"type":"item.completed","item":{"id":"failed","type":"command_execution","command":"false","exit_code":1}}
`
	episode := `{"schema_version":1,"coverage":"full","turning_points":[
		{"step":1,"kind":"hook_deny","code":"path_outside_scope","repeat":2,"summary":"` + privateMarker + `"},
		{"step":2,"kind":"test_fail","failure":{"failure_kind":"assertion"}}
	]}`
	fixtures := []struct {
		name, format, contents string
	}{
		{"run a.jsonl", "provider_jsonl", provider},
		{"run=b.jsonl", "provider_jsonl", provider + "{broken " + privateMarker + "\n"},
		{"trace-a.json", "episode_trace", episode},
		{"trace-b.json", "episode_trace", strings.Replace(episode, `"coverage":"full"`, `"coverage":"full","truncated":true`, 1)},
	}
	var args []string
	for _, file := range fixtures {
		writeFixture(t, dir, file.name, file.contents)
		args = append(args, file.format+"="+file.name)
	}
	info := make(map[string]os.FileInfo, len(fixtures))
	for _, file := range fixtures {
		stat, err := os.Stat(filepath.Join(dir, file.name))
		if err != nil {
			t.Fatal(err)
		}
		info[file.name] = stat
	}

	first := runSuccess(t, dir, args)
	if bytes.Contains(first, []byte(privateMarker)) {
		t.Fatal("report exposed private fixture data")
	}
	var report coordinator.LoopMiningReport
	if err := json.Unmarshal(first, &report); err != nil {
		t.Fatal(err)
	}
	coverage := coordinator.LoopMiningCoverage{ProviderLogs: 1, PartialProviderLogs: 1, FullEpisodes: 1, TruncatedEpisodes: 1}
	evidence := coordinator.LoopMiningEvidence{ToolCalls: 2, ProviderErrors: 2, TurningPoints: 4, MalformedLines: 1}
	if report.SchemaVersion != 1 || report.Runs != len(fixtures) || report.Coverage != coverage || report.Evidence != evidence {
		t.Fatalf("unexpected report header: %+v", report)
	}
	var signatures []string
	for _, candidate := range report.Candidates {
		var kinds []string
		for _, step := range candidate.Signature {
			kinds = append(kinds, step.Kind)
		}
		signatures = append(signatures, strings.Join(kinds, "/"))
	}
	if want := []string{"hook_deny", "provider_error", "provider_error/tool", "test_fail", "tool"}; !slices.Equal(signatures, want) ||
		report.Candidates[0].Support != 2 || report.Candidates[0].Occurrences != 4 {
		t.Fatalf("unexpected candidates: %+v", report.Candidates)
	}
	if got := runSuccess(t, dir, args); !bytes.Equal(got, first) {
		t.Fatal("replaying the same files changed the report")
	}
	slices.Reverse(args)
	if got := runSuccess(t, dir, args); !bytes.Equal(got, first) {
		t.Fatal("reordering input files changed the report")
	}

	for _, file := range fixtures {
		path := filepath.Join(dir, file.name)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		stat, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		before := info[file.name]
		if string(data) != file.contents || !os.SameFile(stat, before) || !stat.ModTime().Equal(before.ModTime()) {
			t.Errorf("input %q changed", file.name)
		}
	}
}

func TestCLIErrorsDoNotExposeLogs(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, dir, "bad.json", `{"schema_version":1,"summary":"`+privateMarker)
	for _, tt := range []struct {
		name string
		arg  string
		want []string
	}{
		{"unsupported format", "csv=bad.json", []string{"input 1", "unsupported format", "provider_jsonl=FILE", "episode_trace=FILE"}},
		{"missing file", "provider_jsonl=missing.jsonl", []string{"open input", "missing.jsonl"}},
		{"directory", "provider_jsonl=.", []string{"open input", "expected a regular file"}},
		{"invalid trace", "episode_trace=bad.json", []string{"bad.json", "invalid episode trace JSON"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stdout, stderr, err := runCLI(t, dir, []string{tt.arg})
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 1 {
				t.Fatalf("wanted exit code 1, got %v", err)
			}
			if len(stdout) != 0 || strings.Contains(stderr, privateMarker) {
				t.Fatal("failed run emitted a report or exposed private fixture data")
			}
			for _, want := range tt.want {
				if !strings.Contains(stderr, want) {
					t.Errorf("stderr = %q, want %q", stderr, want)
				}
			}
		})
	}
}

func writeFixture(t *testing.T, dir, name, contents string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0o400); err != nil {
		t.Fatal(err)
	}
}

func runSuccess(t *testing.T, dir string, args []string) []byte {
	t.Helper()
	stdout, stderr, err := runCLI(t, dir, args)
	if err != nil || stderr != "" {
		t.Fatalf("CLI failed: %v, stderr = %q", err, stderr)
	}
	return stdout
}

func runCLI(t *testing.T, dir string, args []string) ([]byte, string, error) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), exe, append([]string{"--test-loopmine-cli"}, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "USERPROFILE=" + dir, "XDG_CONFIG_HOME=" + dir, "GORACE=atexit_sleep_ms=0"}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.Output()
	return stdout, stderr.String(), err
}
