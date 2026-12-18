package hook

import (
	"path"
	"strings"
)

func isWriteRedirection(baseOp, target string) bool {
	switch baseOp {
	case "<", "<<", "<<-", "<<<", "<&":
		return false
	case ">&":
		// File descriptor duplication/close (e.g., 2>&1, >&2, 2>&-, 2>&1-) does not write a file.
		if isFDDupTarget(target) {
			return false
		}
		return !isDevNull(target)
	case ">", ">>", ">|", "<>", "&>", "&>>":
		return !isDevNull(target)
	default:
		return true
	}
}

func isFDDupTarget(target string) bool {
	if target == "-" {
		return true
	}
	trimmed := strings.TrimSuffix(target, "-")
	if trimmed == "" {
		return false
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] < '0' || trimmed[i] > '9' {
			return false
		}
	}
	return true
}

func isDevNull(target string) bool {
	return path.Clean(target) == "/dev/null"
}
