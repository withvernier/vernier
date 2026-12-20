package coordinator

import (
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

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
