package agentcli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"vernier/internal/openspec"
)

func TestContextMaterialsFullUntruncatedCriterion(t *testing.T) {
	longTail := "Проверить: 1) context для UI-задач не подмешивает символы desk; 2) полный критерий без обрезки; 3) go test -race зелёные."
	longCriterion := "  Улучшить L0/L1-качество context и search: не матчить встроенные UI-артефакты internal/desk/ui/ на серверный компонент desk в internal/openspec/materials_select.go и materials_items.go (маппить на mail-ui); в internal/agentcli/context_materials.go отдавать полный необрезанный критерий активной части.\r\n" + longTail + "  "
	if utf8.RuneCountInString(longCriterion) <= 300 {
		t.Fatalf("test setup error: criterion must exceed 300 runes, got %d", utf8.RuneCountInString(longCriterion))
	}

	focus := &part{
		Key:     "R1",
		Text:    longCriterion,
		Paths:   []string{"web/src/App.tsx", "internal/desk/ui/"},
		Version: 1,
		State:   "missing",
	}
	tk := task{
		ID:     "t329",
		Number: 329,
		Title:  "L0/L1 context quality",
		Kind:   "work",
		Repo:   "local",
		Branch: "main",
		State:  "results_due",
		Plan:   1,
		Parts:  []part{*focus},
	}

	cat, err := openspec.Load("../..")
	if err != nil {
		t.Fatal(err)
	}
	lib := openspec.Library{Architecture: cat.Architecture}
	for _, s := range cat.Specs {
		lib.Specs = append(lib.Specs, openspec.SpecDocument{Spec: s})
	}
	for _, a := range cat.ADRs {
		lib.ADRs = append(lib.ADRs, openspec.DecisionDocument{ADR: a})
	}

	c := client{}
	mat := c.contextMaterials(state{}, tk, object{"next": "start"}, object{}, &lib, "git:abc123456789", "", focus, nil)

	gotCrit, ok := mat["criterion"].(string)
	if !ok {
		t.Fatalf("expected string criterion in materials, got %+v", mat)
	}
	wantCrit := strings.TrimSpace(strings.ReplaceAll(longCriterion, "\r\n", "\n"))
	if gotCrit != wantCrit {
		t.Fatalf("criterion was truncated or altered:\ngot:  %q\nwant: %q", gotCrit, wantCrit)
	}
	if !strings.Contains(gotCrit, longTail) {
		t.Fatalf("criterion lost tail checklist: %q", gotCrit)
	}
	if strings.HasSuffix(gotCrit, "...") {
		t.Fatalf("criterion must not end with ellipsis truncation: %q", gotCrit)
	}

	comps, _ := mat["components"].([]string)
	if !slices.Equal(comps, []string{"ui-desk"}) {
		t.Fatalf("expected UI part to map exclusively to [ui-desk], got %v", comps)
	}
	items, _ := mat["items"].([]object)
	for _, it := range items {
		if it["component"] == "desk" || it["id"] == "desk" {
			t.Fatalf("desk material leaked into UI contextMaterials: %+v", it)
		}
	}
}

func TestContextMaterialsTierBudgetUShapedAndFreshness(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

	writeAged := func(rel, body string, age time.Duration) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		ts := now.Add(-age)
		if err := os.Chtimes(full, ts, ts); err != nil {
			t.Fatal(err)
		}
	}

	largeSpec := "# excel-export\n\nКраткая сводка спецификации Excel.\n\n## Requirements\n### Requirement: Выгрузка\n" +
		strings.Repeat("Подробный текст требований для проверки 40% потолка бюджета. ", 90)
	shortSpec := "# csv-export\n\nКороткая спецификация CSV.\n\n## Requirements\nРазделитель."
	adrFresh := "---\nstatus: accepted\n---\n# ADR-0001: Формат\n\nИспользуем точку с запятой."
	adrStale := "---\nstatus: accepted\n---\n# ADR-0002: Движок\n\nИспользуем XLSX."

	writeAged("openspec/specs/excel-export/spec.md", largeSpec, 2*24*time.Hour)
	writeAged("openspec/specs/csv-export/spec.md", shortSpec, 15*24*time.Hour)
	writeAged("docs/adr/ADR-0001-csv.md", adrFresh, 3*24*time.Hour)
	writeAged("docs/adr/ADR-0002-xlsx.md", adrStale, 45*24*time.Hour)

	lib := openspec.Library{
		Specs: []openspec.SpecDocument{
			{Spec: openspec.Spec{Name: "excel-export", Path: "openspec/specs/excel-export/spec.md"}, Body: largeSpec},
			{Spec: openspec.Spec{Name: "csv-export", Path: "openspec/specs/csv-export/spec.md"}, Body: shortSpec},
		},
		ADRs: []openspec.DecisionDocument{
			{ADR: openspec.ADR{ID: "ADR-0001", Title: "Формат", Path: "docs/adr/ADR-0001-csv.md", Status: "accepted"}, Body: adrFresh},
			{ADR: openspec.ADR{ID: "ADR-0002", Title: "Движок", Path: "docs/adr/ADR-0002-xlsx.md", Status: "accepted"}, Body: adrStale},
		},
	}

	s := state{
		Project: "local",
		Repos:   map[string]struct{ Path, Branch string }{"local": {Path: root, Branch: "main"}},
	}
	s.Data.Sources = []source{{ID: 7, Title: "Закреплённый контракт", Revision: "2"}}
	tk := task{
		ID: "t330", Number: 330, Title: "Tiered context", Kind: "work",
		Repo: "local", Branch: "main", State: "plan_review", Plan: 1,
		Parts: []part{{Key: "R1", Text: "Собрать материалы", Source: 7, Version: 1, State: "missing"}},
	}

	c := client{}
	mat := c.contextMaterialsWithOptions(
		context.Background(), s, tk, object{"next": "wait_plan"}, object{},
		&lib, "git:abc123456789", "", nil, nil,
		contextMaterialsOptions{tier: openspec.TierAuto, budgetBytes: 3000, now: now},
	)
	if mat["tier"] != openspec.TierAuto {
		t.Fatalf("expected tier=auto, got %+v", mat["tier"])
	}
	items, _ := mat["items"].([]object)
	if len(items) != 5 {
		t.Fatalf("expected 5 items (1 source + 2 specs + 2 ADRs), got %d: %+v", len(items), items)
	}
	// Pinned source must sit at the start edge after U-shaped ordering.
	if items[0]["kind"] != "source" {
		t.Fatalf("expected pinned source at index 0, got %+v", items[0])
	}
	byID := map[string]object{}
	for _, it := range items {
		id, _ := it["id"].(string)
		byID[id] = it
	}
	// excel-export exceeds 40% of 3000 (1200 bytes) after pinned source -> degraded to L1.
	if byID["excel-export"]["tier"] != openspec.TierL1 {
		t.Fatalf("expected excel-export degraded to l1 under 40%% cap, got %+v", byID["excel-export"])
	}
	if byID["excel-export"]["freshness"] != openspec.FreshnessFresh {
		t.Fatalf("expected excel-export fresh, got %+v", byID["excel-export"]["freshness"])
	}
	if byID["csv-export"]["freshness"] != openspec.FreshnessAging {
		t.Fatalf("expected csv-export aging, got %+v", byID["csv-export"]["freshness"])
	}
	if byID["ADR-0002"]["freshness"] != openspec.FreshnessStale {
		t.Fatalf("expected ADR-0002 stale, got %+v", byID["ADR-0002"]["freshness"])
	}
}

func TestTaskContextTierFlag(t *testing.T) {
	s := state{Project: "local"}
	s.Data.Rev = 1
	s.Data.Tasks = []task{{
		ID: "t330", Number: 330, Title: "Tier CLI flag", Kind: "work",
		State: "results_due", Plan: 1, Verdict: "approve",
		Parts: []part{{Key: "R1", Text: "Длинное описание критерия задачи для проверки уровней L0/L1/L2.", Version: 1, State: "missing"}},
	}}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(raw)
	}))
	defer srv.Close()

	c := client{origin: srv.URL, http: srv.Client()}
	for _, want := range []string{openspec.TierAuto, openspec.TierL0, openspec.TierL1, openspec.TierL2} {
		resp, err := c.taskContext(context.Background(), []string{"VRN-330", "-tier", want})
		if err != nil {
			t.Fatalf("taskContext -tier %s failed: %v", want, err)
		}
		mat, _ := resp["materials"].(object)
		if mat["tier"] != want {
			t.Fatalf("expected materials.tier=%s, got %+v", want, mat["tier"])
		}
		items, _ := mat["items"].([]object)
		if len(items) == 0 {
			t.Fatalf("expected criterion item for -tier %s", want)
		}
		if want == openspec.TierL0 && items[0]["tier"] != openspec.TierL0 {
			t.Fatalf("expected item tier l0, got %+v", items[0])
		}
	}
	if _, err := c.taskContext(context.Background(), []string{"VRN-330", "--tier", "invalid"}); err == nil {
		t.Fatal("expected error for invalid --tier flag")
	}
}

func TestTaskContextRequiredChecksFullProposalAndStandaloneSearch(t *testing.T) {
	primaryBody := "Подробная постановка задачи: " + strings.Repeat("детальные требования контекста ", 20) + "FINAL_PRIMARY_MARKER"
	replyBody := "Длинный ответ в ветке обсуждения: " + strings.Repeat("дополнительные замечания ", 25) + "REPLY_TAIL_MARKER"
	s := state{Project: "local"}
	s.Data.Rev = 42
	s.Data.Tasks = []task{
		{
			ID: "t362", Number: 362, Title: "Context quality", Kind: "work",
			State: "results_due", Plan: 1, Verdict: "approve",
			Parts: []part{{
				Key:            "R1",
				Text:           "Improve context commands",
				Paths:          []string{"internal/agentcli/context.go"},
				RequiredChecks: []string{"check one", "check two"},
				Version:        1,
				State:          "missing",
			}},
		},
		{ID: "t363", Number: 363, Title: "Another task", Kind: "work", State: "needs_plan"},
	}
	s.Data.Letters = []letter{
		{ID: 100, Task: "t362", Private: new(false), Status: "accepted", Title: "Initial proposal", Body: primaryBody},
		{ID: 101, Task: "t362", Parent: 100, Private: new(false), Status: "linked", Title: "Follow-up", Body: replyBody},
	}
	stateRaw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/state":
			_, _ = w.Write(stateRaw)
		case "/api/search":
			_, _ = w.Write([]byte(`{"available":true,"status":"ok","scope":"viking://resources/git/local-demo/","backend":"local_hybrid","mode":"lexical","hits":[{"Title":"Spec","URI":"viking://resources/git/local-demo/openspec/specs/mail/spec.md","Abstract":"Match snippet"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := client{origin: srv.URL, http: srv.Client()}

	// 1. Task context includes required_checks on work.parts[] and untruncated initial proposal letter.
	resp, err := c.taskContext(context.Background(), []string{"VRN-362"})
	if err != nil {
		t.Fatalf("taskContext VRN-362 failed: %v", err)
	}
	work, _ := resp["work"].(object)
	parts, _ := work["parts"].([]object)
	if len(parts) != 1 || !slices.Equal(parts[0]["required_checks"].([]string), []string{"check one", "check two"}) {
		t.Fatalf("expected required_checks on work.parts[0], got %+v", parts)
	}
	mail, _ := resp["mail"].(object)
	msgs, _ := mail["messages"].([]object)
	var gotPrimary, gotReply object
	for _, m := range msgs {
		switch m["id"] {
		case int64(100):
			gotPrimary = m
		case int64(101):
			gotReply = m
		}
	}
	if gotPrimary["text"] != primaryBody || gotPrimary["body_sha256"] != nil {
		t.Fatalf("primary task letter was truncated: %+v", gotPrimary)
	}
	if replyText, _ := gotReply["text"].(string); strings.Contains(replyText, "REPLY_TAIL_MARKER") || gotReply["body_sha256"] == nil {
		t.Fatalf("secondary reply letter should remain compactly capped: %+v", gotReply)
	}

	// 2. `context --search <query>` without VRN-N returns search results directly instead of select_task.
	searchOnly, err := c.taskContext(context.Background(), []string{"--search", "mail"})
	if err != nil {
		t.Fatalf("context --search without task failed: %v", err)
	}
	if searchOnly["mode"] != "search" || searchOnly["next"] == "select_task" || searchOnly["search"] == nil {
		t.Fatalf("expected standalone search response without select_task, got %+v", searchOnly)
	}
}

func TestContextUsageSpecsTiersNoDuplicationAndBudget(t *testing.T) {
	cat, err := openspec.Load("../..")
	if err != nil {
		t.Fatal(err)
	}
	lib := openspec.Library{Architecture: cat.Architecture}
	for _, s := range cat.Specs {
		lib.Specs = append(lib.Specs, openspec.SpecDocument{Spec: s})
	}
	focus := &part{Key: "R1", Text: "Edit desk handler", Paths: []string{"internal/desk/search.go"}, Version: 1, State: "missing"}
	tk := task{ID: "t362", Number: 362, Kind: "work", Repo: "local", Branch: "main", State: "results_due", Plan: 1, Parts: []part{*focus}}
	c := client{}

	for _, tc := range []struct {
		name      string
		tier      string
		budget    int
		wantTier  string
		wantBody  bool
		wantGuide bool
	}{
		{"l0 compact", openspec.TierL0, 16384, openspec.TierL0, false, false},
		{"l1 guidelines only", openspec.TierL1, 16384, openspec.TierL1, false, true},
		{"l2 body only", openspec.TierL2, 16384, openspec.TierL2, true, false},
		{"auto ample budget", openspec.TierAuto, 16384, openspec.TierL1, false, true},
		{"auto tight budget degrades to l0", openspec.TierAuto, 40, openspec.TierL0, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mat := c.contextMaterialsWithOptions(context.Background(), state{}, tk, object{"next": "start"}, object{}, &lib, "git:abc", "", focus, nil, contextMaterialsOptions{tier: tc.tier, budgetBytes: tc.budget})
			specs, _ := mat["usage_specs"].([]object)
			if len(specs) == 0 {
				t.Fatalf("expected desk usage_specs, got %+v", mat)
			}
			for _, row := range specs {
				_, hasBody := row["body"]
				_, hasGuide := row["guidelines"]
				if hasBody && hasGuide {
					t.Fatalf("usage_spec must never duplicate body and guidelines: %+v", row)
				}
				if row["tier"] != tc.wantTier || hasBody != tc.wantBody || hasGuide != tc.wantGuide {
					t.Fatalf("unexpected usage_spec for %s: got tier=%v hasBody=%v hasGuide=%v row=%+v", tc.name, row["tier"], hasBody, hasGuide, row)
				}
			}
			if used, _ := mat["used_bytes"].(int); used <= 0 {
				t.Fatalf("expected positive used_bytes accounting for usage_specs, got %v", mat["used_bytes"])
			}
		})
	}
}

func seedContextL0TestState(t *testing.T) (state, task, openspec.Library) {
	t.Helper()
	root := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	specBodyA := "# mail-routing\n\nМаршрутизация почты и доставки событий.\n\n## Requirements\n" + strings.Repeat("Подробные требования маршрутизации и гарантии доставки. ", 45)
	specBodyB := "# compact-cli\n\nКомпактные JSON-ответы для агентов и координатора.\n\n## Requirements\n" + strings.Repeat("Детальные требования к индексам и бюджетам вывода. ", 45)
	adrBody := "---\nstatus: accepted\n---\n# ADR-0001: Индексный L0\n\nL0 возвращает только метаданные без тел.\n\n## Context\n" + strings.Repeat("Архитектурный контекст решения и обоснование экономии токенов. ", 35)
	write("openspec/specs/mail-routing/spec.md", specBodyA)
	write("openspec/specs/compact-cli/spec.md", specBodyB)
	write("docs/adr/ADR-0001-index-l0.md", adrBody)

	lib := openspec.Library{
		Specs: []openspec.SpecDocument{
			{Spec: openspec.Spec{Name: "mail-routing", Path: "openspec/specs/mail-routing/spec.md"}, Body: specBodyA},
			{Spec: openspec.Spec{Name: "compact-cli", Path: "openspec/specs/compact-cli/spec.md"}, Body: specBodyB},
		},
		ADRs: []openspec.DecisionDocument{
			{ADR: openspec.ADR{ID: "ADR-0001", Title: "Индексный L0", Path: "docs/adr/ADR-0001-index-l0.md", Status: "accepted"}, Body: adrBody},
		},
	}

	s := state{
		Project: "local",
		Repos:   map[string]struct{ Path, Branch string }{"local": {Path: root, Branch: "main"}},
	}
	s.Data.Rev = 99
	s.Data.Letters = []letter{
		{ID: 200, Task: "t541", Private: new(false), Status: "accepted", Sender: "Агент", Title: "P1: Индексный L0", Body: "Постановка: " + strings.Repeat("многокилобайтный текст постановки задачи ", 55)},
		{ID: 201, Task: "t541", Parent: 200, Private: new(false), Status: "linked", Sender: "Ревьюер", Title: "Уточнение", Body: "Ответ: " + strings.Repeat("подробные комментарии к формату ", 40)},
	}
	tk := task{
		ID: "t541", Number: 541, Title: "Индексный L0", Kind: "work",
		Repo: "local", Branch: "main", State: "plan_review", Plan: 1,
		Parts: []part{{Key: "R1", Text: "Сделать L0 индексным " + strings.Repeat("детали критерия ", 30), Version: 1, State: "missing"}},
	}
	s.Data.Tasks = []task{tk}
	return s, tk, lib
}

func TestContextTierL0IsStrictIndexAndMuchSmallerThanL1(t *testing.T) {
	s, tk, lib := seedContextL0TestState(t)

	c := client{}
	matL0 := c.contextMaterialsWithOptions(context.Background(), s, tk, object{"next": "wait_plan"}, object{}, &lib, "git:abc", "", nil, nil, contextMaterialsOptions{tier: openspec.TierL0})
	matL1 := c.contextMaterialsWithOptions(context.Background(), s, tk, object{"next": "wait_plan"}, object{}, &lib, "git:abc", "", nil, nil, contextMaterialsOptions{tier: openspec.TierL1})

	if matL0["index_only"] != true || matL0["tier"] != openspec.TierL0 {
		t.Fatalf("expected index_only=true and tier=l0, got %+v", matL0)
	}
	itemsL0, _ := matL0["items"].([]object)
	itemsL1, _ := matL1["items"].([]object)
	if len(itemsL0) != 3 || len(itemsL1) != 3 {
		t.Fatalf("expected 3 materials in both l0 and l1, got l0=%d l1=%d", len(itemsL0), len(itemsL1))
	}
	for _, it := range itemsL0 {
		if it["kind"] == "" || it["title"] == "" || it["tier"] != openspec.TierL0 {
			t.Fatalf("l0 item missing core index fields: %+v", it)
		}
		if it["id"] == nil && it["ref"] == nil {
			t.Fatalf("l0 item must provide id or ref: %+v", it)
		}
		if bytesVal, _ := it["bytes"].(int); bytesVal <= 0 {
			t.Fatalf("l0 item must report positive bytes: %+v", it)
		}
		if tokVal, _ := it["tokens_est"].(int); tokVal <= 0 {
			t.Fatalf("l0 item must report positive tokens_est: %+v", it)
		}
		for _, forbidden := range []string{"content", "body", "reason", "requirements"} {
			if _, exists := it[forbidden]; exists {
				t.Fatalf("l0 item must not include %q: %+v", forbidden, it)
			}
		}
	}
	for _, it := range itemsL1 {
		if content, _ := it["content"].(string); content == "" {
			t.Fatalf("l1 item must retain content body: %+v", it)
		}
	}

	rawL0, _ := json.Marshal(matL0)
	rawL1, _ := json.Marshal(matL1)
	if len(rawL0)*2 >= len(rawL1) {
		t.Fatalf("expected l0 materials index (%dB) at least 2x smaller than l1 (%dB)", len(rawL0), len(rawL1))
	}

	// End-to-end taskContext: verify l0 letters have compact metadata only (no text bodies) and much smaller total payload than l1.
	stateRaw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(stateRaw)
	}))
	defer srv.Close()
	api := client{origin: srv.URL, http: srv.Client()}

	ctxL0, err := api.taskContext(context.Background(), []string{"VRN-541", "--tier", "l0"})
	if err != nil {
		t.Fatalf("taskContext l0 failed: %v", err)
	}
	ctxL1, err := api.taskContext(context.Background(), []string{"VRN-541", "--tier", "l1"})
	if err != nil {
		t.Fatalf("taskContext l1 failed: %v", err)
	}
	mailL0, _ := ctxL0["mail"].(object)
	msgsL0, _ := mailL0["messages"].([]object)
	if len(msgsL0) != 2 {
		t.Fatalf("expected 2 letter metadata rows in l0, got %+v", msgsL0)
	}
	for _, msg := range msgsL0 {
		if _, hasText := msg["text"]; hasText {
			t.Fatalf("l0 mail message must not include full text body: %+v", msg)
		}
		if _, hasURL := msg["url"]; hasURL {
			t.Fatalf("l0 mail message must omit verbose url: %+v", msg)
		}
		if bytesVal, _ := msg["bytes"].(int); bytesVal <= 100 {
			t.Fatalf("l0 mail message must report original body bytes: %+v", msg)
		}
		if tokVal, _ := msg["tokens_est"].(int); tokVal <= 0 {
			t.Fatalf("l0 mail message must report positive tokens_est: %+v", msg)
		}
	}
	mailL1, _ := ctxL1["mail"].(object)
	msgsL1, _ := mailL1["messages"].([]object)
	if len(msgsL1) != 2 || msgsL1[0]["text"] == nil {
		t.Fatalf("l1 mail messages must preserve text bodies: %+v", msgsL1)
	}
	fullL0, _ := json.Marshal(ctxL0)
	fullL1, _ := json.Marshal(ctxL1)
	if len(fullL0)*2 >= len(fullL1) {
		t.Fatalf("expected full context --tier l0 (%dB) at least 2x smaller than --tier l1 (%dB)", len(fullL0), len(fullL1))
	}
}
