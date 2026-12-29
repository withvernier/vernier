package knowledge

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"go.abhg.dev/goldmark/frontmatter"
	"go.yaml.in/yaml/v3"

	"vernier/internal/desk/dbgen"
	"vernier/internal/openspec"
	"vernier/internal/rag"
)

const (
	ZoneConfirmed = "confirmed"
	ZonePrivate   = "private"
	ZoneDerived   = "derived"
)

var (
	universalADRPathRe  = regexp.MustCompile(`^docs/adr/(ADR-[0-9]{4})-[a-z0-9]+(-[a-z0-9]+)*\.md$`)
	universalSpecPathRe = regexp.MustCompile(`^openspec/specs/([a-z0-9]+(-[a-z0-9]+)*)/spec\.md$`)
)

type universalTaskMeta struct {
	code, title, status string
	updatedAt           time.Time
}

type universalStateSnapshot struct {
	Tasks []struct {
		ID, Title, State string
		Number           int64
		ClosedStatus     string `json:"closed_status"`
		ClosedAt         string `json:"closed_at"`
		Parts            []struct{ Key, Text, Body string }
		History          []struct{ At, When string }
	} `json:"tasks"`
	Letters []struct {
		ID                        int64
		Title, Body, Status, Task string
		Private                   bool
		CreatedAt                 string `json:"created_at"`
		Provenance                *struct{ Confidentiality string }
	} `json:"letters"`
	Sources []struct {
		ID          int64
		Title, Body string
	} `json:"sources"`
}

// AddDocuments merges repository, C4 and lexical or hybrid hits.
func (uq *OperatorSearch) AddDocuments(repoDocs map[string]string, scope string, hits []rag.Hit, isRRF bool) {
	for _, h := range hits {
		if rel, matched := strings.CutPrefix(h.URI, scope); matched && rel != "" && !IsUniversalNoisePath(rel) {
			uq.addRepoDocCandidate(rel, repoDocs[rel], h.Abstract, normalizeExternalScore(h.Score, isRRF))
		}
	}
	for rel, body := range repoDocs {
		if IsUniversalNoisePath(rel) || len(body) > MaxLocalSearchDocBytes || !utf8.ValidString(body) {
			continue
		}
		if rel == "openspec/architecture.yaml" {
			uq.collectC4Candidates(body)
		}
		uq.addRepoDocCandidate(rel, body, "", 0)
	}
}

func (uq *OperatorSearch) addCachedDocuments(entry *universalDocsEntry, scope string, hits []rag.Hit, isRRF bool) {
	if entry == nil {
		return
	}
	for _, h := range hits {
		if rel, matched := strings.CutPrefix(h.URI, scope); matched && rel != "" && !IsUniversalNoisePath(rel) {
			uq.addRepoDocCandidate(rel, entry.docs[rel], h.Abstract, normalizeExternalScore(h.Score, isRRF))
		}
	}
	for _, comp := range entry.c4 {
		uq.addHit(comp.hit, comp.meta, universalHitOpts{preferredSnippet: comp.snippet, bodyLower: comp.metaLower})
	}
	for _, doc := range entry.items {
		uq.addHit(doc.hit, doc.body, universalHitOpts{activeChange: doc.activeChange, bodyLower: doc.bodyLower})
	}
}

func (uq *OperatorSearch) collectC4Candidates(archYAML string) {
	for _, comp := range parseUniversalC4(archYAML) {
		uq.addHit(comp.hit, comp.meta, universalHitOpts{preferredSnippet: comp.snippet, bodyLower: comp.metaLower})
	}
}

func parseUniversalC4(archYAML string) []universalCachedC4 {
	var arch openspec.Architecture
	if yaml.Unmarshal([]byte(archYAML), &arch) != nil {
		return nil
	}
	out := make([]universalCachedC4, 0, len(arch.Components))
	for _, comp := range arch.Components {
		if strings.TrimSpace(comp.ID) == "" {
			continue
		}
		meta := strings.Join(append(append([]string{comp.Container}, comp.Capabilities...), comp.Code...), " ")
		snip := comp.Name
		if len(comp.Capabilities) > 0 {
			snip = fmt.Sprintf("capabilities: %s | code: %s", strings.Join(comp.Capabilities, ", "), strings.Join(comp.Code, ", "))
		}
		out = append(out, universalCachedC4{
			hit: UniversalSearchHit{
				Kind: "c4", ID: "c4:" + comp.ID, Code: comp.ID, Title: comp.Name,
				Path: "openspec/architecture.yaml", Status: "active", TargetKind: "c4", TargetID: comp.ID,
			},
			meta:      meta,
			metaLower: strings.ToLower(strings.TrimSpace(meta)),
			snippet:   snip,
		})
	}
	return out
}

func (uq *OperatorSearch) AddState(raw json.RawMessage) {
	var snap universalStateSnapshot
	if json.Unmarshal(raw, &snap) == nil {
		uq.addStateSnapshot(snap)
	}
}

func (uq *OperatorSearch) addStateSnapshot(snap universalStateSnapshot) {
	taskByUUID := uq.appendUniversalTasks(snap)
	uq.appendUniversalLettersAndSources(snap, taskByUUID)
}

func (uq *OperatorSearch) AddZones(rows []dbgen.ZoneListAllRow) {
	for _, z := range rows {
		title := strings.TrimSpace(z.Title)
		if title == "" {
			title = z.EntityKey
		}
		uq.addHit(UniversalSearchHit{
			Kind: "note", ID: fmt.Sprintf("note:%d", z.ID), Code: z.EntityKey, Title: title,
			Status: z.Zone, Private: z.Zone == ZonePrivate,
			TargetKind: "zone", TargetID: fmt.Sprintf("%s:%s:%s", z.Zone, z.EntityType, z.EntityKey),
		}, z.Body, universalHitOpts{})
	}
}

func (uq *OperatorSearch) appendUniversalTasks(snap universalStateSnapshot) map[string]universalTaskMeta {
	taskByUUID := make(map[string]universalTaskMeta, len(snap.Tasks))
	for _, tk := range snap.Tasks {
		code, status := fmt.Sprintf("VRN-%d", tk.Number), "active"
		if isClosedTaskState(tk.ClosedStatus, tk.State) {
			status = "closed"
		}
		updatedAt := parseFlexibleTime(tk.ClosedAt)
		for _, h := range tk.History {
			if t := parseFlexibleTime(h.When); t.After(updatedAt) {
				updatedAt = t
			}
			if t := parseFlexibleTime(h.At); t.After(updatedAt) {
				updatedAt = t
			}
		}
		taskByUUID[tk.ID] = universalTaskMeta{code: code, title: tk.Title, status: status, updatedAt: updatedAt}
		var parts []string
		for _, p := range tk.Parts {
			if p.Text != "" || p.Body != "" {
				parts = append(parts, p.Text+" "+p.Body)
			}
		}
		uq.addHit(UniversalSearchHit{
			Kind: "task", ID: "task:" + code, Code: code, Title: tk.Title,
			Status: status, TargetKind: "task", TargetID: code,
		}, strings.Join(parts, "\n"), universalHitOpts{updatedAt: updatedAt, isTemporal: true})
	}
	return taskByUUID
}

func (uq *OperatorSearch) appendUniversalLettersAndSources(snap universalStateSnapshot, taskByUUID map[string]universalTaskMeta) {
	for _, l := range snap.Letters {
		isPriv := l.Private || (l.Provenance != nil && l.Provenance.Confidentiality == ZonePrivate)
		createdAt := parseFlexibleTime(l.CreatedAt)
		text := l.Title + "\n" + l.Body
		if meta, linked := taskByUUID[l.Task]; linked {
			if meta.updatedAt.After(createdAt) {
				createdAt = meta.updatedAt
			}
			uq.addHit(UniversalSearchHit{
				Kind: "task", ID: "task:" + meta.code, Code: meta.code, Title: meta.title,
				Status: meta.status, Private: isPriv, TargetKind: "task", TargetID: meta.code,
			}, text, universalHitOpts{extraMatch: l.Title, updatedAt: createdAt, isTemporal: true, forceBodySnippet: true})
			continue
		}
		status := "active"
		if isPriv {
			status = ZonePrivate
		}
		uq.addHit(UniversalSearchHit{
			Kind: "note", ID: fmt.Sprintf("note:letter:%d", l.ID), Title: l.Title,
			Status: status, Private: isPriv, TargetKind: "zone", TargetID: fmt.Sprintf("letter:%d", l.ID),
		}, l.Body, universalHitOpts{updatedAt: createdAt, isTemporal: true, forceBodySnippet: true})
	}
	for _, src := range snap.Sources {
		uq.addHit(UniversalSearchHit{
			Kind: "note", ID: fmt.Sprintf("note:source:%d", src.ID), Title: src.Title,
			Status: ZoneConfirmed, TargetKind: "zone", TargetID: fmt.Sprintf("source:%d", src.ID),
		}, src.Body, universalHitOpts{})
	}
}

func (uq *OperatorSearch) AddRAG(rows []dbgen.RagSearchLexicalRow) {
	for _, r := range rows {
		sourceKey, rel := extractRAGSourceAndPath(r.Uri, r.SourceKey)
		if rel == "" || IsUniversalNoisePath(rel) {
			continue
		}
		ext := normalizeExternalScore(r.LexScore, false)
		if IsUniversalCodePath(rel) {
			base, title := path.Base(rel), strings.TrimSpace(r.Title)
			if title == "" {
				title = base
			}
			uq.addHit(UniversalSearchHit{
				Kind: "code", ID: "code:" + rel, Code: base, Title: title,
				Path: rel, Status: "active", TargetKind: "code", TargetID: rel,
			}, r.Content, universalHitOpts{extScore: ext, isTestCode: isUniversalTestPath(rel), forceBodySnippet: true})
			continue
		}
		uq.addRAGDocCandidate(sourceKey, rel, r.Title, r.Content, ext)
	}
}

func buildUniversalCachedDoc(relPath, body string) universalCachedDoc {
	return buildUniversalDoc(relPath, body, true)
}

func buildUniversalDoc(relPath, body string, defaultADRAccepted bool) universalCachedDoc {
	kind, code, title, status, stale, activeChange := "doc", strings.TrimSuffix(path.Base(relPath), path.Ext(relPath)), extractMarkdownTitle(body, relPath), "active", false, false
	if m := universalADRPathRe.FindStringSubmatch(relPath); m != nil {
		kind, code, title = "adr", m[1], extractMarkdownTitle(body, m[1])
		if parsedStatus, parsedStale, ok := parseADRFrontmatterStatus(body); ok {
			status, stale = parsedStatus, parsedStale
		} else if defaultADRAccepted {
			status, stale = "accepted", false
		} else {
			status, stale = "", false
		}
	} else if m := universalSpecPathRe.FindStringSubmatch(relPath); m != nil {
		kind, code, title = "spec", m[1], extractMarkdownTitle(body, m[1])
	} else if strings.HasPrefix(relPath, "openspec/changes/archive/") {
		status, stale = "closed", true
	} else {
		activeChange = strings.HasPrefix(relPath, "openspec/changes/")
	}
	entityID := kind + ":" + relPath
	if (kind == "adr" || kind == "spec") && code != "" {
		entityID = kind + ":" + code
	}
	return universalCachedDoc{
		hit: UniversalSearchHit{
			Kind: kind, ID: entityID, Code: code, Title: title,
			Path: relPath, Status: status, Stale: stale, TargetKind: "doc", TargetID: relPath,
		},
		body:         body,
		bodyLower:    strings.ToLower(strings.TrimSpace(body)),
		activeChange: activeChange,
	}
}

func (uq *OperatorSearch) addRAGDocCandidate(sourceKey, relPath, title, body string, extScore float64) {
	doc := buildUniversalDoc(relPath, body, false)
	if trimmed := strings.TrimSpace(title); trimmed != "" && (doc.hit.Title == relPath || doc.hit.Title == doc.hit.Code) {
		doc.hit.Title = trimmed
	}
	if doc.hit.Kind == "doc" && sourceKey != "" {
		ragURI := "rag://" + sourceKey + "/" + relPath
		doc.hit.ID = "doc:" + ragURI
		doc.hit.TargetID = ragURI
	}
	uq.addHit(doc.hit, body, universalHitOpts{
		preferredSnippet: body,
		bodyLower:        doc.bodyLower,
		extScore:         extScore,
		activeChange:     doc.activeChange,
	})
}

func (uq *OperatorSearch) addRepoDocCandidate(relPath, body, preferredSnippet string, extScore float64) {
	doc := buildUniversalCachedDoc(relPath, body)
	uq.addHit(doc.hit, body, universalHitOpts{
		preferredSnippet: preferredSnippet,
		bodyLower:        doc.bodyLower,
		extScore:         extScore,
		activeChange:     doc.activeChange,
	})
}

var universalFrontmatterParser = goldmark.New(
	goldmark.WithExtensions(&frontmatter.Extender{
		Formats: []frontmatter.Format{{
			Name:  "YAML",
			Delim: '-',
			Unmarshal: func(raw []byte, dst any) error {
				*dst.(*string) = string(raw)
				return nil
			},
		}},
	}),
).Parser()

func extractFrontmatterYAML(body string) (string, bool) {
	norm := strings.ReplaceAll(body, "\r\n", "\n")
	first, rest, ok := strings.Cut(norm, "\n")
	if !ok || strings.TrimSpace(first) != "---" {
		return "", false
	}
	candidate := "---\n" + rest
	if raw, ok := parseUniversalFrontmatter(candidate); ok {
		return raw, true
	}
	if rewritten, ok := rewriteUniversalYAMLDocEnd(candidate); ok {
		return parseUniversalFrontmatter(rewritten)
	}
	return "", false
}

func parseUniversalFrontmatter(candidate string) (string, bool) {
	pc := parser.NewContext()
	universalFrontmatterParser.Parse(text.NewReader([]byte(candidate)), parser.WithContext(pc))
	meta := frontmatter.Get(pc)
	var rawYAML string
	if meta == nil || meta.Decode(&rawYAML) != nil {
		return "", false
	}
	end := len("---\n") + len(rawYAML)
	if end > len(candidate) || (candidate[end:] != "---" && !strings.HasPrefix(candidate[end:], "---\n")) {
		return "", false
	}
	return rawYAML, true
}

func rewriteUniversalYAMLDocEnd(candidate string) (string, bool) {
	pos := len("---\n")
	for pos < len(candidate) {
		rel := strings.IndexByte(candidate[pos:], '\n')
		end := len(candidate)
		if rel >= 0 {
			end = pos + rel
		}
		if strings.TrimSpace(candidate[pos:end]) == "..." {
			return candidate[:pos] + "---" + candidate[end:], true
		}
		if rel < 0 {
			break
		}
		pos = end + 1
	}
	return "", false
}

func parseADRFrontmatterStatus(body string) (string, bool, bool) {
	head, ok := extractFrontmatterYAML(body)
	if !ok {
		return "", false, false
	}
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(head), &doc); err != nil {
		return "", false, false
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return "", false, false
	}
	rawStatus := ""
	mapping := doc.Content[0].Content
	for i := 0; i+1 < len(mapping); i += 2 {
		k, v := mapping[i], mapping[i+1]
		if k.Kind == yaml.AliasNode && k.Alias != nil {
			k = k.Alias
		}
		if k.Kind != yaml.ScalarNode || !strings.EqualFold(strings.TrimSpace(k.Value), "status") {
			continue
		}
		if v.Kind == yaml.AliasNode && v.Alias != nil {
			v = v.Alias
		}
		if v.Kind == yaml.ScalarNode && v.Tag != "!!null" {
			rawStatus = strings.TrimSpace(v.Value)
		}
		break
	}
	if rawStatus == "" {
		return "", false, false
	}
	switch openspec.ClassifyADRStatus(rawStatus) {
	case openspec.ADRStatusAccepted:
		return "accepted", false, true
	case openspec.ADRStatusProposed:
		return "proposed", false, true
	}
	low := strings.ToLower(rawStatus)
	if strings.Contains(low, "deprecat") || strings.Contains(low, "устаре") {
		return "deprecated", true, true
	}
	if strings.Contains(low, "reject") || strings.Contains(low, "отклон") {
		return "rejected", true, true
	}
	return "superseded", true, true
}

func extractADRFrontmatterStatus(body string) (string, bool) {
	if status, stale, ok := parseADRFrontmatterStatus(body); ok {
		return status, stale
	}
	return "accepted", false
}

func IsUniversalRepoDoc(name string) bool {
	if IsUniversalNoisePath(name) {
		return false
	}
	if openspec.IsDocument(name) || name == "README.md" {
		return true
	}
	ext := strings.ToLower(path.Ext(name))
	return (strings.HasPrefix(name, "openspec/changes/") || strings.HasPrefix(name, "docs/")) && (ext == ".md" || ext == ".yaml" || ext == ".yml")
}

func isClosedTaskState(closedStatus, state string) bool {
	return strings.TrimSpace(closedStatus) != "" || strings.Contains(" closed completed cancelled superseded evidence_complete ", " "+strings.ToLower(strings.TrimSpace(state))+" ")
}

func extractRAGSourceAndPath(uri, sourceKey string) (string, string) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(uri), "rag://")
	if !ok {
		return "", ""
	}
	sourceKey = strings.TrimSpace(sourceKey)
	if sourceKey != "" {
		if rel, matched := strings.CutPrefix(rest, sourceKey+"/"); matched {
			return sourceKey, rel
		}
	}
	src, rel, ok := strings.Cut(rest, "/")
	if !ok || src == "" {
		return "", ""
	}
	return src, rel
}

func extractMarkdownTitle(body, fallback string) string {
	for line := range strings.SplitSeq(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		if after, ok := strings.CutPrefix(strings.TrimSpace(line), "# "); ok && strings.TrimSpace(after) != "" {
			return strings.TrimSpace(after)
		}
	}
	return fallback
}

func parseFlexibleTime(raw string) time.Time {
	if s := strings.TrimSpace(raw); s != "" {
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.999999-07:00"} {
			if t, err := time.Parse(layout, s); err == nil {
				return t.UTC()
			}
		}
	}
	return time.Time{}
}
