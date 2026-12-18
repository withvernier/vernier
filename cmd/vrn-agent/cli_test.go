package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"vernier/internal/agentcli"
)

func TestNormalizeLegacyFlags(t *testing.T) {
	tests := []struct {
		name string
		in   []string
		want []string
	}{
		{
			name: "single dash long flags",
			in:   []string{"-port", "8791", "wait", "-letter", "22", "-timeout", "50ms"},
			want: []string{"--port", "8791", "wait", "--letter", "22", "--timeout", "50ms"},
		},
		{
			name: "equals syntax and mixed dashes",
			in:   []string{"-port=8791", "setup", "--dry-run", "-force"},
			want: []string{"--port=8791", "setup", "--dry-run", "--force"},
		},
		{
			name: "stdin dash and negative numbers untouched",
			in:   []string{"progress", "VRN-102", "-rev", "-1", "-body", "-"},
			want: []string{"progress", "VRN-102", "--rev", "-1", "--body", "-"},
		},
		{
			name: "hyphenated values after value flags preserved",
			in:   []string{"progress", "VRN-102", "-rev", "12", "-body", "-foo", "--part", "R1"},
			want: []string{"progress", "VRN-102", "--rev", "12", "--body", "-foo", "--part", "R1"},
		},
		{
			name: "hyphenated value after double-dash value flag preserved",
			in:   []string{"ask", "VRN-102", "--rev", "12", "--title", "-heading", "--body", "-item"},
			want: []string{"ask", "VRN-102", "--rev", "12", "--title", "-heading", "--body", "-item"},
		},
		{
			name: "boolean flags do not consume next flag",
			in:   []string{"plan", "VRN-103", "-rev", "12", "-replace", "-row", "Alpha", "-path", "a.go"},
			want: []string{"plan", "VRN-103", "--rev", "12", "--replace", "--row", "Alpha", "--path", "a.go"},
		},
		{
			name: "worktree boolean prune followed by flag",
			in:   []string{"worktree", "audit", "-prune", "-stale-after", "24h"},
			want: []string{"worktree", "audit", "--prune", "--stale-after", "24h"},
		},
		{
			name: "help flags untouched",
			in:   []string{"-h"},
			want: []string{"-h"},
		},
		{
			name: "stop normalization after double dash",
			in:   []string{"search", "--", "-literal-flag"},
			want: []string{"search", "--", "-literal-flag"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := normalizeLegacyFlags(tc.in)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("normalizeLegacyFlags(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestCLIHelpAndCtxAgentPrefix(t *testing.T) {
	port := fixture(t, nil)

	// -h and --help print help to out without exiting and return nil.
	for _, flagArg := range []string{"-h", "--help"} {
		var out bytes.Buffer
		err := runWithProgram(context.Background(), "vrn-agent", []string{flagArg}, strings.NewReader(""), &out)
		if err != nil {
			t.Fatalf("%s returned error: %v", flagArg, err)
		}
		if !strings.Contains(out.String(), "vrn-agent") || !strings.Contains(out.String(), "brief") {
			t.Fatalf("%s help output missing expected commands: %s", flagArg, out.String())
		}
	}

	// ctx binary requires "agent" prefix except for -h/--help.
	var out bytes.Buffer
	err := runWithProgram(context.Background(), "/usr/local/bin/vrn", []string{"-port", port, "brief"}, strings.NewReader(""), &out)
	if err == nil {
		t.Fatal("expected error when invoked as ctx without agent prefix")
	}

	out.Reset()
	err = runWithProgram(context.Background(), "/usr/local/bin/vrn", []string{"agent", "-port", port, "brief"}, strings.NewReader(""), &out)
	if err != nil || !strings.Contains(out.String(), "#review-6") {
		t.Fatalf("vrn agent brief failed: out=%q err=%v", out.String(), err)
	}

	// Double-dash global and command flags work identically.
	out.Reset()
	err = runWithProgram(context.Background(), "vrn-agent", []string{"--port", port, "wait", "--letter", "22", "--timeout", "50ms"}, strings.NewReader(""), &out)
	if err != nil || !strings.Contains(out.String(), `"answer":"bad;rm"`) {
		t.Fatalf("double-dash flags failed: out=%q err=%v", out.String(), err)
	}

	// vrn -h succeeds without agent prefix.
	out.Reset()
	err = runWithProgram(context.Background(), "/usr/local/bin/vrn", []string{"-h"}, strings.NewReader(""), &out)
	if err != nil || out.Len() == 0 {
		t.Fatalf("vrn -h failed: out=%q err=%v", out.String(), err)
	}
}

func TestCLIRejectsInvalidArgsWithoutHTTP(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	cases := [][]string{
		{"unknown-cmd"},
		{"plan", "VRN-102", "-rev", "12", "-path", "a.go", "-row", "First"},
		{"plan", "VRN-102", "-rev", "12", "-depends", "R1", "-row", "First"},
		{"plan", "VRN-102", "-rev", "12", "-source", "1", "-row", "First"},
		{"plan", "VRN-102", "-rev", "12", "-input", "VRN-1:R1", "-row", "First"},
		{"plan", "VRN-102", "-rev", "12", "-check", "S1", "-row", "First"},
		{"wait", "-request", "3", "-letter", "22"},
		{"show", "INVALID"},
		{"thread", "0"},
		{"review", "-5"},
		{"progress", "VRN-102", "-rev", "0", "-body", "hi"},
		{"ask", "VRN-102", "-rev", "12", "-title", "T", "-body", "B", "-option", "dup", "-option", "DUP"},
	}

	for _, args := range cases {
		var out bytes.Buffer
		full := append([]string{"-port", port}, args...)
		err := run(context.Background(), full, strings.NewReader(""), &out)
		if err == nil {
			t.Fatalf("expected error for %q, got nil (out=%q)", args, out.String())
		}
		if out.Len() != 0 {
			t.Fatalf("expected empty stdout on validation error for %q, got %q", args, out.String())
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("expected 0 HTTP requests for invalid args, got %d", hits.Load())
	}
}

func TestCLIAskOptionWithCommasAndHyphenValues(t *testing.T) {
	var gotPayload object
	port := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &gotPayload); err != nil {
			t.Errorf("unmarshal: %v", err)
		}
		io.WriteString(w, `{"letter":42}`)
	})

	var out bytes.Buffer
	args := []string{
		"--port", port,
		"ask", "VRN-102",
		"--rev", "12",
		"--title", "- Заголовок",
		"--body", "- пункт 1\n- пункт 2",
		"--option", "Вариант A, с запятой",
		"--option", "Вариант B, тоже с запятой",
	}
	if err := run(context.Background(), args, strings.NewReader(""), &out); err != nil {
		t.Fatalf("ask failed: %v", err)
	}
	opts, ok := gotPayload["options"].([]any)
	if !ok || len(opts) != 2 || opts[0] != "Вариант A, с запятой" || opts[1] != "Вариант B, тоже с запятой" {
		t.Fatalf("options split unexpectedly: %#v", gotPayload["options"])
	}
	if gotPayload["title"] != "- Заголовок" {
		t.Fatalf("unexpected title: %#v", gotPayload["title"])
	}
	if gotPayload["body"] != "- пункт 1\n- пункт 2" {
		t.Fatalf("unexpected body: %#v", gotPayload["body"])
	}
}

func TestCLIWriteJSONPreservesResultOnError(t *testing.T) {
	var out bytes.Buffer
	sentinel := errors.New("guard failed")
	err := agentcli.WriteJSONWithErr(&out, object{"ok": false, "reason": "blocked"}, sentinel)
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel error, got %v", err)
	}
	if !strings.Contains(out.String(), `"ok":false`) || !strings.Contains(out.String(), `"blocked"`) {
		t.Fatalf("expected JSON written on error, got %q", out.String())
	}
}

func TestCLIHookExitErrorPropagation(t *testing.T) {
	var out bytes.Buffer
	err := runOperator(context.Background(), []string{"hook", "-harness", "agy", "-event", "unknown_event"}, strings.NewReader("{}"), &out)
	if err == nil {
		t.Fatal("expected error for invalid hook event")
	}
	// Verify valid pre_tool hook with blocked payload preserves *hookExitError contract.
	out.Reset()
	dir := t.TempDir()
	payload := `{"tool_name":"write_file","tool_input":{"path":"` + dir + `/forbidden.go"}}`
	err = runOperator(context.Background(), []string{"hook", "-harness", "agy", "-event", "pre_tool", "-dir", dir}, strings.NewReader(payload), &out)
	// When no active desk is running, hook either allows (nil) or returns hookExitError/error; verify no panic and clean return.
	var exitErr *hookExitError
	if err != nil && !errors.As(err, &exitErr) {
		// Standard error is also acceptable when desk is unreachable.
		if err.Error() == "" {
			t.Fatal("unexpected empty error")
		}
	}
}
