package coordinator

import (
	"regexp"
	"strings"
)

// ToolFailureKind identifies an explicit blocker reported by a failed tool.
type ToolFailureKind string

const (
	FailureKindSandboxBlocked     ToolFailureKind = "sandbox_blocked"
	FailureKindEnvironmentBlocked ToolFailureKind = "environment_blocked"
	FailureKindDockerBlocked      ToolFailureKind = "docker_blocked"
	loopDetectedCode                              = "loop_detected"
)

// ToolFailure carries a stable classification without copying raw diagnostics.
type ToolFailure struct {
	Kind ToolFailureKind `json:"kind"`
}

// ToolLoop carries a tool or gatekeeper's loop decision.
type ToolLoop struct {
	Detected bool   `json:"detected"`
	Reason   string `json:"reason,omitempty"`
}

var blockerSignatures = []struct {
	kind    ToolFailureKind
	pattern *regexp.Regexp
}{
	{FailureKindSandboxBlocked, regexp.MustCompile(`^(?:sandbox_(?:blocked|denied|restriction|violation)|sandboxdenied|approval_required)(?:$|:)`)},
	{FailureKindSandboxBlocked, regexp.MustCompile(`^(?:sandbox-exec:|bwrap:|sandbox (?:denied|restriction|violation|policy violation)\b|(?:denied|blocked) by (?:the )?sandbox\b|approval policy (?:is never|does not allow)\b|rejected: approval policy\b)`)},
	{FailureKindDockerBlocked, regexp.MustCompile(`^(?:docker_blocked|docker_unavailable|docker_daemon_unreachable)(?:$|:)`)},
	{FailureKindDockerBlocked, regexp.MustCompile(`^(?:docker: )?(?:cannot connect to the docker daemon\b|error during connect: .*?(?:docker daemon|docker\.sock|docker_engine)\b|permission denied while trying to connect to the docker daemon(?: socket)?\b|docker daemon is not running\b|(?:could not|unable to) find a valid docker environment\b)`)},
	{FailureKindDockerBlocked, regexp.MustCompile(`^(?:[\w./-]+: ?(?:(?:line )?\d+: )?)?(?:command not found: docker|docker: command not found)$`)},
	{FailureKindEnvironmentBlocked, regexp.MustCompile(`^(?:environment_blocked|missing_dependency|missing_environment_variable|command_not_found)(?:$|:)`)},
	{FailureKindEnvironmentBlocked, regexp.MustCompile(`^(?:[\w./-]+: ?(?:(?:line )?\d+: )?)?(?:command not found: \S|[\w./+-]+: command not found$)`)},
	{FailureKindEnvironmentBlocked, regexp.MustCompile(`^(?:[\w./-]*/)?(?:ba|da|z)?sh: (?:(?:line )?\d+: )?[\w./+-]+: not found$`)},
	{FailureKindEnvironmentBlocked, regexp.MustCompile(`^(?:exec: .+executable file not found in \$path\b|env: [\w./+-]+: no such file or directory$|missing required environment variable\b|(?:required )?environment variable [^\s:]+ (?:is not set|is missing)\b)`)},
}

// classifyToolFailure reads only known diagnostic fields on completed failures.
// Explicit error fields take precedence over command output.
func (ev *ParsedEvent) classifyToolFailure(output string, sources ...map[string]any) {
	if ev.Kind != EventToolEnd || !ev.IsError || ev.Tool == nil {
		return
	}
	for _, source := range sources {
		errObj := mapField(source, "error")
		for _, diagnostic := range []string{
			rawStringField(errObj, "code"), rawStringField(errObj, "message"),
			rawStringField(source, "error"), rawStringField(source, "stderr"),
		} {
			ev.Tool.observeFailureDiagnostic(diagnostic)
		}
	}
	ev.Tool.observeFailureDiagnostic(output)
}

func (te *ToolEvent) observeFailureDiagnostic(diagnostic string) {
	tail := sliceTailUTF8(diagnostic, maxFailureTailBytes)
	if len(tail) < len(diagnostic) && diagnostic[len(diagnostic)-len(tail)-1] != '\n' {
		// A clipped line cannot establish the start of a diagnostic.
		_, tail, _ = strings.Cut(tail, "\n")
	}
	for line := range strings.SplitSeq(tail, "\n") {
		line = strings.ToLower(strings.TrimSpace(line))
		if line == loopDetectedCode || strings.HasPrefix(line, loopDetectedCode+":") {
			te.Loop = &ToolLoop{Detected: true, Reason: loopDetectedCode}
		}
		if te.Failure != nil || line == "" {
			continue
		}
		line = strings.TrimPrefix(line, "error: ")
		for _, signature := range blockerSignatures {
			if signature.pattern.MatchString(line) {
				te.Failure = &ToolFailure{Kind: signature.kind}
				break
			}
		}
	}
}
