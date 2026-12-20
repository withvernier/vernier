package coordinator

import (
	"strings"
	"unicode/utf8"
)

type extractState uint8

const (
	extractInit extractState = iota
	extractFenceHeader
	extractFenceAfterLine
	extractPlain
	extractJSONSeekKey
	extractJSONReadKey
	extractJSONAfterKey
	extractJSONValueStart
	extractJSONSkipValue
	extractSummaryString
	extractDone
)

// ChiefSummaryStreamExtractor incrementally extracts the decoded turn_summary
// Markdown text from streaming Chief Coordinator output (bare JSON, fenced JSON,
// fenced vrn-actions, or plain prose) while suppressing JSON scaffolding.
type ChiefSummaryStreamExtractor struct {
	state         extractState
	initBuf       []byte
	fencePending  []byte
	keyBuf        []byte
	currentKey    string
	keyEsc        bool
	skipInStr     bool
	skipEsc       bool
	skipDepth     int
	skipPrimitive bool

	strEsc         bool
	inHex          bool
	hexBuf         [4]byte
	hexLen         int
	highSurrogate  rune
	surrogateStage uint8 // 0=none, 1=expect \, 2=expect u, 3=reading 4 hex digits

	utf8Buf  [4]byte
	utf8Len  int
	utf8Need int

	cardsSignaled bool
	lastSnapshot  string
}

// NewChiefSummaryStreamExtractor creates a ready-to-use ChiefSummaryStreamExtractor.
func NewChiefSummaryStreamExtractor() *ChiefSummaryStreamExtractor {
	return &ChiefSummaryStreamExtractor{state: extractInit}
}

// Reset clears extractor state for reuse on a new turn.
func (e *ChiefSummaryStreamExtractor) Reset() {
	*e = ChiefSummaryStreamExtractor{state: extractInit}
}

// Feed consumes the next incremental chunk and returns decoded Markdown text delta
// plus enteringCards=true once immediately after the turn_summary string closes.
func (e *ChiefSummaryStreamExtractor) Feed(chunk string) (string, bool) {
	if chunk == "" || e.state == extractDone {
		return "", false
	}
	var out strings.Builder
	enteringCards := false
	for i := 0; i < len(chunk); i++ {
		if e.feedByte(chunk[i], &out) {
			enteringCards = true
		}
	}
	return out.String(), enteringCards
}

// FeedSnapshot consumes a cumulative text snapshot (such as Codex item.updated or
// Claude assistant blocks) and feeds only the unseen suffix without duplicating text.
func (e *ChiefSummaryStreamExtractor) FeedSnapshot(fullText string) (string, bool) {
	if fullText == "" || e.state == extractDone {
		return "", false
	}
	if e.lastSnapshot != "" {
		if fullText == e.lastSnapshot {
			return "", false
		}
		if strings.HasPrefix(fullText, e.lastSnapshot) {
			delta := fullText[len(e.lastSnapshot):]
			e.lastSnapshot = fullText
			return e.Feed(delta)
		}
		// New unrelated message block after plain commentary: if it begins with JSON or
		// a fence, reset into init detection while preserving cardsSignaled.
		trimmed := strings.TrimSpace(fullText)
		if e.state == extractPlain && (strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "```")) {
			signaled := e.cardsSignaled
			e.Reset()
			e.cardsSignaled = signaled
			e.lastSnapshot = fullText
			return e.Feed(fullText)
		}
		// Fallback for non-prefix snapshots: skip common prefix bytes.
		common := commonPrefixLen(e.lastSnapshot, fullText)
		e.lastSnapshot = fullText
		return e.Feed(fullText[common:])
	}
	e.lastSnapshot = fullText
	return e.Feed(fullText)
}

func (e *ChiefSummaryStreamExtractor) feedByte(b byte, out *strings.Builder) bool {
	switch e.state {
	case extractInit:
		e.feedInit(b, out)
	case extractFenceHeader:
		e.feedFenceHeader(b, out)
	case extractFenceAfterLine:
		e.feedFenceAfterLine(b, out)
	case extractPlain:
		e.feedPlain(b, out)
	case extractJSONSeekKey:
		e.feedJSONSeekKey(b)
	case extractJSONReadKey:
		e.feedJSONReadKey(b)
	case extractJSONAfterKey:
		e.feedJSONAfterKey(b)
	case extractJSONValueStart:
		e.feedJSONValueStart(b)
	case extractJSONSkipValue:
		e.feedJSONSkipValue(b)
	case extractSummaryString:
		return e.feedSummaryString(b, out)
	}
	return false
}

func (e *ChiefSummaryStreamExtractor) feedInit(b byte, out *strings.Builder) {
	if isJSONSpace(b) {
		e.initBuf = append(e.initBuf, b)
		return
	}
	if b == '{' {
		e.initBuf = e.initBuf[:0]
		e.state = extractJSONSeekKey
		return
	}
	if b == '`' {
		e.initBuf = append(e.initBuf, b)
		e.state = extractFenceHeader
		return
	}
	e.flushBytesAsPlain(e.initBuf, out)
	e.initBuf = e.initBuf[:0]
	e.state = extractPlain
	e.feedPlain(b, out)
}

func (e *ChiefSummaryStreamExtractor) feedJSONSeekKey(b byte) {
	if isJSONSpace(b) || b == ',' {
		return
	}
	if b == '"' {
		e.keyBuf = e.keyBuf[:0]
		e.keyEsc = false
		e.state = extractJSONReadKey
		return
	}
	e.state = extractDone
}

func (e *ChiefSummaryStreamExtractor) feedJSONReadKey(b byte) {
	if e.keyEsc {
		if len(e.keyBuf) < 64 {
			e.keyBuf = append(e.keyBuf, b)
		}
		e.keyEsc = false
		return
	}
	if b == '\\' {
		e.keyEsc = true
		return
	}
	if b == '"' {
		e.currentKey = string(e.keyBuf)
		e.state = extractJSONAfterKey
		return
	}
	if len(e.keyBuf) < 64 {
		e.keyBuf = append(e.keyBuf, b)
	}
}

func (e *ChiefSummaryStreamExtractor) feedJSONAfterKey(b byte) {
	if isJSONSpace(b) {
		return
	}
	if b == ':' {
		e.state = extractJSONValueStart
		return
	}
	e.state = extractDone
}

func (e *ChiefSummaryStreamExtractor) feedJSONValueStart(b byte) {
	if isJSONSpace(b) {
		return
	}
	if e.currentKey == "turn_summary" && b == '"' {
		e.strEsc = false
		e.inHex = false
		e.hexLen = 0
		e.highSurrogate = 0
		e.surrogateStage = 0
		e.utf8Len = 0
		e.utf8Need = 0
		e.state = extractSummaryString
		return
	}
	e.skipInStr = false
	e.skipEsc = false
	e.skipDepth = 0
	e.skipPrimitive = false
	switch b {
	case '"':
		e.skipInStr = true
	case '{', '[':
		e.skipDepth = 1
	default:
		e.skipPrimitive = true
	}
	e.state = extractJSONSkipValue
}

func (e *ChiefSummaryStreamExtractor) feedJSONSkipValue(b byte) {
	if e.skipInStr {
		if e.skipEsc {
			e.skipEsc = false
			return
		}
		if b == '\\' {
			e.skipEsc = true
			return
		}
		if b == '"' {
			e.skipInStr = false
			if e.skipDepth == 0 {
				e.state = extractJSONSeekKey
			}
		}
		return
	}
	if e.skipDepth > 0 {
		switch b {
		case '"':
			e.skipInStr = true
		case '{', '[':
			e.skipDepth++
		case '}', ']':
			e.skipDepth--
			if e.skipDepth == 0 {
				e.state = extractJSONSeekKey
			}
		}
		return
	}
	if e.skipPrimitive {
		if b == ',' || isJSONSpace(b) {
			e.state = extractJSONSeekKey
		} else if b == '}' {
			e.state = extractDone
		}
	}
}

func isJSONSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

func commonPrefixLen(a, b string) int {
	n := min(len(a), len(b))
	i := 0
	for i < n && a[i] == b[i] {
		i++
	}
	for i > 0 && i < len(b) && !utf8.RuneStart(b[i]) {
		i--
	}
	return i
}
