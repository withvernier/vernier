package coordinator

import (
	"strings"
	"testing"
)

func feedInChunks(ext *ChiefSummaryStreamExtractor, input string, chunkSize int) (string, int) {
	var out strings.Builder
	cardsSignals := 0
	for i := 0; i < len(input); i += chunkSize {
		end := min(i+chunkSize, len(input))
		delta, entering := ext.Feed(input[i:end])
		out.WriteString(delta)
		if entering {
			cardsSignals++
		}
	}
	return out.String(), cardsSignals
}

func TestChiefSummaryStreamExtractorJSONAndFencesAcrossChunkSizes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "bare json with escapes and unicode",
			input: `{"turn_summary":"Line 1\n\t\"quoted\" \\ \u041f\u0440\u0438\u0432\u0435\u0442 \uD83D\uDE00","silent":false,"action_cards":[{"kind":"plan_proposal","title":"T"}]}`,
			want:  "Line 1\n\t\"quoted\" \\ Привет \U0001F600",
		},
		{
			name:  "fenced vrn-actions with leading whitespace",
			input: "  \n```vrn-actions\n{\"turn_summary\":\"Статус **VRN-570** готов.\",\"silent\":true,\"action_cards\":[]}\n```\n",
			want:  "Статус **VRN-570** готов.",
		},
		{
			name:  "fenced json with prior keys and nested object",
			input: "```json\n{\"silent\":false,\"meta\":{\"turn_summary\":\"ignored\"},\"nums\":[1,2,3],\"turn_summary\":\"Real summary\",\"action_cards\":[]}\n```",
			want:  "Real summary",
		},
		{
			name:  "raw utf8 cyrillic split across chunks",
			input: `{"turn_summary":"Проверка потока: кириллица и юникод","action_cards":[]}`,
			want:  "Проверка потока: кириллица и юникод",
		},
		{
			name:  "unpaired high surrogate followed by plain text",
			input: `{"turn_summary":"a\uD83Db\uD83D\nc","action_cards":[]}`,
			want:  "a\ufffdb\ufffd\nc",
		},
	}

	for _, tc := range cases {
		for _, size := range []int{1, 2, 3, 7, len(tc.input)} {
			ext := NewChiefSummaryStreamExtractor()
			got, signals := feedInChunks(ext, tc.input, size)
			if got != tc.want {
				t.Fatalf("%s (chunk=%d): got %q, want %q", tc.name, size, got, tc.want)
			}
			if signals != 1 {
				t.Fatalf("%s (chunk=%d): enteringCards signals = %d, want 1", tc.name, size, signals)
			}
		}
	}
}

func TestChiefSummaryStreamExtractorPlainTextAndMidStreamFence(t *testing.T) {
	t.Parallel()
	plain := "All tasks are running normally. Check `VRN-570` and:\n```go\nfmt.Println(\"ok\")\n```\nDone."
	for _, size := range []int{1, 5, len(plain)} {
		ext := NewChiefSummaryStreamExtractor()
		got, signals := feedInChunks(ext, plain, size)
		if got != plain || signals != 0 {
			t.Fatalf("plain (chunk=%d): got=%q signals=%d, want %q / 0", size, got, signals, plain)
		}
	}

	mixed := "Краткий анализ.\n```vrn-actions\n{\"turn_summary\":\"Итог хода\",\"action_cards\":[{\"kind\":\"triage_intake\"}]}\n```"
	ext := NewChiefSummaryStreamExtractor()
	got, signals := feedInChunks(ext, mixed, 2)
	if !strings.Contains(got, "Краткий анализ.") || !strings.Contains(got, "Итог хода") || strings.Contains(got, "action_cards") || strings.Contains(got, "vrn-actions") {
		t.Fatalf("mixed output leaked scaffolding or dropped summary: %q", got)
	}
	if signals != 1 {
		t.Fatalf("mixed signals = %d, want 1", signals)
	}
}

func TestChiefSummaryStreamExtractorFeedSnapshot(t *testing.T) {
	t.Parallel()
	ext := NewChiefSummaryStreamExtractor()
	snapshots := []string{
		`{"turn_summary":"Hel`,
		`{"turn_summary":"Hello wor`,
		`{"turn_summary":"Hello world","action_cards":[]}`,
		`{"turn_summary":"Hello world","action_cards":[]}`,
	}
	var out strings.Builder
	signals := 0
	for _, s := range snapshots {
		d, entering := ext.FeedSnapshot(s)
		out.WriteString(d)
		if entering {
			signals++
		}
	}
	if out.String() != "Hello world" || signals != 1 {
		t.Fatalf("FeedSnapshot got %q (signals=%d), want %q (signals=1)", out.String(), signals, "Hello world")
	}

	// Commentary snapshot followed by final vrn-actions snapshot transitions cleanly.
	ext2 := NewChiefSummaryStreamExtractor()
	d1, e1 := ext2.FeedSnapshot("Checking active runs...")
	d2, e2 := ext2.FeedSnapshot("```vrn-actions\n{\"turn_summary\":\"Queue is clean\",\"action_cards\":[]}\n```")
	if d1 != "Checking active runs..." || e1 {
		t.Fatalf("commentary snapshot: d1=%q e1=%v", d1, e1)
	}
	if d2 != "Queue is clean" || !e2 {
		t.Fatalf("final snapshot: d2=%q e2=%v", d2, e2)
	}
}
