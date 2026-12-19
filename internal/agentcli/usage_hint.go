package agentcli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"vernier/internal/i18n"
)

const maxUsageErrorBytes = 400

var subcommandUsage = map[string]string{
	"check-write": "vrn agent check-write VRN-N -run ID -part R1 (-path PATH ... | -all)",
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

// subcommandUsageError builds a compact, single-subcommand usage error capped at 400 bytes.
func subcommandUsageError(subcmd, reason string) error {
	loc := ResolveCLILocale("")
	cleanReason := strings.Join(strings.Fields(reason), " ")
	if cleanReason == "" {
		cleanReason = i18n.T(loc, "cli.error.invalid_command_params")
	}
	syntax, ok := subcommandUsage[subcmd]
	if !ok {
		if subcmd != "" {
			syntax = "vrn agent " + subcmd + " --help"
		} else {
			syntax = "vrn agent --help"
		}
	}
	suffix := "\n" + i18n.T(loc, "cli.usage.label") + ": " + syntax
	if len(cleanReason)+len(suffix) > maxUsageErrorBytes {
		cleanReason = truncateUTF8Bytes(cleanReason, maxUsageErrorBytes-len(suffix))
	}
	return errors.New(cleanReason + suffix)
}

func truncateUTF8Bytes(s string, maxBytes int) string {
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

// decorateStartResult adds ready-to-run follow-up commands to the JSON reply of start.
func decorateStartResult(out object, taskKey, part string, runID int64) {
	if out == nil || taskKey == "" || part == "" || runID < 1 {
		return
	}
	out["next_cmd"] = fmt.Sprintf("vrn agent check-write %s -run %d -part %s -all", taskKey, runID, part)
	out["context_cmd"] = fmt.Sprintf("vrn agent context %s --part %s --tier l0", taskKey, part)
}

func validateTaskRevFlags(subcmd, task string, rev int64) error {
	loc := ResolveCLILocale("")
	if !taskKey.MatchString(task) {
		return subcommandUsageError(subcmd, i18n.T(loc, "cli.error.task_format"))
	}
	if rev <= 0 {
		return subcommandUsageError(subcmd, i18n.T(loc, "cli.error.rev_required"))
	}
	return nil
}

func validateParsedFlags(subcmd string, nArg int, rev int64) error {
	loc := ResolveCLILocale("")
	if nArg != 0 {
		return subcommandUsageError(subcmd, i18n.T(loc, "cli.error.extra_args"))
	}
	if rev <= 0 {
		return subcommandUsageError(subcmd, i18n.T(loc, "cli.error.rev_required"))
	}
	return nil
}

func readTitleBody(subcmd, rawTitle, rawBody string, in io.Reader) (string, string, error) {
	body, err := readBodyFlag(rawBody, "", in)
	if err != nil {
		return "", "", err
	}
	title := strings.TrimSpace(rawTitle)
	if title == "" || body == "" {
		return "", "", subcommandUsageError(subcmd, i18n.T(ResolveCLILocale(""), "cli.error.title_body_required"))
	}
	return title, body, nil
}
