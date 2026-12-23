package openspec

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Issue описывает структурную или семантическую ошибку валидации OpenSpec Markdown.
type Issue struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

func (i Issue) String() string {
	return fmt.Sprintf("%s: %s", i.Path, i.Message)
}

// MergeSpecResult описывает результат семантического 3-way слияния базовой спецификации OpenSpec.
type MergeSpecResult struct {
	Merged          string   `json:"merged"`
	Clean           bool     `json:"clean"`
	Conflicts       []string `json:"conflicts,omitempty"`
	AddedFromOurs   []string `json:"added_from_ours,omitempty"`
	AddedFromTheirs []string `json:"added_from_theirs,omitempty"`
}

type reqBlock struct {
	Key   string
	Title string
	Body  string
}

type parsedBaselineSpec struct {
	heading    string
	preamble   string
	reqs       []reqBlock
	byKey      map[string]reqBlock
	duplicates []string
}

type fenceTracker struct {
	inFence  bool
	fenceCh  byte
	fenceLen int
}

var (
	reDeltaHeading = regexp.MustCompile(`^##\s+(ADDED|MODIFIED|REMOVED)\s+Requirements\s*$`)
	reReqHeading   = regexp.MustCompile(`^###\s+Requirement:\s+(.+?)\s*$`)
)

// ValidateSpecMarkdown проверяет OpenSpec Markdown с помощью локального валидатора
// requirements (baseline при isDelta=false, delta при isDelta=true).
func ValidateSpecMarkdown(relPath, content string, isDelta bool) []Issue {
	relPath = strings.TrimSpace(relPath)
	if !utf8.ValidString(content) || strings.ContainsRune(content, 0) {
		return []Issue{{Path: relPath, Message: "нужен текст UTF-8"}}
	}
	if _, err := requirements(File{Path: relPath, Body: content}, isDelta, nil); err != nil {
		msg := err.Error()
		if relPath != "" {
			msg = strings.TrimPrefix(msg, relPath+": ")
		}
		return []Issue{{Path: relPath, Message: msg}}
	}
	return nil
}

// ParseBaselineSpecCapability проверяет, что относительный путь имеет строгий вид
// openspec/specs/<capability>/spec.md, и возвращает имя capability.
func ParseBaselineSpecCapability(relSlash string) (string, bool) {
	raw := strings.ReplaceAll(strings.TrimSpace(relSlash), "\\", "/")
	if raw == "" || strings.HasPrefix(raw, "/") {
		return "", false
	}
	for _, seg := range strings.Split(raw, "/") {
		if seg == ".." {
			return "", false
		}
	}
	p := strings.TrimPrefix(path.Clean(raw), "./")
	rest, ok := strings.CutPrefix(p, "openspec/specs/")
	if !ok {
		return "", false
	}
	capName, ok := strings.CutSuffix(rest, "/spec.md")
	if !ok || !isSafeCapabilityName(capName) {
		return "", false
	}
	return capName, true
}

func isSafeCapabilityName(capName string) bool {
	if capName == "" || capName == "." || capName == ".." || strings.ContainsAny(capName, `/\`) {
		return false
	}
	for _, r := range capName {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func normalizeReqKey(name string) string {
	return strings.TrimSpace(name)
}

func normalizeSpecBlock(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
}

func mergeThreeWayText(base, ours, theirs string) (string, bool) {
	if ours == theirs {
		return ours, true
	}
	if ours == base {
		return theirs, true
	}
	if theirs == base {
		return ours, true
	}
	return "", false
}

// MergeBaselineSpec3Way выполняет детерминированное семантическое 3-way слияние
// базовой спецификации openspec/specs/<capName>/spec.md по блокам `### Requirement:`.
func MergeBaselineSpec3Way(base, ours, theirs, capName string) (MergeSpecResult, error) {
	capName = strings.TrimSpace(capName)
	if !isSafeCapabilityName(capName) {
		return MergeSpecResult{}, errors.New("capability name is required")
	}

	if res, deleted := checkBaselineFileDeletion(base, ours, theirs); deleted {
		return res, nil
	}

	baseDoc := parseBaselineSpecDoc(base)
	oursDoc := parseBaselineSpecDoc(ours)
	theirsDoc := parseBaselineSpecDoc(theirs)

	var conflicts []string
	conflicts = appendDuplicateConflicts(conflicts, baseDoc.duplicates, oursDoc.duplicates, theirsDoc.duplicates)
	mergedHeading, ok := mergeThreeWayText(baseDoc.heading, oursDoc.heading, theirsDoc.heading)
	if !ok {
		conflicts = append(conflicts, "heading")
	}
	if mergedHeading == "" {
		mergedHeading = "# Capability: " + capName
	}

	mergedPreamble, ok := mergeThreeWayText(baseDoc.preamble, oursDoc.preamble, theirsDoc.preamble)
	if !ok {
		conflicts = append(conflicts, "preamble")
	}

	mergedReqs, addedOurs, addedTheirs, reqConflicts := mergeRequirementBlocks(baseDoc, oursDoc, theirsDoc)
	conflicts = append(conflicts, reqConflicts...)
	if len(conflicts) > 0 {
		return MergeSpecResult{
			Clean:           false,
			Conflicts:       conflicts,
			AddedFromOurs:   addedOurs,
			AddedFromTheirs: addedTheirs,
		}, nil
	}

	merged := renderBaselineSpec(mergedHeading, mergedPreamble, mergedReqs)
	specPath := "openspec/specs/" + capName + "/spec.md"
	if issues := ValidateSpecMarkdown(specPath, merged, false); len(issues) > 0 {
		return MergeSpecResult{
			Merged:          merged,
			Clean:           false,
			Conflicts:       []string{"openspec validation: " + issues[0].Message},
			AddedFromOurs:   addedOurs,
			AddedFromTheirs: addedTheirs,
		}, nil
	}

	return MergeSpecResult{
		Merged:          merged,
		Clean:           true,
		AddedFromOurs:   addedOurs,
		AddedFromTheirs: addedTheirs,
	}, nil
}

func checkBaselineFileDeletion(base, ours, theirs string) (MergeSpecResult, bool) {
	baseNorm := normalizeSpecBlock(base)
	oursNorm := normalizeSpecBlock(ours)
	theirsNorm := normalizeSpecBlock(theirs)
	if baseNorm == "" || (oursNorm != "" && theirsNorm != "") {
		return MergeSpecResult{}, false
	}
	switch {
	case oursNorm == "" && theirsNorm != "" && theirsNorm != baseNorm:
		return MergeSpecResult{
			Clean:     false,
			Conflicts: []string{"file deleted in ours vs modified in theirs"},
		}, true
	case theirsNorm == "" && oursNorm != "" && oursNorm != baseNorm:
		return MergeSpecResult{
			Clean:     false,
			Conflicts: []string{"file deleted in theirs vs modified in ours"},
		}, true
	default:
		return MergeSpecResult{
			Clean:     false,
			Conflicts: []string{"file deleted"},
		}, true
	}
}

func mergeRequirementBlocks(baseDoc, oursDoc, theirsDoc parsedBaselineSpec) (merged []reqBlock, addedOurs, addedTheirs, conflicts []string) {
	seen := make(map[string]bool, len(oursDoc.reqs)+len(theirsDoc.reqs)+len(baseDoc.reqs))

	// 1. Уцелевшие и добавленные требования в порядке ours.
	for _, oReq := range oursDoc.reqs {
		seen[oReq.Key] = true
		block, added, conflict := mergeOursRequirement(oReq, baseDoc, theirsDoc)
		if conflict != "" {
			conflicts = append(conflicts, conflict)
			continue
		}
		if block != nil {
			merged = append(merged, *block)
		}
		if added {
			addedOurs = append(addedOurs, oReq.Title)
		}
	}

	// 2. Требования из base, удалённые в ours.
	for _, bReq := range baseDoc.reqs {
		if seen[bReq.Key] {
			continue
		}
		seen[bReq.Key] = true
		tReq, inTheirs := theirsDoc.byKey[bReq.Key]
		if !inTheirs {
			continue
		}
		if normalizeSpecBlock(tReq.Body) != normalizeSpecBlock(bReq.Body) {
			conflicts = append(conflicts, bReq.Title)
		}
	}

	// 3. Требования, добавленные только в theirs (в их порядке из theirs).
	for _, tReq := range theirsDoc.reqs {
		if seen[tReq.Key] {
			continue
		}
		seen[tReq.Key] = true
		merged = append(merged, tReq)
		addedTheirs = append(addedTheirs, tReq.Title)
	}
	return merged, addedOurs, addedTheirs, conflicts
}

func mergeOursRequirement(oReq reqBlock, baseDoc, theirsDoc parsedBaselineSpec) (*reqBlock, bool, string) {
	bReq, inBase := baseDoc.byKey[oReq.Key]
	tReq, inTheirs := theirsDoc.byKey[oReq.Key]
	oBody := normalizeSpecBlock(oReq.Body)

	if inBase {
		bBody := normalizeSpecBlock(bReq.Body)
		if !inTheirs {
			if oBody != bBody {
				return nil, false, oReq.Title
			}
			return nil, false, ""
		}
		tBody := normalizeSpecBlock(tReq.Body)
		switch {
		case oBody == tBody, tBody == bBody:
			return &oReq, false, ""
		case oBody == bBody:
			return &tReq, false, ""
		default:
			return nil, false, oReq.Title
		}
	}

	if !inTheirs {
		return &oReq, true, ""
	}
	if oBody == normalizeSpecBlock(tReq.Body) {
		return &oReq, false, ""
	}
	return nil, false, oReq.Title
}

func renderBaselineSpec(heading, preamble string, reqs []reqBlock) string {
	var out strings.Builder
	out.WriteString(strings.TrimSpace(heading))
	if preamble != "" {
		out.WriteString("\n\n")
		out.WriteString(preamble)
	}
	out.WriteString("\n\n## Requirements\n")
	for _, r := range reqs {
		out.WriteString("\n")
		out.WriteString(strings.TrimSpace(r.Body))
		out.WriteString("\n")
	}
	return out.String()
}

func parseBaselineSpecDoc(content string) parsedBaselineSpec {
	var heading string
	hasHeading := false
	var preambleLines []string
	var reqs []reqBlock
	var duplicates []string
	if strings.TrimSpace(content) != "" {
		applySpecSections(&heading, &hasHeading, &preambleLines, &reqs, &duplicates, content, true)
	}
	byKey := make(map[string]reqBlock, len(reqs))
	for _, r := range reqs {
		byKey[r.Key] = r
	}
	return parsedBaselineSpec{
		heading:    strings.TrimSpace(heading),
		preamble:   normalizeSpecBlock(strings.Join(preambleLines, "\n")),
		reqs:       reqs,
		byKey:      byKey,
		duplicates: duplicates,
	}
}

func appendDuplicateConflicts(conflicts []string, lists ...[]string) []string {
	seen := make(map[string]bool)
	for _, list := range lists {
		for _, title := range list {
			key := normalizeReqKey(title)
			if seen[key] {
				continue
			}
			seen[key] = true
			conflicts = append(conflicts, "duplicate requirement: "+title)
		}
	}
	return conflicts
}

func applySpecSections(heading *string, hasHeading *bool, preamble *[]string, reqs *[]reqBlock, duplicates *[]string, content string, capturePreamble bool) {
	if strings.TrimSpace(content) == "" {
		return
	}
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")

	mode := "ADD"
	var fence fenceTracker
	inPreamble := false
	var curName string
	var curLines []string

	flushReq := func() {
		if curName == "" {
			return
		}
		upsertReqBlock(reqs, duplicates, mode, curName, strings.TrimSpace(strings.Join(curLines, "\n")))
		curName = ""
		curLines = nil
	}
	appendBodyLine := func(rawLine string) {
		if curName != "" {
			curLines = append(curLines, rawLine)
		} else if inPreamble && preamble != nil {
			*preamble = append(*preamble, rawLine)
		}
	}

	for _, rawLine := range lines {
		trimmed := strings.TrimSpace(rawLine)
		if fence.step(trimmed) {
			appendBodyLine(rawLine)
			continue
		}
		switch {
		case strings.HasPrefix(trimmed, "# ") && !strings.HasPrefix(trimmed, "## "):
			flushReq()
			mode = "ADD"
			if hasHeading != nil && !*hasHeading && heading != nil {
				*heading = trimmed
				*hasHeading = true
				inPreamble = capturePreamble
			} else {
				inPreamble = false
			}
		case reDeltaHeading.MatchString(trimmed):
			flushReq()
			inPreamble = false
			mode = deltaHeadingMode(trimmed)
		case strings.EqualFold(trimmed, "## Requirements"):
			flushReq()
			inPreamble = false
			mode = "ADD"
		case strings.HasPrefix(trimmed, "## "):
			flushReq()
			mode = "ADD"
			inPreamble = capturePreamble
			if inPreamble && preamble != nil {
				*preamble = append(*preamble, rawLine)
			}
		case reReqHeading.MatchString(trimmed):
			flushReq()
			inPreamble = false
			m := reReqHeading.FindStringSubmatch(trimmed)
			curName = strings.TrimSpace(m[1])
			curLines = []string{trimmed}
		default:
			appendBodyLine(rawLine)
		}
	}
	flushReq()
}

func deltaHeadingMode(trimmed string) string {
	m := reDeltaHeading.FindStringSubmatch(trimmed)
	if len(m) != 2 {
		return "ADD"
	}
	switch m[1] {
	case "MODIFIED":
		return "MODIFY"
	case "REMOVED":
		return "REMOVE"
	default:
		return "ADD"
	}
}

func upsertReqBlock(reqs *[]reqBlock, duplicates *[]string, mode, title, body string) {
	key := normalizeReqKey(title)
	idx := -1
	for i, r := range *reqs {
		if r.Key == key {
			idx = i
			break
		}
	}
	if mode == "REMOVE" {
		if idx >= 0 {
			*reqs = append((*reqs)[:idx], (*reqs)[idx+1:]...)
		}
		return
	}
	block := reqBlock{Key: key, Title: title, Body: body}
	if idx >= 0 {
		if mode == "ADD" {
			if duplicates != nil {
				*duplicates = append(*duplicates, title)
			}
			return
		}
		(*reqs)[idx] = block
		return
	}
	*reqs = append(*reqs, block)
}

func (f *fenceTracker) step(trimmed string) bool {
	if f.inFence {
		if isFenceClose(trimmed, f.fenceCh, f.fenceLen) {
			f.inFence = false
			f.fenceCh = 0
			f.fenceLen = 0
		}
		return true
	}
	if ch, n, ok := parseFenceOpen(trimmed); ok {
		f.inFence = true
		f.fenceCh = ch
		f.fenceLen = n
		return true
	}
	return false
}

func parseFenceOpen(trimmed string) (byte, int, bool) {
	if len(trimmed) < 3 {
		return 0, 0, false
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0, false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, false
	}
	if ch == '`' && strings.ContainsRune(trimmed[n:], '`') {
		return 0, 0, false
	}
	return ch, n, true
}

func isFenceClose(trimmed string, openCh byte, openLen int) bool {
	if len(trimmed) < openLen || trimmed[0] != openCh {
		return false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == openCh {
		n++
	}
	if n < openLen {
		return false
	}
	return strings.TrimSpace(trimmed[n:]) == ""
}
