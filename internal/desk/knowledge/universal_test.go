package knowledge

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"vernier/internal/desk/dbgen"
	"vernier/internal/rag"
)

func TestUniversalSearchFourFactorScoringDiversityAndFloor(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	tokens := tokenizeUniversalQuery("alpha beta")

	// 1. Precision: exact code > exact title > prefix title > all-token title > body-only; multi-token *1.25 > *0.65.
	exactCode := universalCandidate{hit: UniversalSearchHit{Kind: "task", ID: "task:VRN-573", Status: "active"}, exactCode: true, bodyScore: 10, tokensMatched: 2}
	exactTitle := universalCandidate{hit: UniversalSearchHit{Kind: "doc", ID: "doc:a", Status: "active"}, titleScore: 40, tokensMatched: 2}
	prefixTitle := universalCandidate{hit: UniversalSearchHit{Kind: "doc", ID: "doc:b", Status: "active"}, titleScore: 28, tokensMatched: 2}
	allTokTitle := universalCandidate{hit: UniversalSearchHit{Kind: "doc", ID: "doc:c", Status: "active"}, titleScore: 20, tokensMatched: 2}
	allTokBody := universalCandidate{hit: UniversalSearchHit{Kind: "doc", ID: "doc:d", Status: "active"}, bodyScore: 12, tokensMatched: 2}
	partialBody := universalCandidate{hit: UniversalSearchHit{Kind: "doc", ID: "doc:e", Status: "active"}, bodyScore: 12, tokensMatched: 1}
	sExact, sET, sPT, sAT, sAB, sPB := scoreUniversalCandidate(&exactCode, tokens, now),
		scoreUniversalCandidate(&exactTitle, tokens, now), scoreUniversalCandidate(&prefixTitle, tokens, now),
		scoreUniversalCandidate(&allTokTitle, tokens, now), scoreUniversalCandidate(&allTokBody, tokens, now),
		scoreUniversalCandidate(&partialBody, tokens, now)
	if !(sExact > sET && sET > sPT && sPT > sAT && sAT > sAB && sAB > sPB) {
		t.Fatalf("precision order broken: exact=%.2f exactTitle=%.2f prefix=%.2f allTokTitle=%.2f allTokBody=%.2f partial=%.2f",
			sExact, sET, sPT, sAT, sAB, sPB)
	}

	// 2. 6-tier authority + recency ONLY on temporal tasks (zero recency penalty for ADRs).
	tier1ADR := universalCandidate{hit: UniversalSearchHit{Kind: "adr", ID: "adr:ADR-0001", Status: "accepted"}, titleScore: 20, tokensMatched: 2}
	tier2TaskFresh := universalCandidate{hit: UniversalSearchHit{Kind: "task", ID: "task:VRN-1", Status: "active"}, titleScore: 20, tokensMatched: 2, isTemporal: true, updatedAt: now.Add(-48 * time.Hour)}
	tier2TaskMid := universalCandidate{hit: UniversalSearchHit{Kind: "task", ID: "task:VRN-2", Status: "active"}, titleScore: 20, tokensMatched: 2, isTemporal: true, updatedAt: now.Add(-15 * 24 * time.Hour)}
	tier2TaskOld := universalCandidate{hit: UniversalSearchHit{Kind: "task", ID: "task:VRN-3", Status: "active"}, titleScore: 20, tokensMatched: 2, isTemporal: true, updatedAt: now.Add(-60 * 24 * time.Hour)}
	tier3Confirmed := universalCandidate{hit: UniversalSearchHit{Kind: "note", ID: "note:1", Status: ZoneConfirmed}, titleScore: 20, tokensMatched: 2}
	tier4ClosedRecent := universalCandidate{hit: UniversalSearchHit{Kind: "task", ID: "task:VRN-4", Status: "closed"}, titleScore: 20, tokensMatched: 2, isTemporal: true, updatedAt: now.Add(-10 * 24 * time.Hour)}
	tier5ClosedOld := universalCandidate{hit: UniversalSearchHit{Kind: "task", ID: "task:VRN-5", Status: "closed"}, titleScore: 20, tokensMatched: 2, isTemporal: true, updatedAt: now.Add(-90 * 24 * time.Hour)}
	tier5Derived := universalCandidate{hit: UniversalSearchHit{Kind: "note", ID: "note:2", Status: ZoneDerived}, titleScore: 20, tokensMatched: 2}
	tier6Stale := universalCandidate{hit: UniversalSearchHit{Kind: "adr", ID: "adr:ADR-0009", Status: "deprecated", Stale: true}, titleScore: 20, tokensMatched: 2}

	scores := []float64{
		scoreUniversalCandidate(&tier1ADR, tokens, now),
		scoreUniversalCandidate(&tier2TaskFresh, tokens, now),
		scoreUniversalCandidate(&tier2TaskMid, tokens, now),
		scoreUniversalCandidate(&tier2TaskOld, tokens, now),
		scoreUniversalCandidate(&tier3Confirmed, tokens, now),
		scoreUniversalCandidate(&tier4ClosedRecent, tokens, now),
		scoreUniversalCandidate(&tier5ClosedOld, tokens, now),
		scoreUniversalCandidate(&tier6Stale, tokens, now),
	}
	for i := 1; i < len(scores); i++ {
		if !(scores[i-1] > scores[i]) {
			t.Fatalf("6-tier/recency order broken at idx %d: %v", i, scores)
		}
	}
	if scoreUniversalCandidate(&tier5Derived, tokens, now) >= scoreUniversalCandidate(&tier3Confirmed, tokens, now) {
		t.Fatalf("derived note must rank below confirmed note")
	}

	// 3. Diversity guard in top-10 (cap 4 per kind when strong hits from other kinds exist) + minimum score floor.
	var cands []universalCandidate
	for i := range 8 {
		cands = append(cands, universalCandidate{
			hit:        UniversalSearchHit{Kind: "code", ID: fmt.Sprintf("code:f%d.go", i), Path: fmt.Sprintf("internal/f%d.go", i), Title: fmt.Sprintf("f%d.go", i), TargetKind: "code", TargetID: fmt.Sprintf("internal/f%d.go", i)},
			titleScore: 28, bodyScore: 10 - float64(i)*0.1, tokensMatched: 2,
		})
	}
	for i := range 4 {
		cands = append(cands, universalCandidate{
			hit:        UniversalSearchHit{Kind: "adr", ID: fmt.Sprintf("adr:ADR-00%d0", i+1), Status: "accepted", Title: "Alpha Beta", TargetKind: "doc", TargetID: fmt.Sprintf("docs/adr/ADR-00%d0.md", i+1)},
			titleScore: 20, bodyScore: 8, tokensMatched: 2,
		})
	}
	for i := range 3 {
		cands = append(cands, universalCandidate{
			hit:        UniversalSearchHit{Kind: "spec", ID: fmt.Sprintf("spec:cap-%d", i+1), Status: "active", Title: "Alpha Beta", TargetKind: "doc", TargetID: fmt.Sprintf("openspec/specs/cap-%d/spec.md", i+1)},
			titleScore: 20, bodyScore: 7, tokensMatched: 2,
		})
	}
	// Weak noise hit below score floor (< 1.5) must be dropped.
	cands = append(cands, universalCandidate{
		hit:       UniversalSearchHit{Kind: "doc", ID: "doc:weak", Path: "openspec/changes/archive/x.md", Stale: true, TargetKind: "doc", TargetID: "openspec/changes/archive/x.md"},
		bodyScore: 2.0, tokensMatched: 1,
	})
	hits, _ := finalizeUniversalHits(t.Context(), cands, tokens, 20, now)
	codeInTop10, adrInTop10, specInTop10 := 0, 0, 0
	for i, h := range hits {
		if h.ID == "doc:weak" {
			t.Fatalf("weak below-floor hit should have been dropped: %+v", h)
		}
		if i < 10 {
			switch h.Kind {
			case "code":
				codeInTop10++
			case "adr":
				adrInTop10++
			case "spec":
				specInTop10++
			}
		}
	}
	if codeInTop10 > 4 || adrInTop10 < 4 || specInTop10 < 2 {
		t.Fatalf("expected diversity guard to cap code<=4 and surface adrs/specs in top-10, got code=%d adr=%d spec=%d", codeInTop10, adrInTop10, specInTop10)
	}
}

func TestUniversalSearchLinkedPrivacyAndRedaction(t *testing.T) {
	search := NewOperatorSearch("Quasar")
	search.AddState([]byte(`{
 "tasks":[{"id":"task-a","title":"Quasar implementation","number":42,"state":"active"}],
 "letters":[{"id":1,"task":"task-a","title":"Quasar","body":"linked","provenance":{"confidentiality":"private"}},
 {"id":2,"title":"Quasar","body":"standalone","private":true}],
 "sources":[{"id":3,"title":"Quasar","body":"confirmed"}]
 }`))
	secret := "ghp_" + strings.Repeat("9xK2mPqR7vN4", 3)
	search.AddZones([]dbgen.ZoneListAllRow{{ID: 4, Zone: ZonePrivate, EntityKey: "zone", Title: "Quasar " + secret, Body: "Quasar " + secret}})
	hits, total := search.Hits(t.Context(), 20, time.Now())
	if len(hits) != 4 || total != 4 {
		t.Fatalf("expected one merged task and three notes: %+v", hits)
	}
	want := map[string]bool{"task:VRN-42": true, "note:letter:2": true, "note:source:3": false, "note:4": true}
	for _, h := range hits {
		if private, exists := want[h.ID]; !exists || h.Private != private {
			t.Fatalf("wrong privacy: %+v", h)
		}
		delete(want, h.ID)
		if h.ID == "note:4" {
			for _, text := range []string{h.Title, h.Snippet} {
				if strings.Contains(text, secret) || !strings.Contains(text, "[REDACTED") {
					t.Errorf("missing redaction: %q", text)
				}
			}
		}
	}
	limited, count := search.Hits(t.Context(), 1, time.Now())
	if len(limited) != 1 || count != total {
		t.Fatalf("limit changed total: %d / %d", len(limited), count)
	}
}

func TestUniversalSearchMergeRepositoryAndRAG(t *testing.T) {
	search := NewOperatorSearch("quasar")
	const rel = "docs/adr/ADR-0001-quasar.md"
	const scope = "viking://resources/git/demo/"
	search.AddDocuments(map[string]string{rel: "---\nstatus: deprecated\n---\n# Quasar"}, scope, []rag.Hit{
		{URI: scope + rel, Score: 0.1}, {URI: "viking://resources/git/other/docs/quasar.md", Score: 0.1},
	}, true)
	search.AddRAG([]dbgen.RagSearchLexicalRow{
		{Uri: "rag://demo/" + rel, SourceKey: "demo", Content: "# Quasar", LexScore: 0.5},
		{Uri: "rag://demo/internal/quasar.go", SourceKey: "demo", Content: "func quasar()", LexScore: 0.2},
		{Uri: "rag://demo/vendor/quasar.go", SourceKey: "demo", Content: "ignored", LexScore: 0.9},
	})
	hits, total := search.Hits(t.Context(), 10, time.Now())
	if total != 2 || len(hits) != 2 || hits[0].ID != "code:internal/quasar.go" || hits[1].ID != "adr:ADR-0001" || !hits[1].Stale || hits[1].Status != "deprecated" {
		t.Fatalf("scope, deduplication or stale status lost: %+v", hits)
	}
}

func TestUniversalSearchSnippetCaseWidth(t *testing.T) {
	search := NewOperatorSearch("Маяк")
	for _, char := range []string{"Ⱥ", "K", "я"} {
		text := strings.Repeat(char, 320) + " Маяк"
		if got := search.snippet(text); !utf8.ValidString(got) || got != "..."+strings.Repeat(char, 59)+" Маяк" {
			t.Errorf("matched text was lost for %q: %q", char, got)
		}
	}
}
