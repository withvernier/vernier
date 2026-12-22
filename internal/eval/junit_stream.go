package eval

import (
	"bytes"
	"sync"
	"unicode"
)

// maxJUnitCaptureBytes bounds full JUnit XML stdout capture prior to the 8 KiB
// tail truncation so large reports still produce deterministic FactsV1 while
// preventing unbounded memory growth.
const maxJUnitCaptureBytes = 16 << 20

var (
	junitSuitePrefix   = []byte("<testsuite")
	junitXMLDeclPrefix = []byte("<?xml")
)

type junitCaptureState uint8

const (
	junitCapturePending junitCaptureState = iota
	junitCaptureXML
	junitCaptureIgnored
)

// junitStdoutCapture intercepts command stdout prior to tailBuffer truncation
// and buffers complete JUnit XML reports up to maxBytes. Non-XML streams are
// ignored on the first non-matching prefix without buffering stdout.
type junitStdoutCapture struct {
	mu         sync.Mutex
	maxBytes   int
	state      junitCaptureState
	overflowed bool
	buf        []byte
}

func newJUnitStdoutCapture(maxBytes int) *junitStdoutCapture {
	if maxBytes <= 0 {
		maxBytes = maxJUnitCaptureBytes
	}
	return &junitStdoutCapture{maxBytes: maxBytes}
}

func (c *junitStdoutCapture) Write(p []byte) (int, error) {
	origLen := len(p)
	if origLen == 0 {
		return 0, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.state == junitCaptureIgnored || c.overflowed {
		return origLen, nil
	}
	if c.state == junitCapturePending {
		p = c.sniffPending(p)
		if c.state != junitCaptureXML || len(p) == 0 {
			return origLen, nil
		}
	}
	c.appendBounded(p)
	return origLen, nil
}

func (c *junitStdoutCapture) sniffPending(p []byte) []byte {
	if len(c.buf) == 0 {
		p = bytes.TrimLeftFunc(p, unicode.IsSpace)
		if len(p) == 0 {
			return nil
		}
	}
	need := len(junitSuitePrefix) - len(c.buf)
	if need > 0 {
		take := min(len(p), need)
		c.appendBounded(p[:take])
		p = p[take:]
	}
	if bytes.HasPrefix(c.buf, junitSuitePrefix) || bytes.HasPrefix(c.buf, junitXMLDeclPrefix) {
		c.state = junitCaptureXML
		return p
	}
	if !isPossibleJUnitPrefix(c.buf) {
		c.state = junitCaptureIgnored
		c.buf = nil
		c.overflowed = false
		return nil
	}
	return nil
}

func (c *junitStdoutCapture) appendBounded(p []byte) {
	if c.overflowed || len(p) == 0 {
		return
	}
	rem := c.maxBytes - len(c.buf)
	if rem <= 0 {
		c.overflowed = true
		return
	}
	if len(p) > rem {
		c.buf = append(c.buf, p[:rem]...)
		c.overflowed = true
		return
	}
	c.buf = append(c.buf, p...)
}

// Facts parses the captured JUnit XML stream. detected is false when stdout did
// not contain a JUnit XML document. When capture exceeded maxBytes, it fails
// closed with RunnerCompleted=false.
func (c *junitStdoutCapture) Facts() (facts TestRunFacts, parsed bool, detected bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state != junitCaptureXML || !looksLikeJUnitXMLBytes(c.buf) {
		return TestRunFacts{}, false, false
	}
	if c.overflowed {
		return TestRunFacts{RunnerCompleted: false}, false, true
	}
	facts, parsed = parseJUnitFacts(c.buf)
	return facts, parsed, true
}

func isPossibleJUnitPrefix(b []byte) bool {
	return bytes.HasPrefix(junitSuitePrefix, b) || bytes.HasPrefix(junitXMLDeclPrefix, b)
}

func looksLikeJUnitXMLBytes(raw []byte) bool {
	trimmed := bytes.TrimSpace(raw)
	if bytes.HasPrefix(trimmed, junitSuitePrefix) {
		return true
	}
	return bytes.HasPrefix(trimmed, junitXMLDeclPrefix) && bytes.Contains(trimmed, junitSuitePrefix)
}
