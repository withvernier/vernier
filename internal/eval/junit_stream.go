package eval

import (
	"bytes"
	"sync"
)

// maxJUnitCaptureBytes bounds full JUnit XML stdout capture prior to the 8 KiB
// tail truncation so large reports still produce deterministic FactsV1 while
// preventing unbounded memory growth.
const maxJUnitCaptureBytes = 16 << 20

var (
	junitUTF8BOM     = []byte{0xEF, 0xBB, 0xBF}
	junitRootTagName = []byte("testsuite")
)

type junitCaptureState uint8

const (
	junitCapturePending junitCaptureState = iota
	junitCaptureXML
	junitCaptureIgnored
)

type junitPrologPhase uint8

const (
	prologStart junitPrologPhase = iota
	prologBOM
	prologWhitespace
	prologLT
	prologBang
	prologComment
	prologPI
	prologRootTag
)

// junitStdoutCapture intercepts command stdout prior to tailBuffer truncation
// and buffers complete JUnit XML reports up to maxBytes. It skips a valid XML
// prolog (UTF-8 BOM, whitespace, comments, processing instructions) before
// recognizing <testsuite>/<testsuites>, while ignoring non-XML streams on the
// first non-matching byte without buffering stdout.
type junitStdoutCapture struct {
	mu         sync.Mutex
	maxBytes   int
	state      junitCaptureState
	phase      junitPrologPhase
	aux        int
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

	if c.state == junitCaptureIgnored {
		return origLen, nil
	}
	if c.state == junitCapturePending {
		p = c.sniffPending(p)
		if c.state != junitCaptureXML || len(p) == 0 {
			return origLen, nil
		}
	}
	if c.overflowed {
		return origLen, nil
	}
	c.appendBounded(p)
	return origLen, nil
}

func (c *junitStdoutCapture) sniffPending(p []byte) []byte {
	for i, b := range p {
		if c.stepProlog(b) {
			c.appendBoundedByte(b)
		}
		if c.state == junitCaptureIgnored {
			return nil
		}
		if c.state == junitCaptureXML {
			return p[i+1:]
		}
	}
	return nil
}

func (c *junitStdoutCapture) stepProlog(b byte) bool {
	if c.phase == prologStart {
		if b == junitUTF8BOM[0] {
			c.phase = prologBOM
			c.aux = 1
			return false
		}
		c.phase = prologWhitespace
	}
	switch c.phase {
	case prologBOM:
		return c.stepPrologBOM(b)
	case prologWhitespace:
		return c.stepPrologWhitespace(b)
	case prologLT:
		return c.stepPrologLT(b)
	case prologBang:
		return c.stepPrologBang(b)
	case prologComment:
		return c.stepPrologComment(b)
	case prologPI:
		return c.stepPrologPI(b)
	case prologRootTag:
		return c.stepPrologRootTag(b)
	default:
		c.reject()
		return false
	}
}

func (c *junitStdoutCapture) stepPrologBOM(b byte) bool {
	if b != junitUTF8BOM[c.aux] {
		c.reject()
		return false
	}
	c.aux++
	if c.aux == len(junitUTF8BOM) {
		c.phase = prologWhitespace
		c.aux = 0
	}
	return false
}

func (c *junitStdoutCapture) stepPrologWhitespace(b byte) bool {
	if isXMLSpace(b) {
		return len(c.buf) > 0
	}
	if b == '<' {
		c.phase = prologLT
		c.aux = 0
		return true
	}
	c.reject()
	return false
}

func (c *junitStdoutCapture) stepPrologLT(b byte) bool {
	switch b {
	case '?':
		c.phase = prologPI
		c.aux = 0
	case '!':
		c.phase = prologBang
		c.aux = 0
	case junitRootTagName[0]:
		c.phase = prologRootTag
		c.aux = 1
	default:
		c.reject()
		return false
	}
	return true
}

func (c *junitStdoutCapture) stepPrologBang(b byte) bool {
	if b != '-' {
		c.reject()
		return false
	}
	c.aux++
	if c.aux == 2 {
		c.phase = prologComment
		c.aux = 0
	}
	return true
}

func (c *junitStdoutCapture) stepPrologComment(b byte) bool {
	switch {
	case b == '-':
		if c.aux < 2 {
			c.aux++
		}
	case b == '>' && c.aux == 2:
		c.phase = prologWhitespace
		c.aux = 0
	default:
		c.aux = 0
	}
	return true
}

func (c *junitStdoutCapture) stepPrologPI(b byte) bool {
	switch {
	case b == '?':
		c.aux = 1
	case b == '>' && c.aux == 1:
		c.phase = prologWhitespace
		c.aux = 0
	default:
		c.aux = 0
	}
	return true
}

func (c *junitStdoutCapture) stepPrologRootTag(b byte) bool {
	if c.aux < len(junitRootTagName) {
		if b != junitRootTagName[c.aux] {
			c.reject()
			return false
		}
		c.aux++
		return true
	}
	if c.aux == len(junitRootTagName) && b == 's' {
		c.aux++
		return true
	}
	if isJUnitTagDelim(b) {
		c.state = junitCaptureXML
		return true
	}
	c.reject()
	return false
}

func (c *junitStdoutCapture) reject() {
	c.state = junitCaptureIgnored
	c.buf = nil
	c.overflowed = false
}

func (c *junitStdoutCapture) appendBoundedByte(b byte) {
	if c.overflowed {
		return
	}
	if len(c.buf) >= c.maxBytes {
		c.overflowed = true
		return
	}
	c.buf = append(c.buf, b)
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
	if !c.isDetectedLocked() {
		return TestRunFacts{}, false, false
	}
	if c.overflowed {
		return TestRunFacts{RunnerCompleted: false}, false, true
	}
	if !looksLikeJUnitXMLBytes(c.buf) {
		return TestRunFacts{}, false, false
	}
	facts, parsed = parseJUnitFacts(c.buf)
	return facts, parsed, true
}

func (c *junitStdoutCapture) isDetectedLocked() bool {
	if c.state == junitCaptureXML {
		return true
	}
	return c.state == junitCapturePending &&
		c.phase == prologRootTag &&
		c.aux >= len(junitRootTagName)
}

func looksLikeJUnitXMLBytes(raw []byte) bool {
	return hasJUnitXMLProlog(bytes.TrimPrefix(raw, junitUTF8BOM))
}

func isXMLSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

func isJUnitTagDelim(b byte) bool {
	return isXMLSpace(b) || b == '>' || b == '/'
}
