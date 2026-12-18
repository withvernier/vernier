package hook

import (
	"encoding/json"
	"errors"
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
		if res.InvocationNum > 0 || len(steps) == 0 {
			raw = []byte("{}")
		} else {
			raw, err = json.Marshal(agyInjectOutput{InjectSteps: buildAgyInjectSteps(steps)})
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
