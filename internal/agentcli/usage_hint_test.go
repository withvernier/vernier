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
