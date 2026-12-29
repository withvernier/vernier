package pgops

import (
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
)

var embeddedURICredMask = regexp.MustCompile(`(?i)(postgres(?:ql)?://[^/\s:@]+:)[^\s@]+(@)`)

func sanitizeNonFatalErrMsg(err error) string {
	msg := SanitizeDSN(err.Error())
	return embeddedURICredMask.ReplaceAllString(msg, "${1}***${2}")
}

// LogNonFatalErr logs non-nil errors from best-effort or cleanup paths with
// sanitized error details and structured operation context. Any error matching
// one of ignored via errors.Is is suppressed as expected lifecycle noise.
func LogNonFatalErr(op string, err error, ignored ...error) {
	if err == nil {
		return
	}
	for _, target := range ignored {
		if target != nil && errors.Is(err, target) {
			return
		}
	}
	op = strings.TrimSpace(op)
	if op == "" {
		op = "unknown"
	}
	msg := sanitizeNonFatalErrMsg(err)
	slog.Warn(fmt.Sprintf("desk: %s: %s", op, msg))
}

// LogNonFatalErrf formats the operation label only when err is non-nil and
// delegates to LogNonFatalErr.
func LogNonFatalErrf(err error, opFmt string, args ...any) {
	if err == nil {
		return
	}
	LogNonFatalErr(fmt.Sprintf(opFmt, args...), err)
}
