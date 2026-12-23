package transaction

import (
	"strings"
	"testing"
)

func wrapPlanDraftFence(raw string) string {
	return "```vrn-plan\n" + raw + "\n```"
}

func TestExtractProposalPlanDraftSkipsFencedDocExamples(t *testing.T) {
	t.Parallel()

	demo := wrapPlanDraftFence(`[{"Text":"Пример"}]`)
	realPlan := wrapPlanDraftFence(`[{"Text":"Проверить сборку"}]`)

	cases := []struct {
		name string
		body string
		want string
	}{
		{
			name: "four backtick markdown doc example then real plan",
			body: "````markdown\n" + demo + "\n````\n\n" + realPlan,
			want: "Проверить сборку",
		},
		{
			name: "four backtick plain doc example closed by five backticks then real plan",
			body: "````\n" + demo + "\n`````\n\n" + realPlan,
			want: "Проверить сборку",
		},
		{
			name: "four tilde markdown doc example then real plan",
			body: "~~~~markdown\n" + demo + "\n~~~~\n\n" + realPlan,
			want: "Проверить сборку",
		},
		{
			name: "three tilde doc example then real plan",
			body: "~~~markdown\n" + demo + "\n~~~\n\n" + realPlan,
			want: "Проверить сборку",
		},
		{
			name: "three backtick normal fenced doc block containing vrn-plan example then real plan",
			body: "```markdown\nПример формата:\n" + demo + "\n\n" + realPlan,
			want: "Проверить сборку",
		},
		{
			name: "four backtick vrn-plan fence skipped before real three backtick plan",
			body: "````vrn-plan\n[{\"Text\":\"Пример\"}]\n````\n\n" + realPlan,
			want: "Проверить сборку",
		},
		{
			name: "inline backticks on line do not open outer fence",
			body: "```inline```\n\n" + realPlan,
			want: "Проверить сборку",
		},
		{
			name: "control blockquote example then real plan",
			body: "> ```vrn-plan\n> [{\"Text\":\"Пример\"}]\n> ```\n\n" + realPlan,
			want: "Проверить сборку",
		},
		{
			name: "control ordinary top-level plan",
			body: "Описание задачи.\n\n" + realPlan,
			want: "Проверить сборку",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rows, found, err := ExtractProposalPlanDraft(tc.body)
			if err != nil || !found || len(rows) != 1 || rows[0].Text != tc.want {
				t.Fatalf("ExtractProposalPlanDraft got rows=%+v found=%v err=%v, want single row %q", rows, found, err, tc.want)
			}
		})
	}
}

func TestProposalPlanDraftDocExampleOnlyAndAppend(t *testing.T) {
	t.Parallel()

	demo := wrapPlanDraftFence(`[{"Text":"Пример"}]`)
	docBodies := []string{
		"````markdown\n" + demo + "\n````",
		"~~~~markdown\n" + demo + "\n~~~~",
		"```text\nПример:\n" + demo,
	}

	for _, body := range docBodies {
		if rows, found, err := ExtractProposalPlanDraft(body); found || err != nil || len(rows) != 0 {
			t.Fatalf("expected nested doc example to be ignored, got rows=%+v found=%v err=%v for:\n%s", rows, found, err, body)
		}

		appended, err := AppendProposalPlanDraft(body, []Criteria{{Text: "Проверить сборку"}})
		if err != nil {
			t.Fatalf("AppendProposalPlanDraft should allow appending when only doc example exists, got err=%v for:\n%s", err, body)
		}
		if !strings.Contains(appended, demo) {
			t.Fatalf("AppendProposalPlanDraft modified existing doc example:\n%s", appended)
		}
		rows, found, err := ExtractProposalPlanDraft(appended)
		if err != nil || !found || len(rows) != 1 || rows[0].Text != "Проверить сборку" {
			t.Fatalf("expected appended real plan to be extracted, got rows=%+v found=%v err=%v", rows, found, err)
		}
		if _, err := AppendProposalPlanDraft(appended, []Criteria{{Text: "Дубль"}}); err == nil {
			t.Fatalf("expected AppendProposalPlanDraft to reject second top-level vrn-plan block")
		}
	}
}

func TestExtractProposalPlanDraftLineBreaksAndWhitespace(t *testing.T) {
	t.Parallel()

	planJSON := `[{"Text":"Проверить сборку"}]`
	planBlock := wrapPlanDraftFence(planJSON)

	// B4: only LF and CRLF start a top-level fence line; standalone CR and U+2028 do not.
	lineBreakCases := []struct {
		name      string
		body      string
		wantFound bool
	}{
		{name: "LF before fence", body: "Задача\n" + planBlock, wantFound: true},
		{name: "CRLF before and inside fence", body: "Задача\r\n```vrn-plan\r\n" + planJSON + "\r\n```\r\n", wantFound: true},
		{name: "standalone CR before fence", body: "Задача\r" + planBlock, wantFound: false},
		{name: "U+2028 before fence", body: "Задача\u2028" + planBlock, wantFound: false},
	}
	for _, tc := range lineBreakCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rows, found, err := ExtractProposalPlanDraft(tc.body)
			if err != nil || found != tc.wantFound {
				t.Fatalf("got found=%v err=%v, want found=%v err=nil", found, err, tc.wantFound)
			}
			if tc.wantFound && (len(rows) != 1 || rows[0].Text != "Проверить сборку") {
				t.Fatalf("unexpected rows: %+v", rows)
			}
		})
	}

	// B3: Go strings.TrimSpace rejects leading BOM (U+FEFF) before JSON, accepts NEL (U+0085) and tab.
	whitespaceCases := []struct {
		name    string
		prefix  string
		wantErr bool
	}{
		{name: "BOM U+FEFF rejected", prefix: "\uFEFF", wantErr: true},
		{name: "NEL U+0085 trimmed", prefix: "\u0085", wantErr: false},
		{name: "TAB trimmed", prefix: "\t", wantErr: false},
	}
	for _, tc := range whitespaceCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rows, found, err := ExtractProposalPlanDraft(wrapPlanDraftFence(tc.prefix + planJSON))
			if !found {
				t.Fatal("expected vrn-plan block to be found")
			}
			if (err != nil) != tc.wantErr {
				t.Fatalf("got err=%v, wantErr=%v", err, tc.wantErr)
			}
			if !tc.wantErr && (len(rows) != 1 || rows[0].Text != "Проверить сборку") {
				t.Fatalf("unexpected rows: %+v", rows)
			}
		})
	}
}

func TestExtractProposalPlanDraftStrictJSONReference(t *testing.T) {
	t.Parallel()

	// B1: strict int64 decoding for Source.
	sourceCases := []struct {
		name       string
		rawNumber  string
		wantErr    bool
		wantSource int64
	}{
		{name: "small integer", rawNumber: "101", wantErr: false, wantSource: 101},
		{name: "exact int64 beyond float safe int", rawNumber: "9007199254740993", wantErr: false, wantSource: 9007199254740993},
		{name: "float with zero fraction rejected", rawNumber: "101.0", wantErr: true},
		{name: "scientific notation rejected", rawNumber: "1e2", wantErr: true},
		{name: "fraction rejected", rawNumber: "1.5", wantErr: true},
		{name: "int64 overflow rejected", rawNumber: "9223372036854775808", wantErr: true},
	}
	for _, tc := range sourceCases {
		t.Run("B1_"+tc.name, func(t *testing.T) {
			t.Parallel()
			body := wrapPlanDraftFence(`[{"Text":"Документ","Source":` + tc.rawNumber + `}]`)
			rows, found, err := ExtractProposalPlanDraft(body)
			if !found {
				t.Fatal("expected vrn-plan block to be found")
			}
			if (err != nil) != tc.wantErr {
				t.Fatalf("got err=%v, wantErr=%v", err, tc.wantErr)
			}
			if !tc.wantErr && (len(rows) != 1 || rows[0].Source != tc.wantSource) {
				t.Fatalf("got rows=%+v, want Source=%d", rows, tc.wantSource)
			}
		})
	}

	// B2: sequential duplicate key handling for Text.
	dupKeyCases := []struct {
		name     string
		payload  string
		wantErr  bool
		wantText string
	}{
		{name: "number then string preserves type error", payload: `[{"Text":42,"Text":"Сборка"}]`, wantErr: true},
		{name: "string then null preserves string", payload: `[{"Text":"Сборка","Text":null}]`, wantErr: false, wantText: "Сборка"},
		{name: "single number rejected", payload: `[{"Text":42}]`, wantErr: true},
		{name: "single string accepted", payload: `[{"Text":"Сборка"}]`, wantErr: false, wantText: "Сборка"},
	}
	for _, tc := range dupKeyCases {
		t.Run("B2_"+tc.name, func(t *testing.T) {
			t.Parallel()
			rows, found, err := ExtractProposalPlanDraft(wrapPlanDraftFence(tc.payload))
			if !found {
				t.Fatal("expected vrn-plan block to be found")
			}
			if (err != nil) != tc.wantErr {
				t.Fatalf("got err=%v, wantErr=%v", err, tc.wantErr)
			}
			if !tc.wantErr && (len(rows) != 1 || rows[0].Text != tc.wantText) {
				t.Fatalf("got rows=%+v, want Text=%q", rows, tc.wantText)
			}
		})
	}

	// B19 boundary: 4-backtick closing line does not close a 3-backtick vrn-plan fence.
	longClose := "```vrn-plan\n[{\"Text\":\"Пример\"}]\n````\n\n```vrn-plan\n[{\"Text\":\"Сравнить\"}]\n```"
	if _, found, err := ExtractProposalPlanDraft(longClose); !found || err == nil {
		t.Fatalf("expected merged invalid block when 3-backtick vrn-plan closes with 4 backticks, found=%v err=%v", found, err)
	}
}
