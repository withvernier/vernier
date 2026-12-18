package desk

import (
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"sync"
)

var (
	nonFatalErrLogMu    sync.RWMutex
	nonFatalErrLogf     = log.Printf
	embeddedURICredMask = regexp.MustCompile(`(?i)(postgres(?:ql)?://[^/\s:@]+:)[^\s@]+(@)`)
)

// setNonFatalErrLoggerForTest overrides the sink used by logNonFatalErr and
// returns a restore function. Tests use it to assert non-fatal error logging
// without mutating the process-global standard logger.
func setNonFatalErrLoggerForTest(fn func(format string, args ...any)) func() {
	nonFatalErrLogMu.Lock()
	prev := nonFatalErrLogf
	if fn == nil {
		nonFatalErrLogf = log.Printf
	} else {
		nonFatalErrLogf = fn
	}
	nonFatalErrLogMu.Unlock()
	return func() {
		nonFatalErrLogMu.Lock()
		nonFatalErrLogf = prev
		nonFatalErrLogMu.Unlock()
	}
}

func sanitizeNonFatalErrMsg(err error) string {
	msg := SanitizeDSN(err.Error())
	return embeddedURICredMask.ReplaceAllString(msg, "${1}***${2}")
}

// logNonFatalErr logs non-nil errors from best-effort or cleanup paths with
// sanitized error details and structured operation context. Any error matching
// one of ignored via errors.Is is suppressed as expected lifecycle noise.
func logNonFatalErr(op string, err error, ignored ...error) {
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
	nonFatalErrLogMu.RLock()
	logf := nonFatalErrLogf
	nonFatalErrLogMu.RUnlock()
	logf("desk: %s: %s", op, msg)
}

// logNonFatalErrf formats the operation label only when err is non-nil and
// delegates to logNonFatalErr.
func logNonFatalErrf(err error, opFmt string, args ...any) {
	if err == nil {
		return
	}
	logNonFatalErr(fmt.Sprintf(opFmt, args...), err)
}
