package hook

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
)

type agySystemMessageBody struct {
	SystemMessage string `json:"systemMessage"`
}

type agyInjectStep struct {
	SystemMessage agySystemMessageBody `json:"systemMessage"`
}

type agyInjectOutput struct {
	InjectSteps []agyInjectStep `json:"injectSteps,omitempty"`
}

type agyDecisionOutput struct {
	Decision string `json:"decision,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

type codexHookSpecificOutput struct {
	HookEventName     string `json:"hookEventName"`
	AdditionalContext string `json:"additionalContext,omitempty"`
}

type codexOutput struct {
	Continue           *bool                    `json:"continue,omitempty"`
	Decision           string                   `json:"decision,omitempty"`
	Reason             string                   `json:"reason,omitempty"`
	HookSpecificOutput *codexHookSpecificOutput `json:"hookSpecificOutput,omitempty"`
}

type claudeHookSpecificOutput struct {
	HookEventName            string `json:"hookEventName"`
	PermissionDecision       string `json:"permissionDecision,omitempty"`
	PermissionDecisionReason string `json:"permissionDecisionReason,omitempty"`
	AdditionalContext        string `json:"additionalContext,omitempty"`
}

type claudeOutput struct {
	Continue           *bool                     `json:"continue,omitempty"`
	Decision           string                    `json:"decision,omitempty"`
	Reason             string                    `json:"reason,omitempty"`
	HookSpecificOutput *claudeHookSpecificOutput `json:"hookSpecificOutput,omitempty"`
}

// FormatOutput serializes LifecycleResult into the wire format expected by agy, codex, claude or git.
func FormatOutput(harness Harness, event EventKind, res LifecycleResult) (FormattedOutput, error) {
	h, err := ParseHarness(string(harness))
	if err != nil {
		return FormattedOutput{}, err
	}
	evKind, err := ParseEventKind(string(event))
	if err != nil {
		return FormattedOutput{}, err
	}

	steps := cleanLines(res.InjectContext)
	reason := strings.TrimSpace(res.Reason)

	switch h {
	case HarnessAgy:
		return formatAgyOutput(evKind, res, reason, steps)
	case HarnessCodex:
		return formatCodexOutput(evKind, res, reason, steps)
	case HarnessClaude:
		return formatClaudeOutput(evKind, res, reason, steps)
	case HarnessGit:
		return formatGitOutput(res, reason)
	default:
		return FormattedOutput{}, errors.New("неподдерживаемый harness")
	}
}

func formatGitOutput(res LifecycleResult, reason string) (FormattedOutput, error) {
	if res.Allowed {
		return FormattedOutput{ExitCode: 0}, nil
	}
	if reason == "" {
		reason = "операция git отклонена политикой хука"
	}
	return FormattedOutput{
		ExitCode: 1,
		Stderr:   reason,
	}, nil
}

func buildAgyInjectSteps(steps []string) []agyInjectStep {
	if len(steps) == 0 {
		return nil
	}
	out := make([]agyInjectStep, 0, len(steps))
	for _, s := range steps {
		out = append(out, agyInjectStep{
			SystemMessage: agySystemMessageBody{
				SystemMessage: s,
			},
		})
	}
	return out
}

func formatAgyOutput(event EventKind, res LifecycleResult, reason string, steps []string) (FormattedOutput, error) {
	var raw []byte
	var err error

	switch event {
	case EventSessionStart:
		if len(steps) == 0 {
			raw = []byte("{}")
		} else {
			raw, err = json.Marshal(agyInjectOutput{InjectSteps: buildAgyInjectSteps(steps)})
		}
	case EventBeforeTurn:
		turnSteps := steps
		if res.InvocationNum > 0 {
			turnSteps = filterAgyContinuationSteps(steps)
		}
		if len(turnSteps) == 0 {
			raw = []byte("{}")
		} else {
			raw, err = json.Marshal(agyInjectOutput{InjectSteps: buildAgyInjectSteps(turnSteps)})
		}
	case EventPreTool:
		out := agyDecisionOutput{Decision: "allow"}
		if res.Ask {
			out.Decision = "ask"
			if reason == "" {
				reason = "требуется подтверждение оператора"
			}
			out.Reason = reason
		} else if !res.Allowed {
			out.Decision = "deny"
			if reason == "" {
				reason = "операция отклонена политикой хука"
			}
			for _, diag := range filterDiagnosticSteps(steps) {
				if !strings.Contains(reason, diag) {
					reason = reason + "\n" + diag
				}
			}
			out.Reason = reason
		}
		raw, err = json.Marshal(out)
	case EventPostTool:
		raw = []byte("{}")
	case EventStop:
		if res.BlockStop {
			if reason == "" {
				reason = "обязательные проверки Stop-gate не пройдены"
			}
			raw, err = json.Marshal(agyDecisionOutput{
				Decision: "continue",
				Reason:   reason,
			})
		} else {
			raw = []byte("{}")
		}
	default:
		raw = []byte("{}")
	}

	if err != nil {
		return FormattedOutput{}, err
	}
	return FormattedOutput{
		ExitCode: 0,
		Stdout:   raw,
	}, nil
}

func formatCodexOutput(event EventKind, res LifecycleResult, reason string, steps []string) (FormattedOutput, error) {
	contTrue := true
	additional := strings.Join(steps, "\n\n")
	eventName := codexHookEventName(event)

	var out codexOutput
	var exitCode int
	var stderr string

	switch event {
	case EventSessionStart, EventBeforeTurn, EventPostTool:
		out.Continue = &contTrue
		if additional != "" {
			out.HookSpecificOutput = &codexHookSpecificOutput{
				HookEventName:     eventName,
				AdditionalContext: additional,
			}
		}
	case EventPreTool:
		if !res.Allowed || res.Ask {
			exitCode = 2
			if reason == "" {
				reason = "операция отклонена политикой хука"
			}
			out.Decision = "block"
			out.Reason = reason
			stderr = reason
			if additional != "" {
				out.HookSpecificOutput = &codexHookSpecificOutput{
					HookEventName:     eventName,
					AdditionalContext: additional,
				}
			}
		} else {
			out.Continue = &contTrue
			if additional != "" {
				out.HookSpecificOutput = &codexHookSpecificOutput{
					HookEventName:     eventName,
					AdditionalContext: additional,
				}
			}
		}
	case EventStop:
		if res.BlockStop {
			exitCode = 2
			if reason == "" {
				reason = "обязательные проверки Stop-gate не пройдены"
			}
			if additional == "" {
				additional = reason
			}
			out.Decision = "block"
			out.Reason = reason
			out.HookSpecificOutput = &codexHookSpecificOutput{
				HookEventName:     "Stop",
				AdditionalContext: additional,
			}
			stderr = additional
		} else {
			out.Continue = &contTrue
			if additional != "" {
				out.HookSpecificOutput = &codexHookSpecificOutput{
					HookEventName:     "Stop",
					AdditionalContext: additional,
				}
			}
		}
	}

	raw, err := json.Marshal(out)
	if err != nil {
		return FormattedOutput{}, err
	}
	return FormattedOutput{
		ExitCode: exitCode,
		Stdout:   raw,
		Stderr:   stderr,
	}, nil
}

func codexHookEventName(event EventKind) string {
	switch event {
	case EventSessionStart:
		return "SessionStart"
	case EventBeforeTurn:
		return "BeforeTurn"
	case EventPreTool:
		return "PreToolUse"
	case EventPostTool:
		return "PostToolUse"
	case EventStop:
		return "Stop"
	default:
		return string(event)
	}
}

func formatClaudeOutput(event EventKind, res LifecycleResult, reason string, steps []string) (FormattedOutput, error) {
	contTrue := true
	additional := strings.Join(steps, "\n\n")
	eventName := claudeHookEventName(event)
	var out claudeOutput

	switch event {
	case EventSessionStart, EventBeforeTurn, EventPostTool:
		out.Continue = &contTrue
		if additional != "" {
			out.HookSpecificOutput = &claudeHookSpecificOutput{
				HookEventName:     eventName,
				AdditionalContext: additional,
			}
		}
	case EventPreTool:
		spec := &claudeHookSpecificOutput{
			HookEventName:     "PreToolUse",
			AdditionalContext: additional,
		}
		switch {
		case res.Ask:
			if reason == "" {
				reason = "требуется подтверждение оператора"
			}
			spec.PermissionDecision = "ask"
			spec.PermissionDecisionReason = reason
		case !res.Allowed:
			if reason == "" {
				reason = "операция отклонена политикой хука"
			}
			spec.PermissionDecision = "deny"
			spec.PermissionDecisionReason = reason
		default:
			spec.PermissionDecision = "allow"
		}
		out.HookSpecificOutput = spec
	case EventStop:
		if res.BlockStop {
			if reason == "" {
				reason = "обязательные проверки Stop-gate не пройдены"
			}
			out.Decision = "block"
			out.Reason = reason
			if additional != "" {
				out.HookSpecificOutput = &claudeHookSpecificOutput{
					HookEventName:     "Stop",
					AdditionalContext: additional,
				}
			}
		} else {
			out.Continue = &contTrue
			if additional != "" {
				out.HookSpecificOutput = &claudeHookSpecificOutput{
					HookEventName:     "Stop",
					AdditionalContext: additional,
				}
			}
		}
	}

	raw, err := json.Marshal(out)
	if err != nil {
		return FormattedOutput{}, err
	}
	return FormattedOutput{ExitCode: 0, Stdout: raw}, nil
}

func claudeHookEventName(event EventKind) string {
	switch event {
	case EventSessionStart:
		return "SessionStart"
	case EventBeforeTurn:
		return "UserPromptSubmit"
	case EventPreTool:
		return "PreToolUse"
	case EventPostTool:
		return "PostToolUse"
	case EventStop:
		return "Stop"
	default:
		return string(event)
	}
}

func cleanLines(in []string) []string {
	var out []string
	for _, s := range in {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func filterDiagnosticSteps(steps []string) []string {
	var out []string
	for _, s := range steps {
		if IsDiagnosticContextMessage(s) {
			out = append(out, s)
		}
	}
	return out
}

func filterAgyContinuationSteps(steps []string) []string {
	var out []string
	for _, s := range steps {
		if IsDiagnosticContextMessage(s) || IsAttentionContextMessage(s) {
			out = append(out, s)
		}
	}
	return out
}

// IsTestShellCommand reports whether a shell command executes a test suite.
func IsTestShellCommand(command string) bool {
	parsed, err := TokenizeShell(command)
	if err != nil {
		return false
	}
	for _, cmd := range parsed {
		expanded, err := UnwrapCommand(cmd)
		if err != nil {
			continue
		}
		for _, sub := range expanded {
			if len(sub.Args) > 0 && isTestCommandArgs(sub.Args) {
				return true
			}
		}
	}
	return false
}

func isTestCommandArgs(args []string) bool {
	bin, rest := strings.ToLower(filepath.Base(args[0])), args[1:]
	switch bin {
	case "go":
		if len(rest) >= 2 && rest[0] == "-C" {
			rest = rest[2:]
		} else if len(rest) >= 1 && strings.HasPrefix(rest[0], "-C=") {
			rest = rest[1:]
		}
		return len(rest) > 0 && rest[0] == "test"
	case "bun", "cargo":
		return len(rest) > 0 && rest[0] == "test"
	case "npm", "pnpm", "yarn":
		return (len(rest) > 0 && slices.Contains([]string{"test", "t", "vitest", "jest"}, rest[0])) ||
			(len(rest) > 1 && rest[0] == "run" && (rest[1] == "test" || strings.HasPrefix(rest[1], "test:")))
	case "npx", "bunx":
		return len(rest) > 0 && (rest[0] == "vitest" || rest[0] == "jest")
	case "vitest", "jest", "pytest":
		return true
	case "python", "python3":
		return len(rest) >= 2 && rest[0] == "-m" && rest[1] == "pytest"
	case "uv":
		return len(rest) >= 2 && rest[0] == "run" && rest[1] == "pytest"
	case "gradle", "gradlew":
		return slices.ContainsFunc(rest, func(a string) bool {
			return !strings.HasPrefix(a, "-") && slices.Contains([]string{"test", "check", "integrationtest"}, strings.ToLower(a[strings.LastIndex(a, ":")+1:]))
		})
	case "mvn", "mvnw":
		return slices.ContainsFunc(rest, func(a string) bool { return a == "test" || a == "verify" })
	case "make":
		return slices.ContainsFunc(rest, func(a string) bool { return a == "test" || strings.HasPrefix(a, "test-") })
	case "vrn":
		return len(rest) >= 2 && rest[0] == "agent" && (rest[1] == "eval" || rest[1] == "evaluate")
	default:
		return false
	}
}

// ShellCommandReadTargets extracts normalized file read targets from a shell command.
func ShellCommandReadTargets(command, workDir string) []string {
	parsed, err := TokenizeShell(command)
	if err != nil {
		return nil
	}
	var out []string
	effectiveDir := workDir
	for _, cmd := range parsed {
		expanded, err := UnwrapCommand(cmd)
		if err != nil {
			continue
		}
		for _, sub := range expanded {
			if len(sub.Args) >= 2 && sub.Args[0] == "cd" && !strings.HasPrefix(sub.Args[1], "-") {
				nextDir := sub.Args[1]
				if !filepath.IsAbs(nextDir) && effectiveDir != "" {
					nextDir = filepath.Join(effectiveDir, nextDir)
				}
				effectiveDir = filepath.Clean(nextDir)
				continue
			}
			for _, t := range extractReadTargetsFromShell(sub) {
				if effectiveDir != "" && effectiveDir != workDir && !filepath.IsAbs(t) && !strings.HasPrefix(t, "~/") {
					t = filepath.Join(effectiveDir, t)
				}
				if norm := normalizeLifecycleTarget(t, workDir); norm != "" && !slices.Contains(out, norm) {
					out = append(out, norm)
				}
			}
		}
	}
	return out
}

func extractReadTargetsFromShell(sub ShellCommand) []string {
	var out []string
	for _, r := range sub.Redirections {
		if !r.Writes && r.Target != "" && r.Target != "/dev/null" && !strings.HasPrefix(r.Target, "&") {
			out = append(out, r.Target)
		}
	}
	if len(sub.Args) < 2 {
		return out
	}
	bin, args := strings.ToLower(filepath.Base(sub.Args[0])), sub.Args[1:]
	switch bin {
	case "cat", "head", "tail", "less", "more", "nl", "bat":
		out = append(out, collectShellPositionalFiles(args, bin)...)
	case "sed":
		if slices.ContainsFunc(args, func(a string) bool { return a == "-i" || strings.HasPrefix(a, "-i") }) {
			return out
		}
		hasExprFlag := slices.ContainsFunc(args, func(a string) bool { return a == "-e" || a == "-f" })
		pos := collectShellPositionalFiles(args, bin)
		if !hasExprFlag && len(pos) > 1 {
			pos = pos[1:]
		} else if !hasExprFlag {
			pos = nil
		}
		out = append(out, pos...)
	}
	return out
}

func collectShellPositionalFiles(args []string, bin string) []string {
	var out []string
	skipNext, endOpts := false, false
	for _, a := range args {
		if skipNext {
			skipNext = false
			continue
		}
		if !endOpts && a == "--" {
			endOpts = true
			continue
		}
		if !endOpts && strings.HasPrefix(a, "-") && a != "-" {
			if (bin == "head" || bin == "tail") && (a == "-n" || a == "-c") {
				skipNext = true
			} else if bin == "sed" && (a == "-e" || a == "-f") {
				skipNext = true
			}
			continue
		}
		if a != "-" && a != "/dev/null" && !strings.ContainsAny(a, "$`") {
			out = append(out, a)
		}
	}
	return out
}
