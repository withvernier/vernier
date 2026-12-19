package agentcli

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSubcommandUsageErrorCompactAndBounded(t *testing.T) {
	for subcmd, syntax := range subcommandUsage {
		err := subcommandUsageError(subcmd, "отсутствует обязательный флаг")
		msg := err.Error()
		if len(msg) > maxUsageErrorBytes {
			t.Fatalf("%s: error too long (%d > %d): %q", subcmd, len(msg), maxUsageErrorBytes, msg)
		}
		if !strings.Contains(msg, "отсутствует обязательный флаг") {
			t.Fatalf("%s: error missing reason: %q", subcmd, msg)
		}
		if !strings.Contains(msg, "\nИспользование: "+syntax) {
			t.Fatalf("%s: error missing subcommand syntax %q: %q", subcmd, syntax, msg)
		}
		if strings.Contains(msg, "handoff offer") || strings.Contains(msg, "merge-sync") {
			t.Fatalf("%s: error leaked global usage: %q", subcmd, msg)
		}
	}

	unknown := subcommandUsageError("custom", "").Error()
	if len(unknown) > maxUsageErrorBytes || !strings.Contains(unknown, "vrn agent custom --help") {
		t.Fatalf("unexpected fallback usage error: %q", unknown)
	}

	longReason := strings.Repeat("длинная причина ошибки\nс переносом ", 30)
	bounded := subcommandUsageError("check-write", longReason).Error()
	if len(bounded) > maxUsageErrorBytes {
		t.Fatalf("bounded error exceeds %d bytes (%d): %q", maxUsageErrorBytes, len(bounded), bounded)
	}
	if !utf8.ValidString(bounded) {
		t.Fatalf("bounded error is not valid UTF-8: %q", bounded)
	}
	if !strings.Contains(bounded, "\nИспользование: "+subcommandUsage["check-write"]) {
		t.Fatalf("bounded error lost subcommand usage: %q", bounded)
	}
	if strings.Count(bounded, "\n") != 1 {
		t.Fatalf("bounded error should have exactly one newline before usage: %q", bounded)
	}
}

func TestDecorateStartResult(t *testing.T) {
	out := object{"action": "start", "run": int64(42)}
	decorateStartResult(out, "VRN-544", "R1", 42)
	if out["next_cmd"] != "vrn agent check-write VRN-544 -run 42 -part R1 -all" {
		t.Fatalf("unexpected next_cmd: %v", out["next_cmd"])
	}
	if out["context_cmd"] != "vrn agent context VRN-544 --part R1 --tier l0" {
		t.Fatalf("unexpected context_cmd: %v", out["context_cmd"])
	}

	decorateStartResult(nil, "VRN-544", "R1", 42)
	empty := object{}
	decorateStartResult(empty, "", "R1", 42)
	decorateStartResult(empty, "VRN-544", "", 42)
	decorateStartResult(empty, "VRN-544", "R1", 0)
	if len(empty) != 0 {
		t.Fatalf("expected empty object on invalid inputs, got %+v", empty)
	}
}

func TestSubcommandUsageIncludesAuditCommands(t *testing.T) {
	for _, cmd := range []string{"evaluate", "brief", "test-guard"} {
		if got := strings.TrimSpace(subcommandUsage[cmd]); !strings.HasPrefix(got, "vrn agent "+cmd) {
			t.Fatalf("subcommandUsage[%q] = %q, want prefix %q", cmd, got, "vrn agent "+cmd)
		}
	}
}

func TestUsageCheckCommonFlagMistakes(t *testing.T) {
	badCases := []struct {
		name   string
		subcmd string
		args   []string
		wants  []string
	}{
		{
			name:   "submit double-dash proof",
			subcmd: "submit",
			args:   []string{"VRN-500", "-rev", "15", "-part", "R1", "--proof", "proof.json"},
			wants:  []string{"-evidence", subcommandUsage["submit"]},
		},
		{
			name:   "submit single-dash proof",
			subcmd: "submit",
			args:   []string{"VRN-500", "-rev", "15", "-part", "R1", "-proof", "proof.json"},
			wants:  []string{"-evidence", subcommandUsage["submit"]},
		},
		{
			name:   "submit proof with equals",
			subcmd: "submit",
			args:   []string{"VRN-500", "--proof=proof.json"},
			wants:  []string{"-evidence", subcommandUsage["submit"]},
		},
		{
			name:   "submit double-dash summary",
			subcmd: "submit",
			args:   []string{"VRN-500", "-rev", "15", "-part", "R1", "--summary", "done"},
			wants:  []string{"-body", subcommandUsage["submit"]},
		},
		{
			name:   "submit single-dash summary",
			subcmd: "submit",
			args:   []string{"VRN-500", "-rev", "15", "-part", "R1", "-summary", "done"},
			wants:  []string{"-body", subcommandUsage["submit"]},
		},
		{
			name:   "evaluate positional VRN task and -run",
			subcmd: "evaluate",
			args:   []string{"VRN-500", "-run", "12"},
			wants:  []string{"VRN-500", `vrn agent evaluate -ref HEAD -cmd "..."`},
		},
		{
			name:   "evaluate positional CTX task",
			subcmd: "evaluate",
			args:   []string{"CTX-123"},
			wants:  []string{"CTX-123", `vrn agent evaluate -ref HEAD -cmd "..."`},
		},
		{
			name:   "evaluate -run flag",
			subcmd: "evaluate",
			args:   []string{"-run", "12", "-cmd", "go test ./..."},
			wants:  []string{"-run", `vrn agent evaluate -ref HEAD -cmd "..."`},
		},
		{
			name:   "evaluate --run=flag",
			subcmd: "evaluate",
			args:   []string{"--run=12", "-cmd", "go test ./..."},
			wants:  []string{"-run", `vrn agent evaluate -ref HEAD -cmd "..."`},
		},
		{
			name:   "evaluate bool flag then positional task",
			subcmd: "evaluate",
			args:   []string{"-compare-base", "VRN-500"},
			wants:  []string{"VRN-500", `vrn agent evaluate -ref HEAD -cmd "..."`},
		},
		{
			name:   "brief positional VRN task",
			subcmd: "brief",
			args:   []string{"VRN-500"},
			wants:  []string{"vrn agent show VRN-500 -compact", subcommandUsage["brief"]},
		},
		{
			name:   "brief positional CTX task after bool flag",
			subcmd: "brief",
			args:   []string{"-ready", "CTX-42"},
			wants:  []string{"vrn agent show CTX-42 -compact", subcommandUsage["brief"]},
		},
	}

	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkCommonFlagMistakes(tc.subcmd, tc.args)
			if err == nil {
				t.Fatalf("expected error for %s %v, got nil", tc.subcmd, tc.args)
			}
			msg := err.Error()
			if len(msg) > maxUsageErrorBytes {
				t.Fatalf("error too long (%d > %d): %q", len(msg), maxUsageErrorBytes, msg)
			}
			if strings.Count(msg, "\n") != 1 {
				t.Fatalf("expected single newline before usage: %q", msg)
			}
			for _, want := range tc.wants {
				if !strings.Contains(msg, want) {
					t.Fatalf("error %q missing %q", msg, want)
				}
			}
		})
	}
}

func TestUsageCheckCommonFlagMistakesValidArgs(t *testing.T) {
	goodCases := []struct {
		name   string
		subcmd string
		args   []string
	}{
		{"submit valid with body mentioning --proof", "submit", []string{"VRN-500", "-rev", "15", "-part", "R1", "-body", "--proof", "-evidence", "-"}},
		{"submit valid with body mentioning --summary", "submit", []string{"VRN-500", "-rev", "15", "-part", "R1", "-body", "--summary"}},
		{"evaluate valid with -run inside -cmd", "evaluate", []string{"-ref", "HEAD", "-cmd", "go test -run TestFoo ./..."}},
		{"evaluate valid with task key as -scenario", "evaluate", []string{"-ref", "HEAD", "-scenario", "VRN-500", "-cmd", "echo ok"}},
		{"brief valid compact", "brief", []string{"-ready", "-compact"}},
		{"brief valid holder value looks like task", "brief", []string{"-holder", "VRN-500"}},
		{"unknown subcommand ignored", "other", []string{"VRN-500", "--proof", "x"}},
	}

	for _, tc := range goodCases {
		t.Run(tc.name, func(t *testing.T) {
			if err := checkCommonFlagMistakes(tc.subcmd, tc.args); err != nil {
				t.Fatalf("expected nil for valid %s %v, got %v", tc.subcmd, tc.args, err)
			}
		})
	}
}
