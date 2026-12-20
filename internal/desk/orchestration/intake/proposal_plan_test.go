package intake_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vernier/internal/desk/orchestration/intake"
	"vernier/internal/desk/transaction"
	"vernier/internal/security"

	"github.com/google/go-cmp/cmp"
)

func TestProposalPlanDraftParsingAndAudit(t *testing.T) {
	rows := []Criteria{
		{Text: "Add live UI directory flag", Paths: []string{"cmd/vrn-desk/main.go", "internal/desk/http.go"}},
		{Text: "Add cleanup unit tests", Paths: []string{"internal/desk/merge_cleanup_test.go"}, Depends: []string{"R1"}},
	}

	body, err := transaction.AppendProposalPlanDraft("Proposal summary for operator.", rows)
	if err != nil {
		t.Fatalf("appendProposalPlanDraft: %v", err)
	}
	if !strings.Contains(body, "```vrn-plan\n") {
		t.Fatalf("expected vrn-plan fenced block in body:\n%s", body)
	}

	rep, err := security.AuditText(t.Context(), "proposal", body)
	if err != nil {
		t.Fatalf("AuditText: %v", err)
	}
	if !rep.OK || len(rep.Findings) != 0 {
		t.Fatalf("vrn-plan block triggered unexpected security findings: %+v", rep.Findings)
	}

	got, found, err := transaction.ExtractProposalPlanDraft(body)
	if err != nil || !found || len(got) != 2 {
		t.Fatalf("extractProposalPlanDraft: got=%+v found=%v err=%v", got, found, err)
	}
	if got[0].Text != rows[0].Text || len(got[0].Paths) != 2 || len(got[1].Depends) != 1 || got[1].Depends[0] != "R1" {
		t.Fatalf("extracted rows mismatch: %+v", got)
	}

	// Plain body without block returns found=false, err=nil.
	if got, found, err := transaction.ExtractProposalPlanDraft("Regular proposal text"); err != nil || found || len(got) != 0 {
		t.Fatalf("expected no draft for plain body, got=%+v found=%v err=%v", got, found, err)
	}

	// Wrapped object format {"rows": [...]} is also accepted.
	wrapped := "Intro\n\n```vrn-plan\n{\"rows\":[{\"text\":\"Step 1\"}]}\n```"
	if got, found, err := transaction.ExtractProposalPlanDraft(wrapped); err != nil || !found || len(got) != 1 || got[0].Text != "Step 1" {
		t.Fatalf("expected wrapped rows format to parse, got=%+v found=%v err=%v", got, found, err)
	}

	// Invalid JSON returns a clear problem error.
	bad := "Intro\n\n```vrn-plan\n{not-json}\n```"
	if _, found, err := transaction.ExtractProposalPlanDraft(bad); !found || err == nil {
		t.Fatalf("expected parse error for invalid vrn-plan JSON, found=%v err=%v", found, err)
	}

	// Duplicate block is rejected on append.
	if _, err := transaction.AppendProposalPlanDraft(body, rows); err == nil {
		t.Fatal("expected error when appending second vrn-plan block")
	}
}

func TestProposalPlanOneClickTake(t *testing.T) {
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_OV_HUB_REPO", "")

	a := featureProject(t, "")
	repo := a.repos[a.project]
	c := client{handler: a.Handler(testHost)}
	c.read(t)

	t.Run("take proposal with fenced vrn-plan block creates task and approves plan in one click", func(t *testing.T) {
		body := "Предлагаем вынести очистку worktree.\n\n```vrn-plan\n" +
			`[{"text":"Implement merge cleanup","paths":["internal/desk/merge_cleanup.go"]},{"text":"Cover with tests","paths":["internal/desk/merge_cleanup_test.go"],"depends":["R1"]}]` +
			"\n```"
		c.post(t, Command{Action: "receive", Sender: "Агент", Title: "Proposal with fenced plan", Body: body}, 200)
		letter := c.Letters[0]
		if letter.Status != "pending" {
			t.Fatalf("expected pending proposal letter, got %+v", letter)
		}

		taskID := c.post(t, Command{Action: "take", ID: letter.ID, Repo: repo.Key, ApprovePlan: new(true)}, 200)
		created := c.Tasks[len(c.Tasks)-1]
		if created.ID != taskID {
			t.Fatalf("created task mismatch: %+v vs %q", created, taskID)
		}
		if created.State != "results_due" || created.Plan != 1 || len(created.Parts) != 2 {
			t.Fatalf("expected approved plan (results_due, plan=1, 2 parts), got %+v", created)
		}
		if created.Parts[0].Text != "Implement merge cleanup" || created.Parts[1].Text != "Cover with tests" {
			t.Fatalf("unexpected plan parts: %+v", created.Parts)
		}
		if len(created.History) == 0 || created.History[0].Decision != "approve" || created.History[0].Reason != "Утверждено вместе с созданием задачи" {
			t.Fatalf("expected approved plan history entry, got %+v", created.History)
		}
	})

	t.Run("receive with Rows embeds vrn-plan and 1-click take approves it", func(t *testing.T) {
		rows := []Criteria{
			{Text: "Serve live UI dir", Paths: []string{"internal/desk/http.go"}},
		}
		c.post(t, Command{Action: "receive", Sender: "Агент", Title: "Proposal via Rows", Body: "Описание предложения", Rows: rows}, 200)
		letter := c.Letters[0]

		taskID := c.post(t, Command{Action: "take", ID: letter.ID, Repo: repo.Key, ApprovePlan: new(true)}, 200)
		created := c.Tasks[len(c.Tasks)-1]
		if created.ID != taskID || created.State != "results_due" || created.Plan != 1 || len(created.Parts) != 1 {
			t.Fatalf("expected 1-click approved task from receive Rows, got %+v", created)
		}
		if len(created.Parts[0].Paths) != 1 || created.Parts[0].Paths[0] != "internal/desk/http.go" {
			t.Fatalf("expected preserved paths in approved plan, got %+v", created.Parts[0].Paths)
		}
	})

	t.Run("direct Rows on take creates task and approves plan atomically", func(t *testing.T) {
		c.post(t, Command{Action: "receive", Sender: "Вы", Title: "Plain proposal", Body: "No embedded plan"}, 200)
		letter := c.Letters[0]

		taskID := c.post(t, Command{
			Action:      "take",
			ID:          letter.ID,
			Repo:        repo.Key,
			Rows:        []Criteria{{Text: "Direct take criterion"}},
			ApprovePlan: new(true),
		}, 200)
		created := c.Tasks[len(c.Tasks)-1]
		if created.ID != taskID || created.State != "results_due" || created.Plan != 1 || len(created.Parts) != 1 || created.Parts[0].Text != "Direct take criterion" {
			t.Fatalf("expected approved task from direct take Rows, got %+v", created)
		}
	})

	checkTakeRequiresReview(t, &c, repo.Key)

	t.Run("backward compatibility and opt-out and rollback on invalid draft", func(t *testing.T) {
		// Plain take without plan draft stays needs_plan.
		c.post(t, Command{Action: "receive", Title: "No draft", Body: "Simple body"}, 200)
		plainID := c.Letters[0].ID
		c.post(t, Command{Action: "take", ID: plainID, Repo: repo.Key}, 200)
		if got := c.Tasks[len(c.Tasks)-1]; got.State != "needs_plan" || got.Plan != 0 {
			t.Fatalf("plain take must remain needs_plan, got %+v", got)
		}

		// approve_plan=false skips embedded draft auto-approval.
		c.post(t, Command{
			Action: "receive",
			Title:  "Draft opt-out",
			Body:   "With draft\n\n```vrn-plan\n[{\"text\":\"Should stay unused\"}]\n```",
		}, 200)
		optOutID := c.Letters[0].ID
		noApprove := false
		c.post(t, Command{Action: "take", ID: optOutID, Repo: repo.Key, ApprovePlan: &noApprove}, 200)
		if got := c.Tasks[len(c.Tasks)-1]; got.State != "needs_plan" || got.Plan != 0 {
			t.Fatalf("approve_plan=false should skip embedded draft, got %+v", got)
		}

		// Malformed vrn-plan rolls back take atomically (no task created, letter stays pending).
		c.post(t, Command{
			Action: "receive",
			Title:  "Broken draft",
			Body:   "Bad json\n\n```vrn-plan\n[invalid]\n```",
		}, 200)
		brokenID := c.Letters[0].ID
		tasksBefore := len(c.Tasks)
		c.post(t, Command{Action: "take", ID: brokenID, Repo: repo.Key}, 400)
		if len(c.Tasks) != tasksBefore || c.Letters[0].Status != "pending" {
			t.Fatalf("broken vrn-plan must roll back atomically: tasks=%d/%d letter=%+v", len(c.Tasks), tasksBefore, c.Letters[0])
		}

		// Private letter does not auto-extract public plan from confidential body.
		c.post(t, Command{
			Action:  "receive",
			Title:   "Private proposal",
			Private: true,
			Body:    "Confidential\n\n```vrn-plan\n[{\"text\":\"Secret criterion\"}]\n```",
		}, 200)
		privID := c.Letters[0].ID
		c.post(t, Command{Action: "take", ID: privID, ApprovePlan: new(true), Title: "Public task title", Repo: repo.Key}, 200)
		if got := c.Tasks[len(c.Tasks)-1]; got.State != "needs_plan" || got.Plan != 0 {
			t.Fatalf("private letter must not auto-copy plan draft into public plan, got %+v", got)
		}
	})
}

func checkTakeRequiresReview(t *testing.T, c *client, repo string) {
	t.Helper()
	for _, tc := range []struct {
		name    string
		direct  bool
		approve *bool
	}{
		{"embedded draft without consent", false, nil},
		{"direct rows without consent", true, nil},
		{"direct rows with approval disabled", true, new(false)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := []Criteria{{Text: "Review before work"}}
			letter := Command{Action: "receive", Title: tc.name, Sender: "Агент", Body: "Plan proposal"}
			take := Command{Action: "take", Repo: repo, ApprovePlan: tc.approve}
			if tc.direct {
				take.Rows = rows
			} else {
				letter.Rows = rows
			}
			c.post(t, letter, 200)
			take.ID = c.Letters[0].ID
			id := c.post(t, take, 200)
			got := c.Tasks[len(c.Tasks)-1]
			if got.ID != id || got.State != "plan_review" || got.Plan != 1 || len(got.Parts) != 1 || got.Parts[0].Text != rows[0].Text {
				t.Fatalf("expected plan awaiting explicit review, got %+v", got)
			}
		})
	}
}

func TestIsTrustedPlanDraftProvenance(t *testing.T) {
	cases := []struct {
		name     string
		imported bool
		private  bool
		prov     *transaction.LetterDraftProvenance
		want     bool
	}{
		{name: "nil provenance fail-closed", want: false},
		{name: "trusted local human", prov: &transaction.LetterDraftProvenance{Channel: "local", SenderKind: "human", Integrity: "trusted", Confidentiality: "public"}, want: true},
		{name: "trusted local agent", prov: &transaction.LetterDraftProvenance{Channel: "local", SenderKind: "agent", Integrity: "trusted", Confidentiality: "public"}, want: true},
		{name: "trusted system notice", prov: &transaction.LetterDraftProvenance{Channel: "system", SenderKind: "agent", Integrity: "trusted", Confidentiality: "public"}, want: true},
		{name: "untrusted local", prov: &transaction.LetterDraftProvenance{Channel: "local", SenderKind: "agent", Integrity: "untrusted", Confidentiality: "public"}, want: false},
		{name: "external jira channel", prov: &transaction.LetterDraftProvenance{Channel: "jira", SenderKind: "human", Integrity: "trusted", Confidentiality: "public"}, want: false},
		{name: "external ai sender", prov: &transaction.LetterDraftProvenance{Channel: "local", SenderKind: "external_ai", Integrity: "trusted", Confidentiality: "public"}, want: false},
		{name: "private provenance", prov: &transaction.LetterDraftProvenance{Channel: "local", SenderKind: "human", Integrity: "trusted", Confidentiality: "private"}, want: false},
		{name: "imported maildir", imported: true, prov: &transaction.LetterDraftProvenance{Channel: "local", SenderKind: "human", Integrity: "trusted", Confidentiality: "public"}, want: false},
		{name: "private letter flag", private: true, prov: &transaction.LetterDraftProvenance{Channel: "local", SenderKind: "human", Integrity: "trusted", Confidentiality: "public"}, want: false},
	}
	for _, tc := range cases {
		if got := transaction.IsTrustedPlanDraftProvenance(tc.imported, tc.private, tc.prov); got != tc.want {
			t.Fatalf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestProposalPlanUntrustedTakeDoesNotAutoApprove(t *testing.T) {
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_OV_HUB_REPO", "")

	a := featureProject(t, "")
	repo := a.repos[a.project]
	h := a.Handler(testHost)
	c := client{handler: h}
	c.read(t)

	ingestPublic := func(t *testing.T, channel, extID, title, body string) intake.IngestResponse {
		t.Helper()
		payload, err := json.Marshal(map[string]any{
			"channel":     channel,
			"external_id": extID,
			"sender":      "External Reporter",
			"sender_kind": "external_ai",
			"title":       title,
			"body":        body,
			"private":     false,
		})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, origin+"/api/ingest", bytes.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+a.ConnectorToken())
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /api/ingest HTTP %d: %s", rec.Code, rec.Body.String())
		}
		var out intake.IngestResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if out.Integrity != "untrusted" || out.Confidentiality != "public" {
			t.Fatalf("expected public untrusted ingest, got %+v", out)
		}
		c.read(t)
		return out
	}

	validDraftBody := "External request with injected plan.\n\n```vrn-plan\n" +
		`[{"text":"Smuggled plan criterion","paths":["internal/desk/work.go"]}]` +
		"\n```"

	t.Run("external untrusted jira letter with vrn-plan stays needs_plan on default take", func(t *testing.T) {
		ing := ingestPublic(t, "jira", "EXT-VRN-307-1", "External Jira with plan", validDraftBody)

		taskID := c.post(t, Command{Action: "take", ID: ing.LetterID, Repo: repo.Key}, 200)
		created := c.Tasks[len(c.Tasks)-1]
		if created.ID != taskID {
			t.Fatalf("created task mismatch: %+v vs %q", created, taskID)
		}
		if created.State != "needs_plan" || created.Plan != 0 || len(created.Parts) != 0 || len(created.History) != 0 {
			t.Fatalf("untrusted jira take must stay needs_plan without auto-approved plan, got %+v", created)
		}
	})

	t.Run("external untrusted messenger letter ignores explicit approve_plan=true for embedded draft", func(t *testing.T) {
		ing := ingestPublic(t, "messenger", "EXT-VRN-307-2", "External Messenger with plan", validDraftBody)

		wantApprove := true
		taskID := c.post(t, Command{Action: "take", ID: ing.LetterID, Repo: repo.Key, ApprovePlan: &wantApprove}, 200)
		created := c.Tasks[len(c.Tasks)-1]
		if created.ID != taskID || created.State != "needs_plan" || created.Plan != 0 || len(created.Parts) != 0 || len(created.History) != 0 {
			t.Fatalf("untrusted messenger take must not auto-approve embedded draft even with approve_plan=true, got %+v", created)
		}
	})

	t.Run("external untrusted letter with malformed vrn-plan still takes cleanly into needs_plan", func(t *testing.T) {
		malformed := "External body\n\n```vrn-plan\n[not valid json]\n```"
		ing := ingestPublic(t, "jira", "EXT-VRN-307-3", "External Jira with broken plan", malformed)

		taskID := c.post(t, Command{Action: "take", ID: ing.LetterID, Repo: repo.Key}, 200)
		created := c.Tasks[len(c.Tasks)-1]
		if created.ID != taskID || created.State != "needs_plan" || created.Plan != 0 || len(created.Parts) != 0 {
			t.Fatalf("untrusted malformed vrn-plan should be ignored and land in needs_plan, got %+v", created)
		}
	})

	t.Run("agent letter downgraded to untrusted does not auto-approve embedded vrn-plan", func(t *testing.T) {
		payload, err := json.Marshal(Command{
			Action: "receive",
			Rev:    c.Rev,
			Sender: "Система",
			Title:  "Spoofed system proposal",
			Body:   validDraftBody,
		})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, origin+"/api/action", bytes.NewReader(payload))
		req.Header.Set("X-VRN-Desk", "1")
		req.Header.Set("X-VRN-Actor", "agent")
		req.Header.Set("Origin", origin)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("agent receive HTTP %d: %s", rec.Code, rec.Body.String())
		}
		c.read(t)
		letter := c.Letters[0]

		taskID := c.post(t, Command{Action: "take", ID: letter.ID, Repo: repo.Key}, 200)
		created := c.Tasks[len(c.Tasks)-1]
		if created.ID != taskID || created.State != "needs_plan" || created.Plan != 0 || len(created.Parts) != 0 || len(created.History) != 0 {
			t.Fatalf("downgraded untrusted agent letter must stay needs_plan, got %+v", created)
		}
	})
}

func TestProposalPlanDraftParityFieldsAndCases(t *testing.T) {
	cases := []struct {
		name string
		body string
		want []Criteria
	}{
		{
			name: "array lowercase all 6 fields",
			body: "Описание.\n\n```vrn-plan\n" + `[
  {
    "text": "Согласовать парсер черновика плана",
    "paths": ["web/src/lib/proposal-plan-draft.ts", "internal/desk/proposal_plan_test.go"],
    "required_checks": ["Проверены оба регистра ключей", "Показан исходный JSON при ошибке"],
    "source": 371,
    "depends": [],
    "inputs": [{"task": "VRN-280", "part": "R1"}]
  },
  {
    "text": "Проверить отображение зависимостей и длинных путей",
    "paths": ["web/src/components/ui/plan-row-items.tsx"],
    "required_checks": ["Читаемость при 390, 1024 и 1440 px"],
    "source": 372,
    "depends": ["R1"],
    "inputs": [{"task": "VRN-299", "part": "R2"}]
  }
]` + "\n```",
			want: []Criteria{
				{
					Text:           "Согласовать парсер черновика плана",
					Paths:          []string{"web/src/lib/proposal-plan-draft.ts", "internal/desk/proposal_plan_test.go"},
					RequiredChecks: []string{"Проверены оба регистра ключей", "Показан исходный JSON при ошибке"},
					Source:         371,
					Depends:        []string{},
					Inputs:         []InputRef{{Task: "VRN-280", Part: "R1"}},
				},
				{
					Text:           "Проверить отображение зависимостей и длинных путей",
					Paths:          []string{"web/src/components/ui/plan-row-items.tsx"},
					RequiredChecks: []string{"Читаемость при 390, 1024 и 1440 px"},
					Source:         372,
					Depends:        []string{"R1"},
					Inputs:         []InputRef{{Task: "VRN-299", Part: "R2"}},
				},
			},
		},
		{
			name: "array uppercase/PascalCase keys and RequiredChecks ignored",
			body: "```vrn-plan\n" + `[
  {
    "Text": "Утвердить формат с заглавными ключами",
    "Paths": ["web/src/components/ui/plan-draft-block.tsx"],
    "REQUIRED_CHECKS": ["Проверены заглавные ключи"],
    "RequiredChecks": ["Неизвестное поле без подчёркивания"],
    "Source": 401,
    "Depends": ["R1"],
    "Inputs": [{"Task": "VRN-300", "Part": "R1"}]
  }
]` + "\n```",
			want: []Criteria{
				{
					Text:           "Утвердить формат с заглавными ключами",
					Paths:          []string{"web/src/components/ui/plan-draft-block.tsx"},
					RequiredChecks: []string{"Проверены заглавные ключи"},
					Source:         401,
					Depends:        []string{"R1"},
					Inputs:         []InputRef{{Task: "VRN-300", Part: "R1"}},
				},
			},
		},
		{
			name: "wrapped rows object lowercase",
			body: "```vrn-plan\n" + `{"rows":[{"text":"Разобрать обёртку rows","paths":["web/src/lib/plan-rows.ts"],"required_checks":["Обёртка rows не остаётся сырым JSON"],"source":501,"depends":["R1"],"inputs":[{"task":"VRN-301","part":"R1"}]}]}` + "\n```",
			want: []Criteria{
				{
					Text:           "Разобрать обёртку rows",
					Paths:          []string{"web/src/lib/plan-rows.ts"},
					RequiredChecks: []string{"Обёртка rows не остаётся сырым JSON"},
					Source:         501,
					Depends:        []string{"R1"},
					Inputs:         []InputRef{{Task: "VRN-301", Part: "R1"}},
				},
			},
		},
		{
			name: "wrapped Rows object PascalCase",
			body: "```vrn-plan\n" + `{"Rows":[{"Text":"Разобрать обёртку Rows с заглавными ключами","Paths":["web/src/features/task-timeline/timeline.ts"],"Required_Checks":["Оба регистра обёртки Rows совпадают с сервером"],"Source":502,"Depends":["R1","R2"],"Inputs":[{"Task":"VRN-302","Part":"R2"}]}]}` + "\n```",
			want: []Criteria{
				{
					Text:           "Разобрать обёртку Rows с заглавными ключами",
					Paths:          []string{"web/src/features/task-timeline/timeline.ts"},
					RequiredChecks: []string{"Оба регистра обёртки Rows совпадают с сервером"},
					Source:         502,
					Depends:        []string{"R1", "R2"},
					Inputs:         []InputRef{{Task: "VRN-302", Part: "R2"}},
				},
			},
		},
	}

	for _, tc := range cases {
		got, found, err := transaction.ExtractProposalPlanDraft(tc.body)
		if err != nil || !found {
			t.Fatalf("%s: unexpected result found=%v err=%v", tc.name, found, err)
		}
		if diff := cmp.Diff(tc.want, got); diff != "" {
			t.Fatalf("%s (-want +got):\n%s", tc.name, diff)
		}
	}
}

func TestProposalPlanDraftParityBoundariesAndGroupTake(t *testing.T) {
	t.Run("non-executable fences, quotes, multi-block priority, and errors", func(t *testing.T) {
		ignored := []string{
			"Документация:\n\n```vrn-plan-example\n[{\"text\":\"Пример в документации\"}]\n```",
			"Цитата:\n\n> ```vrn-plan\n> [{\"text\":\"Цитата из документации\"}]\n> ```",
			"Тильды:\n\n~~~vrn-plan\n[{\"text\":\"Не серверный блок\"}]\n~~~",
		}
		for _, body := range ignored {
			if got, found, err := transaction.ExtractProposalPlanDraft(body); found || err != nil || len(got) != 0 {
				t.Fatalf("expected non-executable block to be ignored, got=%+v found=%v err=%v for:\n%s", got, found, err, body)
			}
		}

		quotedThenReal := "> ```vrn-plan\n> [{\"text\":\"Цитата\"}]\n> ```\n\n```vrn-plan\n[{\"text\":\"Реальный план\"}]\n```"
		got, found, err := transaction.ExtractProposalPlanDraft(quotedThenReal)
		if err != nil || !found || len(got) != 1 || got[0].Text != "Реальный план" {
			t.Fatalf("expected quote to be skipped and real block extracted: got=%+v found=%v err=%v", got, found, err)
		}

		multi := "```vrn-plan\n[{\"text\":\"Первый блок\"}]\n```\n\n```vrn-plan\n[{\"text\":\"Второй блок\"}]\n```"
		got, found, err = transaction.ExtractProposalPlanDraft(multi)
		if err != nil || !found || len(got) != 1 || got[0].Text != "Первый блок" {
			t.Fatalf("expected first vrn-plan block to win: got=%+v found=%v err=%v", got, found, err)
		}

		badFirst := "```vrn-plan\n{not-json}\n```\n\n```vrn-plan\n[{\"text\":\"Второй блок\"}]\n```"
		if _, found, err := transaction.ExtractProposalPlanDraft(badFirst); !found || err == nil {
			t.Fatalf("expected error on malformed first block even when second is valid, found=%v err=%v", found, err)
		}

		invalidBodies := []string{
			"```vrn-plan\n   \n```",
			"```vrn-plan\n[]\n```",
			"```vrn-plan\n{\"rows\":[]}\n```",
			"```vrn-plan\n[{\"text\":\"Bad source\",\"source\":\"abc\"}]\n```",
			"```vrn-plan\n[{\"text\":\"Bad paths\",\"paths\":\"web/src/\"}]\n```",
			"```vrn-plan\n[{\"text\":\"Bad depends\",\"depends\":42}]\n```",
			"```vrn-plan\n[{\"text\":\"Bad inputs\",\"inputs\":[\"VRN-1\"]}]\n```",
		}
		for _, body := range invalidBodies {
			if _, found, err := transaction.ExtractProposalPlanDraft(body); !found || err == nil {
				t.Fatalf("expected parse error for invalid vrn-plan:\n%s", body)
			}
		}
	})

	t.Run("group take skips embedded vrn-plan auto-approval", func(t *testing.T) {
		t.Setenv("VRN_OV_URL", "")
		t.Setenv("VRN_OV_HUB_REPO", "")

		a := featureProject(t, "")
		repo := a.repos[a.project]
		c := client{handler: a.Handler(testHost)}
		c.read(t)

		body := "Группа задач.\n\n```vrn-plan\n" + `[{"text":"Не должен утвердиться для группы","paths":["web/src/"]}]` + "\n```"
		c.post(t, Command{Action: "receive", Sender: "Агент", Title: "Group proposal", Body: body}, 200)
		letter := c.Letters[0]

		taskID := c.post(t, Command{Action: "take", ID: letter.ID, Repo: repo.Key, ApprovePlan: new(true), Group: true}, 200)
		created := c.Tasks[len(c.Tasks)-1]
		if created.ID != taskID || created.Plan != 0 || len(created.Parts) != 0 || len(created.History) != 0 {
			t.Fatalf("group take must not auto-approve embedded vrn-plan, got %+v", created)
		}
	})
}
