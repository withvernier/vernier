package deskclient

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"vernier/internal/i18n"
)

const MaxUsageErrorBytes = 400

var SubcommandUsage = map[string]string{
	"brief":       "vrn agent brief [-ready] [-compact] [-holder AGENT]",
	"check-write": "vrn agent check-write VRN-N -run ID -part R1 (-path PATH ... | -all)",
	"evaluate":    `vrn agent evaluate -ref HEAD -cmd "..." [-scenario NAME] [-timeout 2m]`,
	"test-guard":  "vrn agent test-guard [-base SHA] [-head SHA | -worktree] [-dir PATH]",
	"start":       "vrn agent start VRN-N -rev N -part R1 [-holder AGENT]",
	"stop":        "vrn agent stop VRN-N -rev N -run ID [-holder AGENT]",
	"submit":      "vrn agent submit VRN-N -rev N -part R1 -body TEXT [-run ID -sha SHA] [-evidence FILE|-]",
	"plan":        "vrn agent plan VRN-N -rev N -row TEXT [-path PATH ...] [-check SCENARIO ...] [-replace]",
	"proposal":    "vrn agent proposal -rev N -title TEXT -body TEXT [-row TEXT [-path PATH ...]]",
	"progress":    "vrn agent progress VRN-N -rev N -body TEXT [-part R1 | -reply LETTER]",
	"ask":         "vrn agent ask VRN-N -rev N -title TEXT -body TEXT -option A -option B [-recommend OPT] [-recommend-reason TEXT] [-part R1]",
	"critical":    "vrn agent critical VRN-N -rev N -part R2 -change TEXT -body TEXT",
	"discover":    "vrn agent discover -title TEXT -body TEXT [-task VRN-N -part R1 -run ID] [-path PATH ...]",
}

var anyTaskKeyPattern = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,9}-[1-9][0-9]*$`)

var submitValueFlags = map[string]bool{
	"rev":       true,
	"part":      true,
	"body":      true,
	"run":       true,
	"sha":       true,
	"holder":    true,
	"evidence":  true,
	"issue":     true,
	"jira-body": true,
}

var evaluateValueFlags = map[string]bool{
	"ref":      true,
	"dir":      true,
	"timeout":  true,
	"base":     true,
	"runner":   true,
	"pkg":      true,
	"test":     true,
	"scenario": true,
	"cmd":      true,
}

var briefValueFlags = map[string]bool{
	"holder": true,
}

// CheckCommonFlagMistakes inspects raw CLI arguments before standard flag parsing
// and returns an actionable SubcommandUsageError for frequent flag or argument mistakes.
func CheckCommonFlagMistakes(subcmd string, args []string) error {
	switch subcmd {
	case "submit":
		return checkSubmitFlagMistakes(args)
	case "evaluate":
		return checkEvaluateFlagMistakes(args)
	case "brief":
		return checkBriefFlagMistakes(args)
	default:
		return nil
	}
}

func checkSubmitFlagMistakes(args []string) error {
	expectVal := false
	for _, arg := range args {
		if expectVal {
			expectVal = false
			continue
		}
		if arg == "--" {
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			continue
		}
		name, hasEq := SplitFlagName(strings.TrimLeft(arg, "-"))
		switch name {
		case "proof":
			return SubcommandUsageError("submit",
				"флаг -proof/--proof не поддерживается; используйте -evidence (JSON/файл/-) для доказательств")
		case "summary":
			return SubcommandUsageError("submit",
				"флаг -summary/--summary не поддерживается; используйте -body TEXT для описания результата")
		}
		if !hasEq && submitValueFlags[name] {
			expectVal = true
		}
	}
	return nil
}

func checkEvaluateFlagMistakes(args []string) error {
	expectVal := false
	afterDashDash := false
	for _, arg := range args {
		if expectVal {
			expectVal = false
			continue
		}
		if !afterDashDash && arg == "--" {
			afterDashDash = true
			continue
		}
		if !afterDashDash && strings.HasPrefix(arg, "-") && arg != "-" {
			name, hasEq := SplitFlagName(strings.TrimLeft(arg, "-"))
			if name == "run" {
				return SubcommandUsageError("evaluate",
					`evaluate не принимает -run и ключ задачи; передавайте -ref HEAD -cmd "..."`)
			}
			if !hasEq && evaluateValueFlags[name] {
				expectVal = true
			}
			continue
		}
		if anyTaskKeyPattern.MatchString(arg) {
			return SubcommandUsageError("evaluate",
				fmt.Sprintf(`evaluate не принимает ключ задачи %s (и -run); передавайте -ref HEAD -cmd "..."`, arg))
		}
	}
	return nil
}

func checkBriefFlagMistakes(args []string) error {
	expectVal := false
	afterDashDash := false
	for _, arg := range args {
		if expectVal {
			expectVal = false
			continue
		}
		if !afterDashDash && arg == "--" {
			afterDashDash = true
			continue
		}
		if !afterDashDash && strings.HasPrefix(arg, "-") && arg != "-" {
			name, hasEq := SplitFlagName(strings.TrimLeft(arg, "-"))
			if !hasEq && briefValueFlags[name] {
				expectVal = true
			}
			continue
		}
		if anyTaskKeyPattern.MatchString(arg) {
			return SubcommandUsageError("brief",
				fmt.Sprintf("brief не принимает ключ задачи %s; для просмотра задачи выполните: vrn agent show %s -compact", arg, arg))
		}
	}
	return nil
}

// SubcommandUsageError builds a compact, single-subcommand usage error capped at 400 bytes.
func SubcommandUsageError(subcmd, reason string) error {
	loc := ResolveCLILocale("")
	cleanReason := strings.Join(strings.Fields(reason), " ")
	if cleanReason == "" {
		cleanReason = i18n.T(loc, "cli.error.invalid_command_params")
	}
	syntax, ok := SubcommandUsage[subcmd]
	if !ok {
		if subcmd != "" {
			syntax = "vrn agent " + subcmd + " --help"
		} else {
			syntax = "vrn agent --help"
		}
	}
	suffix := "\n" + i18n.T(loc, "cli.usage.label") + ": " + syntax
	if len(cleanReason)+len(suffix) > MaxUsageErrorBytes {
		cleanReason = TruncateUsageUTF8Bytes(cleanReason, MaxUsageErrorBytes-len(suffix))
	}
	return errors.New(cleanReason + suffix)
}

// TruncateUsageUTF8Bytes fits usage text to a byte budget by truncating at a rune boundary and appending dots.
func TruncateUsageUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	if maxBytes <= 3 {
		return strings.Repeat(".", max(maxBytes, 0))
	}
	limit := maxBytes - 3
	cut := 0
	for i := range s {
		if i > limit {
			break
		}
		cut = i
	}
	if cut == 0 {
		return "..."
	}
	return strings.TrimRight(s[:cut], " ") + "..."
}

// DecorateStartResult adds ready-to-run follow-up commands to the JSON reply of start.
func DecorateStartResult(out Object, taskKey, part string, runID int64) {
	if out == nil || taskKey == "" || part == "" || runID < 1 {
		return
	}
	out["next_cmd"] = fmt.Sprintf("vrn agent check-write %s -run %d -part %s -all", taskKey, runID, part)
	out["context_cmd"] = fmt.Sprintf("vrn agent context %s --part %s --tier l0", taskKey, part)
}

func ValidateTaskRevFlags(subcmd, task string, rev int64) error {
	loc := ResolveCLILocale("")
	if !TaskKey.MatchString(task) {
		return SubcommandUsageError(subcmd, i18n.T(loc, "cli.error.task_format"))
	}
	if rev <= 0 {
		return SubcommandUsageError(subcmd, i18n.T(loc, "cli.error.rev_required"))
	}
	return nil
}

func ValidateParsedFlags(subcmd string, nArg int, rev int64) error {
	loc := ResolveCLILocale("")
	if nArg != 0 {
		return SubcommandUsageError(subcmd, i18n.T(loc, "cli.error.extra_args"))
	}
	if rev <= 0 {
		return SubcommandUsageError(subcmd, i18n.T(loc, "cli.error.rev_required"))
	}
	return nil
}

func ReadTitleBody(subcmd, rawTitle, rawBody string, in io.Reader) (string, string, error) {
	body, err := ReadBodyFlag(rawBody, "", in)
	if err != nil {
		return "", "", err
	}
	title := strings.TrimSpace(rawTitle)
	if title == "" || body == "" {
		return "", "", SubcommandUsageError(subcmd, i18n.T(ResolveCLILocale(""), "cli.error.title_body_required"))
	}
	return title, body, nil
}
