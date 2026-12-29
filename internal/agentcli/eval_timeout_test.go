package agentcli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"vernier/internal/agentcli/codecheck"
	"vernier/internal/agentcli/deskclient"
	"vernier/internal/eval"
)

func TestEvaluateCmdTimeoutDefaultAndExplicit(t *testing.T) {
	cases := []struct {
		name         string
		args         []string
		wantTimeout  time.Duration
		wantExplicit bool
	}{
		{
			name:         "default timeout is 5m when omitted",
			args:         []string{"-ref", "HEAD", "-cmd", "true"},
			wantTimeout:  5 * time.Minute,
			wantExplicit: false,
		},
		{
			name:         "explicit shorter timeout overrides default",
			args:         []string{"-ref", "HEAD", "-timeout", "2m", "-cmd", "true"},
			wantTimeout:  2 * time.Minute,
			wantExplicit: true,
		},
		{
			name:         "explicit timeout with double dash equals",
			args:         []string{"--ref", "HEAD", "--timeout=45s", "-cmd", "true"},
			wantTimeout:  45 * time.Second,
			wantExplicit: true,
		},
		{
			name:         "explicit 5m marks timeout explicit",
			args:         []string{"-ref", "HEAD", "-timeout", "5m", "-cmd", "go test -timeout 10m ./..."},
			wantTimeout:  5 * time.Minute,
			wantExplicit: true,
		},
		{
			name:         "explicit longer timeout overrides default",
			args:         []string{"-ref", "HEAD", "-timeout", "12m", "-cmd", "true"},
			wantTimeout:  12 * time.Minute,
			wantExplicit: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var cmd EvaluateCmd
			if _, err := parseSubcmdKong(&cmd, tc.args); err != nil {
				t.Fatalf("parseSubcmdKong(%v) failed: %v", tc.args, err)
			}
			opts := cmd.toOpts()
			if opts.Timeout != tc.wantTimeout {
				t.Fatalf("opts.Timeout = %v, want %v", opts.Timeout, tc.wantTimeout)
			}
			if opts.TimeoutExplicit != tc.wantExplicit {
				t.Fatalf("opts.TimeoutExplicit = %v, want %v", opts.TimeoutExplicit, tc.wantExplicit)
			}
		})
	}
}

func TestEvaluateResolveTimeoutFromCmd(t *testing.T) {
	cases := []struct {
		name     string
		timeout  time.Duration
		explicit bool
		cmds     []string
		want     time.Duration
		wantErr  bool
	}{
		{
			name:    "default 5m without cmd timeout",
			timeout: 5 * time.Minute,
			cmds:    []string{"go test -race ./..."},
			want:    5 * time.Minute,
		},
		{
			name:    "zero non-explicit falls back to 5m",
			timeout: 0,
			cmds:    []string{"echo ok"},
			want:    5 * time.Minute,
		},
		{
			name:    "smaller inner cmd timeout keeps 5m default",
			timeout: 5 * time.Minute,
			cmds:    []string{"go test -race -timeout 180s ./internal/desk"},
			want:    5 * time.Minute,
		},
		{
			name:    "equal inner cmd timeout keeps 5m default",
			timeout: 5 * time.Minute,
			cmds:    []string{"go test -race -timeout 5m ./internal/desk"},
			want:    5 * time.Minute,
		},
		{
			name:    "larger inner -timeout extends default with headroom",
			timeout: 5 * time.Minute,
			cmds:    []string{"go test -race -timeout 10m ./internal/desk"},
			want:    10*time.Minute + codecheck.EvalCmdTimeoutHeadroom,
		},
		{
			name:    "equals and double-dash syntax inside multiple cmds picks max",
			timeout: 5 * time.Minute,
			cmds: []string{
				"go test -timeout=6m ./a",
				`sh -c "go test --timeout=8m30s ./b; go test --timeout '9m' ./c"`,
			},
			want: 9*time.Minute + codecheck.EvalCmdTimeoutHeadroom,
		},
		{
			name:    "huge inner timeout capped at MaxAutoEvaluateTimeout",
			timeout: 5 * time.Minute,
			cmds:    []string{"go test -timeout 4h ./..."},
			want:    codecheck.MaxAutoEvaluateTimeout,
		},
		{
			name:    "invalid zero or non-matching timeout flags ignored",
			timeout: 5 * time.Minute,
			cmds:    []string{"go test -timeout 0 -timeout -20m -timeout nope -timeout-ms=999999 ./..."},
			want:    5 * time.Minute,
		},
		{
			name:     "explicit user timeout beats larger inner -cmd timeout",
			timeout:  2 * time.Minute,
			explicit: true,
			cmds:     []string{"go test -race -timeout 10m ./internal/desk"},
			want:     2 * time.Minute,
		},
		{
			name:     "explicit 5m user timeout beats larger inner -cmd timeout",
			timeout:  5 * time.Minute,
			explicit: true,
			cmds:     []string{"go test -race -timeout 10m ./internal/desk"},
			want:     5 * time.Minute,
		},
		{
			name:     "explicit zero timeout rejected",
			timeout:  0,
			explicit: true,
			cmds:     []string{"true"},
			wantErr:  true,
		},
		{
			name:    "negative timeout rejected",
			timeout: -1 * time.Second,
			cmds:    []string{"true"},
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := codecheck.ResolveEvaluateTimeout(tc.timeout, tc.explicit, tc.cmds)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got timeout=%v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("ResolveEvaluateTimeout(%v, %v, %v) = %v, want %v", tc.timeout, tc.explicit, tc.cmds, got, tc.want)
			}
		})
	}
}

func TestEvaluateExplicitTimeoutOverridesCmdTimeoutEndToEnd(t *testing.T) {
	repoDir, _, _ := initCLITestGitRepo(t)

	var out bytes.Buffer
	err := RunAgent(t.Context(), "vrn", []string{
		"agent", "evaluate",
		"-ref", "HEAD",
		"-dir", repoDir,
		"-timeout", "250ms",
		"-cmd", "echo -timeout 10m && sleep 5",
	}, strings.NewReader(""), &out)
	if err == nil {
		t.Fatalf("expected explicit 250ms timeout failure, got nil; out=%s", out.String())
	}
	var report eval.Report
	if decErr := json.Unmarshal(out.Bytes(), &report); decErr != nil {
		t.Fatalf("decode timeout report: %v\nraw=%s", decErr, out.String())
	}
	if report.Passed || len(report.Checks) != 1 || report.Checks[0].FailureKind != eval.FailureTimeout {
		t.Fatalf("expected FailureTimeout from explicit -timeout 250ms, got %+v", report)
	}

	var badOut bytes.Buffer
	if badErr := RunAgent(t.Context(), "vrn", []string{
		"agent", "evaluate",
		"-dir", repoDir,
		"-timeout", "0s",
		"-cmd", "true",
	}, strings.NewReader(""), &badOut); badErr == nil || badOut.Len() != 0 {
		t.Fatalf("expected empty stdout error for -timeout 0s, got err=%v out=%q", badErr, badOut.String())
	}
}

func TestEvaluateHelpAndUsageTimeout5m(t *testing.T) {
	if got := deskclient.SubcommandUsage["evaluate"]; !strings.Contains(got, "[-timeout 5m]") || strings.Contains(got, "[-timeout 2m]") {
		t.Fatalf("deskclient.SubcommandUsage[evaluate] = %q, want [-timeout 5m]", got)
	}
	var evalLine string
	for _, line := range strings.Split(usage, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "evaluate ") {
			evalLine = line
			break
		}
	}
	if evalLine == "" || !strings.Contains(evalLine, "[-timeout 5m]") || strings.Contains(evalLine, "[-timeout 2m]") {
		t.Fatalf("help_topics usage evaluate line = %q, want [-timeout 5m]", evalLine)
	}
}
