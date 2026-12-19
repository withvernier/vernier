package desk

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
	"vernier/internal/rag"
	"vernier/internal/security"
)

const (
	universalDefaultLimit = 20
	universalMaxLimit     = 50
	minUniversalScore     = 1.5
	universalCodeTimeout  = 500 * time.Millisecond
	universalSnippetRunes = 240
	universalTopTenCap    = 4
)

var (
	universalADRPathRe  = regexp.MustCompile(`^docs/adr/(ADR-[0-9]{4})-[a-z0-9]+(-[a-z0-9]+)*\.md$`)
	universalSpecPathRe = regexp.MustCompile(`^openspec/specs/([a-z0-9]+(-[a-z0-9]+)*)/spec\.md$`)
)

type universalQuery struct {
	raw, lower string
	tokens     []string
}

type universalHitOpts struct {
	extraMatch, preferredSnippet         string
	updatedAt                            time.Time
	isTemporal, isTestCode, activeChange bool
	extScore, minBodyScore               float64
	forceBodySnippet                     bool
}

type universalCandidate struct {
	hit                               UniversalSearchHit
	exactCode, isTemporal, isTestCode bool
	isActiveChange, hasBodySnippet    bool
	titleScore, bodyScore             float64
	tokensMatched                     int
	updatedAt                         time.Time
}

type scoredUniversalHit struct {
	cand  universalCandidate
	score float64
}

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

func (a *App) searchUniversal(ctx context.Context, req UniversalSearchRequest) (UniversalSearchResponse, int) {
	raw := strings.TrimSpace(req.Query)
	limit := min(max(req.Limit, 0), universalMaxLimit)
	if limit == 0 {
		limit = universalDefaultLimit
	}
	if req.Scope == "code" && raw == "" {
		return a.searchCodeFiles(ctx, universalQuery{}, limit, req.PreferredPaths)
	}
	if (req.Scope != "" && req.Scope != "code") || rag.ValidateQuery(raw) != nil {
		return UniversalSearchResponse{Status: rag.StatusBadQuery, Hits: []UniversalSearchHit{}}, http.StatusBadRequest
	}
	if hasSecret, _, err := security.HasSecrets(ctx, raw); err != nil || hasSecret {
		return UniversalSearchResponse{Status: rag.StatusBadQuery, Hits: []UniversalSearchHit{}}, http.StatusBadRequest
	}
	lower := strings.ToLower(raw)
	uq := universalQuery{raw: raw, lower: lower, tokens: tokenizeUniversalQuery(lower)}

	if req.Scope == "code" {
		return a.searchCodeFiles(ctx, uq, limit, nil)
	}
	var cands []universalCandidate
	a.collectUniversalDocsAndC4(ctx, uq, &cands)
	a.collectUniversalDBEntities(ctx, uq, &cands)
	a.collectUniversalCodeAndRAG(ctx, uq, &cands)

	hits, total := finalizeUniversalHits(ctx, cands, uq.tokens, limit, time.Now().UTC())
	status := rag.StatusOK
	if len(hits) == 0 {
		status = rag.StatusNoMatches
	}
	return UniversalSearchResponse{Query: raw, Status: status, Hits: hits, Total: total}, http.StatusOK
}

func (a *App) collectUniversalDocsAndC4(ctx context.Context, uq universalQuery, out *[]universalCandidate) {
	repo, ok := a.activeSearchRepo()
	if !ok {
		return
	}
	sha, err := repo.Head(ctx, repo.Branch)
	if err != nil || sha == "" {
		return
	}
	repoDocs, err := repo.Documents(ctx, sha, isUniversalRepoDoc, "openspec/architecture.yaml", "openspec/specs", "openspec/changes", "docs", "README.md")
	if err != nil {
		repoDocs = map[string]string{}
	}
	scope := a.defaultFallbackScope()
	addViking := func(hits []rag.Hit, isRRF bool) {
		for _, h := range hits {
			if rel, matched := strings.CutPrefix(h.URI, scope); matched && rel != "" && !isUniversalNoisePath(rel) {
				addRepoDocCandidate(uq, rel, repoDocs[rel], h.Abstract, normalizeExternalScore(h.Score, isRRF), out)
			}
		}
	}
	if a.db != nil {
		if res, _, hErr := a.searchHybridLocal(ctx, repo, scope, uq.raw); hErr == nil {
			addViking(res.Hits, true)
		}
	} else if idx, _, okIdx := a.localBM25Index(ctx, scope); okIdx {
		if res, bErr := rag.SearchBM25(idx, scope, rag.BackendLocalBM25, uq.raw, ""); bErr == nil {
			addViking(res.Hits, false)
		}
	}
	for rel, body := range repoDocs {
		if isUniversalNoisePath(rel) || len(body) > maxLocalSearchDocBytes || !utf8.ValidString(body) {
			continue
		}
		if rel == "openspec/architecture.yaml" {
			collectC4Candidates(uq, body, out)
		}
		addRepoDocCandidate(uq, rel, body, "", 0, out)
	}
}

func collectC4Candidates(uq universalQuery, archYAML string, out *[]universalCandidate) {
	var arch openspec.Architecture
	if yaml.Unmarshal([]byte(archYAML), &arch) != nil {
		return
	}
	for _, comp := range arch.Components {
		if strings.TrimSpace(comp.ID) == "" {
			continue
		}
		meta := strings.Join(append(append([]string{comp.Container}, comp.Capabilities...), comp.Code...), " ")
		snip := comp.Name
		if len(comp.Capabilities) > 0 {
			snip = fmt.Sprintf("capabilities: %s | code: %s", strings.Join(comp.Capabilities, ", "), strings.Join(comp.Code, ", "))
		}
		uq.addHit(out, UniversalSearchHit{
			Kind: "c4", ID: "c4:" + comp.ID, Code: comp.ID, Title: comp.Name,
			Path: "openspec/architecture.yaml", Status: "active", TargetKind: "c4", TargetID: comp.ID,
		}, meta, universalHitOpts{preferredSnippet: snip})
	}
}

func (a *App) collectUniversalDBEntities(ctx context.Context, uq universalQuery, out *[]universalCandidate) {
	if a.db == nil {
		return
	}
	var raw json.RawMessage
	if a.db.QueryRow(ctx, stateQuery).Scan(&raw) == nil {
		var snap universalStateSnapshot
		if json.Unmarshal(raw, &snap) == nil {
			taskByUUID := appendUniversalTasks(uq, snap, out)
			appendUniversalLettersAndSources(uq, snap, taskByUUID, out)
		}
	}
	rows, err := dbgen.New(a.db).ZoneListAll(ctx)
	if err != nil {
		return
	}
	for _, z := range rows {
		title := strings.TrimSpace(z.Title)
		if title == "" {
			title = z.EntityKey
		}
		uq.addHit(out, UniversalSearchHit{
			Kind: "note", ID: fmt.Sprintf("note:%d", z.ID), Code: z.EntityKey, Title: title,
			Status: z.Zone, Private: z.Zone == ZonePrivate,
			TargetKind: "zone", TargetID: fmt.Sprintf("%s:%s:%s", z.Zone, z.EntityType, z.EntityKey),
		}, z.Body, universalHitOpts{})
	}
}

func appendUniversalTasks(uq universalQuery, snap universalStateSnapshot, out *[]universalCandidate) map[string]universalTaskMeta {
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
		uq.addHit(out, UniversalSearchHit{
			Kind: "task", ID: "task:" + code, Code: code, Title: tk.Title,
			Status: status, TargetKind: "task", TargetID: code,
		}, strings.Join(parts, "\n"), universalHitOpts{updatedAt: updatedAt, isTemporal: true})
	}
	return taskByUUID
}

func appendUniversalLettersAndSources(uq universalQuery, snap universalStateSnapshot, taskByUUID map[string]universalTaskMeta, out *[]universalCandidate) {
	for _, l := range snap.Letters {
		isPriv := l.Private || (l.Provenance != nil && l.Provenance.Confidentiality == "private")
		createdAt := parseFlexibleTime(l.CreatedAt)
		text := l.Title + "\n" + l.Body
		if meta, linked := taskByUUID[l.Task]; linked {
			if meta.updatedAt.After(createdAt) {
				createdAt = meta.updatedAt
			}
			uq.addHit(out, UniversalSearchHit{
				Kind: "task", ID: "task:" + meta.code, Code: meta.code, Title: meta.title,
				Status: meta.status, Private: isPriv, TargetKind: "task", TargetID: meta.code,
			}, text, universalHitOpts{extraMatch: l.Title, updatedAt: createdAt, isTemporal: true, forceBodySnippet: true})
			continue
		}
		status := "active"
		if isPriv {
			status = ZonePrivate
		}
		uq.addHit(out, UniversalSearchHit{
			Kind: "note", ID: fmt.Sprintf("note:letter:%d", l.ID), Title: l.Title,
			Status: status, Private: isPriv, TargetKind: "zone", TargetID: fmt.Sprintf("letter:%d", l.ID),
		}, l.Body, universalHitOpts{updatedAt: createdAt, isTemporal: true, forceBodySnippet: true})
	}
	for _, src := range snap.Sources {
		uq.addHit(out, UniversalSearchHit{
			Kind: "note", ID: fmt.Sprintf("note:source:%d", src.ID), Title: src.Title,
			Status: ZoneConfirmed, TargetKind: "zone", TargetID: fmt.Sprintf("source:%d", src.ID),
		}, src.Body, universalHitOpts{})
	}
}

func (a *App) collectUniversalCodeAndRAG(ctx context.Context, uq universalQuery, out *[]universalCandidate) {
	codeCtx, cancel := context.WithTimeout(ctx, universalCodeTimeout)
	defer cancel()
	if a.db != nil {
		if rows, err := dbgen.New(a.db).RagSearchLexical(codeCtx, dbgen.RagSearchLexicalParams{Query: uq.raw, RowLimit: 24}); err == nil {
			for _, r := range rows {
				rel := extractRAGRelPath(r.Uri, r.SourceKey)
				if rel == "" || isUniversalNoisePath(rel) {
					continue
				}
				ext := normalizeExternalScore(r.LexScore, false)
				if isUniversalRepoDoc(rel) {
					addRepoDocCandidate(uq, rel, r.Content, r.Content, ext, out)
					continue
				}
				base, title := path.Base(rel), strings.TrimSpace(r.Title)
				if title == "" {
					title = base
				}
				uq.addHit(out, UniversalSearchHit{
					Kind: "code", ID: "code:" + rel, Code: base, Title: title,
					Path: rel, Status: "active", TargetKind: "code", TargetID: rel,
				}, r.Content, universalHitOpts{extScore: ext, isTestCode: isUniversalTestPath(rel), forceBodySnippet: true})
			}
		}
	}
	if repo, ok := a.activeSearchRepo(); ok {
		if sha, err := repo.Head(codeCtx, repo.Branch); err == nil && sha != "" {
			collectUniversalGitCodeHits(codeCtx, repo, sha, uq, out)
		}
	}
}

func collectUniversalGitCodeHits(ctx context.Context, repo gitcheck.Repository, sha string, uq universalQuery, out *[]universalCandidate) {
	if rawList, lErr := runReadOnlyGit(ctx, repo.Path, "ls-tree", "-rz", "--name-only", sha); lErr == nil {
		for rel := range strings.SplitSeq(rawList, "\x00") {
			if rel = strings.TrimSpace(rel); rel == "" || isUniversalNoisePath(rel) || !isUniversalCodePath(rel) {
				continue
			}
			base := path.Base(rel)
			uq.addHit(out, UniversalSearchHit{Kind: "code", ID: "code:" + rel, Code: base, Title: base, Path: rel, Status: "active", TargetKind: "code", TargetID: rel}, "", universalHitOpts{isTestCode: isUniversalTestPath(rel)})
		}
	}
	args := []string{"grep", "-I", "-n", "-i", "-F", "-m", "3", "-e", uq.raw}
	for i, tok := range uq.tokens {
		if len(uq.tokens) > 1 && i < 4 && utf8.RuneCountInString(tok) >= 3 {
			args = append(args, "-e", tok)
		}
	}
	rawGrep, _ := runReadOnlyGit(ctx, repo.Path, append(args, sha)...)
	if rawGrep == "" {
		return
	}
	type fileMatch struct {
		line    int
		snippet string
		joined  strings.Builder
	}
	byFile, order, prefix := map[string]*fileMatch{}, []string{}, sha+":"
	for line := range strings.SplitSeq(rawGrep, "\n") {
		if len(order) >= 120 {
			break
		}
		rest, ok := strings.CutPrefix(line, prefix)
		rel, afterPath, ok2 := strings.Cut(rest, ":")
		lineStr, text, ok3 := strings.Cut(afterPath, ":")
		if !ok || !ok2 || !ok3 || isUniversalNoisePath(rel) || !isUniversalCodePath(rel) {
			continue
		}
		fm, exists := byFile[rel]
		if !exists {
			ln, _ := strconv.Atoi(lineStr)
			fm = &fileMatch{line: ln, snippet: strings.TrimSpace(text)}
			byFile[rel], order = fm, append(order, rel)
		}
		fm.joined.WriteString(" " + text)
	}
	for _, rel := range order {
		fm, base := byFile[rel], path.Base(rel)
		uq.addHit(out, UniversalSearchHit{Kind: "code", ID: "code:" + rel, Code: base, Title: base, Path: rel, Line: fm.line, Status: "active", TargetKind: "code", TargetID: rel}, fm.joined.String(), universalHitOpts{preferredSnippet: fm.snippet, minBodyScore: 4.0, isTestCode: isUniversalTestPath(rel), forceBodySnippet: true})
	}
}

func addRepoDocCandidate(uq universalQuery, relPath, body, preferredSnippet string, extScore float64, out *[]universalCandidate) {
	kind, code, title, status, stale, activeChange := "doc", strings.TrimSuffix(path.Base(relPath), path.Ext(relPath)), extractMarkdownTitle(body, relPath), "active", false, false
	if m := universalADRPathRe.FindStringSubmatch(relPath); m != nil {
		kind, code, title = "adr", m[1], extractMarkdownTitle(body, m[1])
		status, stale = extractADRFrontmatterStatus(body)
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
	uq.addHit(out, UniversalSearchHit{
		Kind: kind, ID: entityID, Code: code, Title: title,
		Path: relPath, Status: status, Stale: stale, TargetKind: "doc", TargetID: relPath,
	}, body, universalHitOpts{preferredSnippet: preferredSnippet, extScore: extScore, activeChange: activeChange})
}

func extractADRFrontmatterStatus(body string) (string, bool) {
	norm, rawStatus := strings.ReplaceAll(body, "\r\n", "\n"), ""
	if after, ok := strings.CutPrefix(norm, "---\n"); ok {
		if head, _, end := strings.Cut(after, "\n---\n"); end {
			for line := range strings.SplitSeq(head, "\n") {
				if k, v, found := strings.Cut(line, ":"); found && strings.EqualFold(strings.TrimSpace(k), "status") {
					rawStatus = strings.Trim(strings.TrimSpace(v), `"'`)
					break
				}
			}
		}
	}
	if rawStatus == "" {
		return "accepted", false
	}
	switch openspec.ClassifyADRStatus(rawStatus) {
	case openspec.ADRStatusAccepted:
		return "accepted", false
	case openspec.ADRStatusProposed:
		return "proposed", false
	}
	low := strings.ToLower(rawStatus)
	if strings.Contains(low, "deprecat") || strings.Contains(low, "устаре") {
		return "deprecated", true
	}
	if strings.Contains(low, "reject") || strings.Contains(low, "отклон") {
		return "rejected", true
	}
	return "superseded", true
}

func (uq universalQuery) addHit(out *[]universalCandidate, hit UniversalSearchHit, body string, opts universalHitOpts) {
	base := path.Base(hit.Path)
	exactCode := (hit.Code != "" && strings.EqualFold(hit.Code, uq.lower)) ||
		(hit.Path != "" && (strings.EqualFold(base, uq.lower) || strings.EqualFold(hit.Path, uq.lower)))
	titleScore := uq.titleScore(hit.Title, hit.Code)
	bodyScore := max(uq.bodyScore(body), opts.extScore)
	if opts.minBodyScore > 0 && bodyScore < opts.minBodyScore {
		bodyScore = opts.minBodyScore
	}
	if !exactCode && titleScore == 0 && bodyScore == 0 {
		return
	}
	snip := strings.TrimSpace(opts.preferredSnippet)
	if snip == "" {
		snip = uq.snippet(body)
	} else {
		snip = clampUniversalText(strings.Join(strings.Fields(snip), " "), universalSnippetRunes)
	}
	hit.Snippet = snip
	*out = append(*out, universalCandidate{
		hit: hit, exactCode: exactCode, titleScore: titleScore, bodyScore: bodyScore,
		tokensMatched: uq.matchedTokens(hit.Code + " " + hit.Title + " " + hit.Path + " " + opts.extraMatch + " " + body + " " + snip),
		updatedAt:     opts.updatedAt, isTemporal: opts.isTemporal, isTestCode: opts.isTestCode,
		isActiveChange: opts.activeChange, hasBodySnippet: opts.forceBodySnippet || (bodyScore > 0 && snip != ""),
	})
}

func (uq universalQuery) titleScore(title, code string) float64 {
	tl, cl := strings.ToLower(strings.TrimSpace(title)), strings.ToLower(strings.TrimSpace(code))
	if tl == "" && cl == "" {
		return 0
	}
	if tl == uq.lower || (cl != "" && cl == uq.lower) {
		return 40.0
	}
	if len(uq.lower) >= 2 && (strings.HasPrefix(tl, uq.lower) || (cl != "" && strings.HasPrefix(cl, uq.lower))) {
		return 28.0
	}
	if m := uq.matchedTokens(cl + " " + tl); len(uq.tokens) > 0 && m == len(uq.tokens) {
		return 20.0
	} else if m > 0 {
		return 10.0 * float64(m) / float64(len(uq.tokens))
	}
	return 0
}

func (uq universalQuery) bodyScore(body string) float64 {
	bl := strings.ToLower(strings.TrimSpace(body))
	if bl == "" {
		return 0
	}
	if strings.Contains(bl, uq.lower) {
		return 12.0
	}
	if m := uq.matchedTokens(bl); len(uq.tokens) > 0 && m == len(uq.tokens) {
		return 9.0
	} else if m > 0 {
		return 6.0 * float64(m) / float64(len(uq.tokens))
	}
	return 0
}

func (uq universalQuery) matchedTokens(text string) int {
	if len(uq.tokens) == 0 || text == "" {
		return 0
	}
	low, n := strings.ToLower(text), 0
	for _, tok := range uq.tokens {
		if strings.Contains(low, tok) {
			n++
		}
	}
	return n
}

func (uq universalQuery) snippet(text string) string {
	clean := strings.Join(strings.Fields(text), " ")
	if clean == "" {
		return ""
	}
	low, idx := strings.ToLower(clean), -1
	if idx = strings.Index(low, uq.lower); idx < 0 {
		for _, tok := range uq.tokens {
			if idx = strings.Index(low, tok); idx >= 0 {
				break
			}
		}
	}
	if idx <= 60 {
		return clampUniversalText(clean, universalSnippetRunes)
	}
	start := max(0, idx-60)
	for start > 0 && !utf8.RuneStart(clean[start]) {
		start--
	}
	return "..." + clampUniversalText(clean[start:], universalSnippetRunes-3)
}

func normalizeExternalScore(raw float64, isRRF bool) float64 {
	if raw <= 0 {
		return 0
	}
	if isRRF {
		return math.Min(15.0, math.Max(4.0, raw*250.0))
	}
	return math.Min(15.0, math.Max(4.0, raw*4.0))
}

func isUniversalRepoDoc(name string) bool {
	if isUniversalNoisePath(name) {
		return false
	}
	if openspec.IsDocument(name) || name == "README.md" {
		return true
	}
	ext := strings.ToLower(path.Ext(name))
	return (strings.HasPrefix(name, "openspec/changes/") || strings.HasPrefix(name, "docs/")) && (ext == ".md" || ext == ".yaml" || ext == ".yml")
}

func isUniversalCodePath(name string) bool {
	return strings.Contains(" .go .ts .tsx .js .jsx .mjs .cjs .swift .py .java .kt .rs .sql .sh ", " "+strings.ToLower(path.Ext(name))+" ")
}

func isUniversalTestPath(name string) bool {
	low := strings.ToLower(path.Base(name))
	for _, s := range []string{"_test.go", ".test.ts", ".test.tsx", ".test.js", ".test.jsx", ".spec.ts", ".spec.tsx", "tests.swift", "test.swift"} {
		if strings.HasSuffix(low, s) {
			return true
		}
	}
	return false
}

func isClosedTaskState(closedStatus, state string) bool {
	return strings.TrimSpace(closedStatus) != "" || strings.Contains(" closed completed cancelled superseded evidence_complete ", " "+strings.ToLower(strings.TrimSpace(state))+" ")
}

func extractRAGRelPath(uri, sourceKey string) string {
	rest, ok := strings.CutPrefix(strings.TrimSpace(uri), "rag://")
	if !ok {
		return ""
	}
	if rel, matched := strings.CutPrefix(rest, sourceKey+"/"); sourceKey != "" && matched {
		return rel
	}
	_, rel, _ := strings.Cut(rest, "/")
	return rel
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
