package coordinator

import (
	"strconv"
	"strings"
	"unicode/utf16"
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

func (e *ChiefSummaryStreamExtractor) feedFenceHeader(b byte, out *strings.Builder) {
	ticks := countLeadingBackticksAfterSpace(e.initBuf)
	if ticks < 3 {
		if b == '`' {
			e.initBuf = append(e.initBuf, b)
			return
		}
		e.flushBytesAsPlain(e.initBuf, out)
		e.initBuf = e.initBuf[:0]
		e.state = extractPlain
		e.feedPlain(b, out)
		return
	}
	e.initBuf = append(e.initBuf, b)
	if b == '\n' {
		tag := parseFenceTag(e.initBuf)
		if tag == "" || tag == "json" || tag == "vrn-actions" {
			e.state = extractFenceAfterLine
			return
		}
		e.flushBytesAsPlain(e.initBuf, out)
		e.initBuf = e.initBuf[:0]
		e.state = extractPlain
		return
	}
	if len(e.initBuf) > 64 {
		e.flushBytesAsPlain(e.initBuf, out)
		e.initBuf = e.initBuf[:0]
		e.state = extractPlain
	}
}

func (e *ChiefSummaryStreamExtractor) feedFenceAfterLine(b byte, out *strings.Builder) {
	if isJSONSpace(b) {
		e.initBuf = append(e.initBuf, b)
		return
	}
	if b == '{' {
		e.initBuf = e.initBuf[:0]
		e.state = extractJSONSeekKey
		return
	}
	e.flushBytesAsPlain(e.initBuf, out)
	e.initBuf = e.initBuf[:0]
	e.state = extractPlain
	e.feedPlain(b, out)
}

func (e *ChiefSummaryStreamExtractor) feedPlain(b byte, out *strings.Builder) {
	if len(e.fencePending) == 0 && b != '`' {
		e.writeRawByte(out, b)
		return
	}
	e.fencePending = append(e.fencePending, b)
	if b == '\n' && isExactJSONFenceLine(e.fencePending) {
		e.initBuf = append(e.initBuf[:0], e.fencePending...)
		e.fencePending = e.fencePending[:0]
		e.state = extractFenceAfterLine
		return
	}
	if !isPotentialJSONFence(e.fencePending) {
		e.flushBytesAsPlain(e.fencePending, out)
		e.fencePending = e.fencePending[:0]
	}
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

func (e *ChiefSummaryStreamExtractor) feedSummaryString(b byte, out *strings.Builder) bool {
	if e.surrogateStage != 0 {
		return e.feedSurrogateFollow(b, out)
	}
	if e.inHex {
		e.feedHexDigit(b, out)
		return false
	}
	if e.strEsc {
		e.strEsc = false
		e.feedEscapeChar(b, out)
		return false
	}
	if b == '\\' {
		e.flushIncompleteUTF8(out)
		e.strEsc = true
		return false
	}
	if b == '"' {
		e.flushIncompleteUTF8(out)
		e.state = extractDone
		if !e.cardsSignaled {
			e.cardsSignaled = true
			return true
		}
		return false
	}
	e.writeRawByte(out, b)
	return false
}

func (e *ChiefSummaryStreamExtractor) feedSurrogateFollow(b byte, out *strings.Builder) bool {
	switch e.surrogateStage {
	case 1:
		if b == '\\' {
			e.surrogateStage = 2
			return false
		}
		out.WriteRune(utf8.RuneError)
		e.highSurrogate = 0
		e.surrogateStage = 0
		return e.feedSummaryString(b, out)
	case 2:
		if b == 'u' {
			e.hexLen = 0
			e.surrogateStage = 3
			return false
		}
		out.WriteRune(utf8.RuneError)
		e.highSurrogate = 0
		e.surrogateStage = 0
		e.feedEscapeChar(b, out)
		return false
	case 3:
		e.hexBuf[e.hexLen] = b
		e.hexLen++
		if e.hexLen < 4 {
			return false
		}
		val, err := strconv.ParseUint(string(e.hexBuf[:]), 16, 16)
		e.hexLen = 0
		if err != nil {
			out.WriteRune(utf8.RuneError)
			out.WriteRune(utf8.RuneError)
			e.highSurrogate = 0
			e.surrogateStage = 0
			return false
		}
		r2 := rune(val)
		if r2 >= 0xDC00 && r2 <= 0xDFFF {
			out.WriteRune(utf16.DecodeRune(e.highSurrogate, r2))
			e.highSurrogate = 0
			e.surrogateStage = 0
		} else if r2 >= 0xD800 && r2 <= 0xDBFF {
			out.WriteRune(utf8.RuneError)
			e.highSurrogate = r2
			e.surrogateStage = 1
		} else {
			out.WriteRune(utf8.RuneError)
			out.WriteRune(r2)
			e.highSurrogate = 0
			e.surrogateStage = 0
		}
	}
	return false
}

func (e *ChiefSummaryStreamExtractor) feedEscapeChar(b byte, out *strings.Builder) {
	switch b {
	case '"', '\\', '/':
		out.WriteByte(b)
	case 'b':
		out.WriteByte('\b')
	case 'f':
		out.WriteByte('\f')
	case 'n':
		out.WriteByte('\n')
	case 'r':
		out.WriteByte('\r')
	case 't':
		out.WriteByte('\t')
	case 'u':
		e.inHex = true
		e.hexLen = 0
	default:
		out.WriteByte(b)
	}
}

func (e *ChiefSummaryStreamExtractor) feedHexDigit(b byte, out *strings.Builder) {
	e.hexBuf[e.hexLen] = b
	e.hexLen++
	if e.hexLen < 4 {
		return
	}
	e.inHex = false
	val, err := strconv.ParseUint(string(e.hexBuf[:]), 16, 16)
	e.hexLen = 0
	if err != nil {
		out.WriteRune(utf8.RuneError)
		return
	}
	r := rune(val)
	if r >= 0xD800 && r <= 0xDBFF {
		e.highSurrogate = r
		e.surrogateStage = 1
		return
	}
	if r >= 0xDC00 && r <= 0xDFFF {
		out.WriteRune(utf8.RuneError)
		return
	}
	out.WriteRune(r)
}

func (e *ChiefSummaryStreamExtractor) writeRawByte(out *strings.Builder, b byte) {
	if e.utf8Len > 0 {
		if b&0xC0 == 0x80 {
			e.utf8Buf[e.utf8Len] = b
			e.utf8Len++
			if e.utf8Len == e.utf8Need {
				r, _ := utf8.DecodeRune(e.utf8Buf[:e.utf8Len])
				out.WriteRune(r)
				e.utf8Len = 0
				e.utf8Need = 0
			}
			return
		}
		out.WriteRune(utf8.RuneError)
		e.utf8Len = 0
		e.utf8Need = 0
	}
	if b < 0x80 {
		out.WriteByte(b)
		return
	}
	var need int
	switch {
	case b >= 0xC2 && b <= 0xDF:
		need = 2
	case b >= 0xE0 && b <= 0xEF:
		need = 3
	case b >= 0xF0 && b <= 0xF4:
		need = 4
	default:
		out.WriteRune(utf8.RuneError)
		return
	}
	e.utf8Buf[0] = b
	e.utf8Len = 1
	e.utf8Need = need
}

func (e *ChiefSummaryStreamExtractor) flushIncompleteUTF8(out *strings.Builder) {
	if e.utf8Len > 0 {
		out.WriteRune(utf8.RuneError)
		e.utf8Len = 0
		e.utf8Need = 0
	}
}

func (e *ChiefSummaryStreamExtractor) flushBytesAsPlain(bs []byte, out *strings.Builder) {
	for _, b := range bs {
		e.writeRawByte(out, b)
	}
}

func isJSONSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

func countLeadingBackticksAfterSpace(bs []byte) int {
	i := 0
	for i < len(bs) && isJSONSpace(bs[i]) {
		i++
	}
	ticks := 0
	for i < len(bs) && bs[i] == '`' {
		ticks++
		i++
	}
	return ticks
}

func parseFenceTag(bs []byte) string {
	s := strings.TrimSpace(string(bs))
	s = strings.TrimPrefix(s, "```")
	return strings.ToLower(strings.TrimSpace(s))
}

func isPotentialJSONFence(bs []byte) bool {
	if len(bs) == 0 || len(bs) > 24 {
		return false
	}
	ticks := 0
	for ticks < len(bs) && ticks < 3 && bs[ticks] == '`' {
		ticks++
	}
	if ticks < len(bs) && ticks < 3 {
		return false
	}
	if ticks < 3 {
		return true
	}
	rest := strings.ToLower(strings.TrimLeft(string(bs[3:]), " \t"))
	rest = strings.TrimRight(rest, " \t\r")
	return strings.HasPrefix("json", rest) || strings.HasPrefix("vrn-actions", rest)
}

func isExactJSONFenceLine(bs []byte) bool {
	if len(bs) < 4 || bs[0] != '`' || bs[1] != '`' || bs[2] != '`' || bs[len(bs)-1] != '\n' {
		return false
	}
	tag := strings.ToLower(strings.TrimSpace(string(bs[3 : len(bs)-1])))
	return tag == "json" || tag == "vrn-actions"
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
