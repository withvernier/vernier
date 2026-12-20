package coordinator

import "strings"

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
