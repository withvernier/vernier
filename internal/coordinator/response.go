package coordinator

import (
	"errors"
	"strings"
)

var (
	errResponseRead      = errors.New("runner stream read failed")
	errResponseMalformed = errors.New("runner emitted malformed JSONL")
	errResponseTruncated = errors.New("runner stdout exceeded the line limit")
	errResponseMissing   = errors.New("runner completed without a final response")
	errResponseFailed    = errors.New("runner reported a failed response")
)

// Structured streams carry diagnostics and tool output alongside the answer.
// Only the parser can identify a response, including an explicitly empty one.
type responseAccumulator struct {
	plain, capture bool
	stdout         strings.Builder
	answer         string
	err            error
}

func newResponseAccumulator(parser string, capture bool) *responseAccumulator {
	_, plain := NewLineParser(parser).(textLineParser)
	return &responseAccumulator{plain: plain, capture: capture || plain}
}

func (a *responseAccumulator) observe(ev ParsedEvent) {
	if ev.Stream != StreamStdout {
		return
	}
	if a.capture {
		a.stdout.WriteString(ev.RawLine)
		a.stdout.WriteByte('\n')
	}
	if ev.responseErr != nil {
		a.err = ev.responseErr
	}
	if a.err != nil || a.plain {
		return
	}
	switch {
	case ev.Kind == EventError:
		a.err = errResponseFailed
	case ev.response != nil:
		a.answer = *ev.response
	case ev.Kind == EventToolStart:
		a.answer = ""
	}
}

func (a *responseAccumulator) raw() string { return strings.TrimSpace(a.stdout.String()) }

func (a *responseAccumulator) result() (string, error) {
	if a.err != nil {
		return "", a.err
	}
	text := a.answer
	if a.plain {
		text = a.raw()
	}
	if strings.TrimSpace(text) == "" {
		return "", errResponseMissing
	}
	return text, nil
}
