package pgops

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

type sqlLexState int

const (
	sqlStateNormal sqlLexState = iota
	sqlStateSingleQuote
	sqlStateEscapeQuote
	sqlStateDoubleQuote
	sqlStateDollarQuote
	sqlStateBlockComment
)

type dumpSafetyScanner struct {
	state             sqlLexState
	blockCommentDepth int
	dollarTag         string
	inCopy            bool
	sawRestrict       bool
	inRestrict        bool
	restrictKey       string
	lineNum           int

	stmtStarted    bool
	parenDepth     int
	firstWord      string
	headWords      [4]string
	headCount      int
	prevWord       string
	lastWord       string
	hasProgramWord bool
	hasToWord      bool
	stmtHasQuote   bool

	lineBuf     bytes.Buffer
	err         error
	stripWriter io.Writer
}

func newDumpSafetyScanner(stripWriter io.Writer) *dumpSafetyScanner {
	return &dumpSafetyScanner{stripWriter: stripWriter}
}

// ValidateBackupDumpSQL verifies that a plain SQL dump contains no unsafe psql
// meta-commands, unmanaged \restrict/\unrestrict directives, or non-stdin COPY commands.
func ValidateBackupDumpSQL(dump []byte) error {
	s := newDumpSafetyScanner(nil)
	_, _ = s.Write(dump)
	return s.Finish()
}

// ValidateBackupDumpFile streams a dump file from disk and validates it with ValidateBackupDumpSQL rules.
func ValidateBackupDumpFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("чтение дампа для проверки безопасности: %w", err)
	}
	defer func() { _ = f.Close() }()
	s := newDumpSafetyScanner(nil)
	if _, err := io.Copy(s, f); err != nil {
		return fmt.Errorf("чтение дампа для проверки безопасности: %w", err)
	}
	return s.Finish()
}

func stripClientRestrictAndValidate(dump []byte) ([]byte, error) {
	var cleaned bytes.Buffer
	cleaned.Grow(len(dump))
	s := newDumpSafetyScanner(&cleaned)
	_, _ = s.Write(dump)
	if err := s.Finish(); err != nil {
		return nil, err
	}
	return cleaned.Bytes(), nil
}

func resolveRestrictedPGRestoreClient(ctx context.Context, primaryBin string) (string, error) {
	server, err := probePGVersion(ctx, primaryBin, "postgres")
	if err != nil {
		return "", err
	}
	requirement := fmt.Sprintf("PostgreSQL %d или новее с поддержкой \\restrict", server.major)
	return findPGClient(ctx, primaryBin, "psql", server.major, requirement, func(version pgVersion) bool {
		return version.major >= server.major && version.supportsRestrict()
	})
}

func generateRestrictKey() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("генерация ключа \\restrict: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

func buildRestrictedRestoreScript(dumpData []byte, extensionSQL string) (*bytes.Buffer, error) {
	cleanedDump, err := stripClientRestrictAndValidate(dumpData)
	if err != nil {
		return nil, err
	}
	restrictKey, err := generateRestrictKey()
	if err != nil {
		return nil, err
	}
	var script bytes.Buffer
	script.Grow(len(cleanedDump) + len(extensionSQL) + 256)
	script.WriteString("\\restrict " + restrictKey + "\n")
	script.WriteString("DROP SCHEMA IF EXISTS ctx_next CASCADE;\n")
	WriteSchemaDump(&script, cleanedDump, extensionSQL)
	if !bytes.HasSuffix(script.Bytes(), []byte("\n")) {
		script.WriteByte('\n')
	}
	script.WriteString("\\unrestrict " + restrictKey + "\n")
	return &script, nil
}

func (s *dumpSafetyScanner) Write(p []byte) (int, error) {
	if s.err != nil {
		return len(p), nil
	}
	rem := p
	for len(rem) > 0 {
		nl := bytes.IndexByte(rem, '\n')
		if nl < 0 {
			s.lineBuf.Write(rem)
			break
		}
		chunk := rem[:nl+1]
		rem = rem[nl+1:]
		if s.lineBuf.Len() == 0 {
			if err := s.processLine(chunk); err != nil {
				s.err = err
				return len(p), nil
			}
			continue
		}
		s.lineBuf.Write(chunk)
		err := s.processLine(s.lineBuf.Bytes())
		s.lineBuf.Reset()
		if err != nil {
			s.err = err
			return len(p), nil
		}
	}
	return len(p), nil
}

func (s *dumpSafetyScanner) Finish() error {
	if s.err != nil {
		return s.err
	}
	if s.lineBuf.Len() > 0 {
		err := s.processLine(s.lineBuf.Bytes())
		s.lineBuf.Reset()
		if err != nil {
			s.err = err
			return err
		}
	}
	if s.inCopy {
		s.err = errors.New("дамп содержит незавершённый блок COPY ... FROM stdin")
		return s.err
	}
	if s.state != sqlStateNormal {
		s.err = errors.New("дамп содержит незавершённую SQL-строку или комментарий")
		return s.err
	}
	if s.inRestrict {
		s.err = errors.New("дамп содержит незавершённую директиву \\restrict без парного \\unrestrict")
		return s.err
	}
	return nil
}

func (s *dumpSafetyScanner) processLine(rawLine []byte) error {
	s.lineNum++
	if bytes.IndexByte(rawLine, 0) >= 0 {
		return fmt.Errorf("дамп содержит недопустимый нулевой байт в строке %d", s.lineNum)
	}
	hasNewline := bytes.HasSuffix(rawLine, []byte("\n"))
	lineNoLF := bytes.TrimSuffix(rawLine, []byte("\n"))
	lineNoCR := bytes.TrimSuffix(lineNoLF, []byte("\r"))

	if s.inCopy {
		if string(lineNoCR) == `\.` {
			s.inCopy = false
		}
		return s.writeStripped(rawLine)
	}

	stripped, err := s.scanSQLLine(string(lineNoCR))
	if err != nil {
		return err
	}
	if stripped {
		if hasNewline {
			return s.writeStripped([]byte("\n"))
		}
		return nil
	}
	return s.writeStripped(rawLine)
}

func (s *dumpSafetyScanner) writeStripped(data []byte) error {
	if s.stripWriter == nil || len(data) == 0 {
		return nil
	}
	_, err := s.stripWriter.Write(data)
	return err
}

func (s *dumpSafetyScanner) scanSQLLine(line string) (bool, error) {
	onlyWS := true
	for i := 0; i < len(line); {
		if s.state != sqlStateNormal {
			i = s.advanceNonNormalState(line, i)
			onlyWS = false
			continue
		}
		ch := line[i]
		if isSQLSpace(ch) {
			i++
			continue
		}
		if ch == '-' && i+1 < len(line) && line[i+1] == '-' {
			break
		}
		if s.inCopy {
			return false, fmt.Errorf("дамп содержит недопустимые символы после COPY ... FROM stdin в строке %d", s.lineNum)
		}
		if ch == '\\' {
			if onlyWS && !s.stmtStarted {
				return s.handleMetaCommandLine(strings.TrimSpace(line[i:]))
			}
			return false, fmt.Errorf("дамп содержит недопустимую мета-команду psql в строке %d", s.lineNum)
		}
		next, err := s.advanceNormalToken(line, i)
		if err != nil {
			return false, err
		}
		onlyWS = false
		i = next
	}
	return false, nil
}

func (s *dumpSafetyScanner) advanceNonNormalState(line string, i int) int {
	switch s.state {
	case sqlStateSingleQuote:
		return scanSingleQuoted(line, i, false, &s.state)
	case sqlStateEscapeQuote:
		return scanSingleQuoted(line, i, true, &s.state)
	case sqlStateDoubleQuote:
		return scanDoubleQuoted(line, i, &s.state)
	case sqlStateDollarQuote:
		pos := strings.Index(line[i:], s.dollarTag)
		if pos < 0 {
			return len(line)
		}
		end := i + pos + len(s.dollarTag)
		s.dollarTag = ""
		s.state = sqlStateNormal
		return end
	case sqlStateBlockComment:
		return s.scanBlockComment(line, i)
	default:
		return len(line)
	}
}

func scanSingleQuoted(line string, i int, escapeBackslash bool, state *sqlLexState) int {
	for i < len(line) {
		ch := line[i]
		if escapeBackslash && ch == '\\' {
			if i+1 < len(line) {
				i += 2
				continue
			}
			return len(line)
		}
		if ch == '\'' {
			if i+1 < len(line) && line[i+1] == '\'' {
				i += 2
				continue
			}
			*state = sqlStateNormal
			return i + 1
		}
		i++
	}
	return len(line)
}

func scanDoubleQuoted(line string, i int, state *sqlLexState) int {
	for i < len(line) {
		if line[i] == '"' {
			if i+1 < len(line) && line[i+1] == '"' {
				i += 2
				continue
			}
			*state = sqlStateNormal
			return i + 1
		}
		i++
	}
	return len(line)
}

func (s *dumpSafetyScanner) scanBlockComment(line string, i int) int {
	for i < len(line) {
		if line[i] == '/' && i+1 < len(line) && line[i+1] == '*' {
			s.blockCommentDepth++
			i += 2
			continue
		}
		if line[i] == '*' && i+1 < len(line) && line[i+1] == '/' {
			s.blockCommentDepth--
			i += 2
			if s.blockCommentDepth == 0 {
				s.state = sqlStateNormal
				return i
			}
			continue
		}
		i++
	}
	return len(line)
}

func (s *dumpSafetyScanner) advanceNormalToken(line string, i int) (int, error) {
	ch := line[i]
	if ch == '/' && i+1 < len(line) && line[i+1] == '*' {
		s.state = sqlStateBlockComment
		s.blockCommentDepth = 1
		return i + 2, nil
	}
	if (ch == 'E' || ch == 'e') && i+1 < len(line) && line[i+1] == '\'' {
		s.stmtStarted = true
		s.stmtHasQuote = true
		s.state = sqlStateEscapeQuote
		return i + 2, nil
	}
	if ch == '\'' {
		s.stmtStarted = true
		s.stmtHasQuote = true
		s.state = sqlStateSingleQuote
		return i + 1, nil
	}
	if ch == '"' {
		s.stmtStarted = true
		s.state = sqlStateDoubleQuote
		return i + 1, nil
	}
	if ch == '$' {
		if tag, ok := matchDollarQuoteTag(line[i:]); ok {
			s.stmtStarted = true
			s.stmtHasQuote = true
			s.dollarTag = tag
			s.state = sqlStateDollarQuote
			return i + len(tag), nil
		}
		s.stmtStarted = true
		return i + 1, nil
	}
	if ch == ';' {
		err := s.finishStatement()
		s.resetStatement()
		return i + 1, err
	}
	if isSQLIdentStart(ch) {
		end := i + 1
		for end < len(line) && isSQLIdentPart(line[end]) {
			end++
		}
		s.recordWord(strings.ToLower(line[i:end]))
		return end, nil
	}
	s.stmtStarted = true
	if ch == '(' {
		s.parenDepth++
	} else if ch == ')' && s.parenDepth > 0 {
		s.parenDepth--
	}
	return i + 1, nil
}

func (s *dumpSafetyScanner) recordWord(word string) {
	s.stmtStarted = true
	if s.parenDepth > 0 {
		return
	}
	if s.firstWord == "" {
		s.firstWord = word
	}
	if s.headCount < len(s.headWords) {
		s.headWords[s.headCount] = word
		s.headCount++
	}
	if word == "program" {
		s.hasProgramWord = true
	}
	if word == "to" {
		s.hasToWord = true
	}
	s.prevWord = s.lastWord
	s.lastWord = word
}

func (s *dumpSafetyScanner) finishStatement() error {
	if !s.stmtStarted {
		return nil
	}
	switch s.firstWord {
	case "copy":
		if s.hasProgramWord || s.hasToWord || s.stmtHasQuote || s.prevWord != "from" || s.lastWord != "stdin" {
			return fmt.Errorf("дамп содержит недопустимую команду COPY в строке %d (разрешён только COPY ... FROM stdin)", s.lineNum)
		}
		s.inCopy = true
	case "set":
		if s.isUnsafeStandardConformingStrings() {
			return fmt.Errorf("дамп содержит небезопасное отключение standard_conforming_strings в строке %d", s.lineNum)
		}
	}
	return nil
}

func (s *dumpSafetyScanner) isUnsafeStandardConformingStrings() bool {
	isTarget := (s.headCount >= 2 && s.headWords[1] == "standard_conforming_strings") ||
		(s.headCount >= 3 && (s.headWords[1] == "session" || s.headWords[1] == "local") && s.headWords[2] == "standard_conforming_strings")
	if !isTarget {
		return false
	}
	return s.stmtHasQuote || (s.lastWord != "on" && s.lastWord != "true")
}

func (s *dumpSafetyScanner) resetStatement() {
	s.stmtStarted = false
	s.parenDepth = 0
	s.firstWord = ""
	s.headCount = 0
	s.prevWord = ""
	s.lastWord = ""
	s.hasProgramWord = false
	s.hasToWord = false
	s.stmtHasQuote = false
}

func (s *dumpSafetyScanner) handleMetaCommandLine(trimmed string) (bool, error) {
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return false, fmt.Errorf("дамп содержит недопустимую мета-команду psql в строке %d", s.lineNum)
	}
	cmd := fields[0]
	switch cmd {
	case `\restrict`:
		if len(fields) != 2 || !isValidRestrictKey(fields[1]) {
			return false, fmt.Errorf("дамп содержит некорректную директиву \\restrict в строке %d", s.lineNum)
		}
		if s.sawRestrict {
			return false, fmt.Errorf("дамп содержит повторную директиву \\restrict в строке %d", s.lineNum)
		}
		s.sawRestrict = true
		s.inRestrict = true
		s.restrictKey = fields[1]
		return true, nil
	case `\unrestrict`:
		if len(fields) != 2 || !s.inRestrict || fields[1] != s.restrictKey {
			return false, fmt.Errorf("дамп содержит неуправляемую директиву \\unrestrict в строке %d", s.lineNum)
		}
		s.inRestrict = false
		return true, nil
	default:
		return false, fmt.Errorf("дамп содержит недопустимую мета-команду psql %q в строке %d", cmd, s.lineNum)
	}
}

func isValidRestrictKey(key string) bool {
	if len(key) == 0 || len(key) > 128 {
		return false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func matchDollarQuoteTag(s string) (string, bool) {
	if len(s) < 2 || s[0] != '$' {
		return "", false
	}
	if s[1] == '$' {
		return "$$", true
	}
	if !isDollarTagStart(s[1]) {
		return "", false
	}
	for i := 2; i < len(s); i++ {
		if s[i] == '$' {
			return s[:i+1], true
		}
		if !isDollarTagPart(s[i]) {
			return "", false
		}
	}
	return "", false
}

func isSQLSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\f' || c == '\v'
}

func isSQLIdentStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

func isSQLIdentPart(c byte) bool {
	return isSQLIdentStart(c) || (c >= '0' && c <= '9')
}

func isDollarTagStart(c byte) bool {
	return isSQLIdentStart(c) || c >= 0x80
}

func isDollarTagPart(c byte) bool {
	return isSQLIdentPart(c) || c >= 0x80
}
