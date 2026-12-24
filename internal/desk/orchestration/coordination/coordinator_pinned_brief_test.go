package coordination

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
	"vernier/internal/rag"
)

func TestCoordinatorPinnedBriefRoleSlices(t *testing.T) {
	ctx := pinnedBriefWorkerContext(t)
	briefs := []knowledge.PinnedBrief{
		pinnedBriefFixture(knowledge.SharedContextChief, 1, "Chief rules"),
		pinnedBriefFixture(knowledge.SharedContextWorker, 2, "Worker rules"),
		pinnedBriefFixture(knowledge.SharedContextGlobal, 3, "Project rules"),
		pinnedBriefFixture(knowledge.SharedContextPlan, 1, "Plan rules"),
	}
	const wave = "## Wave Shared Convention Block\n\nStay within your assigned paths."
	const global = "## Pinned Brief (global, revision 3)\n\nProject rules"
	for _, tt := range []struct {
		scope knowledge.SharedContextScope
		role  string
	}{
		{knowledge.SharedContextGlobal, ""},
		{knowledge.SharedContextPlan, "## Pinned Brief (plan, revision 1)\n\nPlan rules\n\n"},
		{knowledge.SharedContextWorker, "## Pinned Brief (worker, revision 2)\n\nWorker rules\n\n"},
		{knowledge.SharedContextChief, "## Pinned Brief (chief, revision 1)\n\nChief rules\n\n"},
	} {
		t.Run(string(tt.scope), func(t *testing.T) {
			got := buildPinnedBriefForTest(t, ctx, tt.scope, briefs, wave)
			want := global + "\n\n" + tt.role + wave
			if got.Text != want || got.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(want))) ||
				got.StaleInput || got.Truncated {
				t.Fatalf("brief = %+v, want text %q and its SHA-256", got, want)
			}
		})
	}
}

func TestCoordinatorPinnedBriefDeterministic(t *testing.T) {
	ctx := pinnedBriefWorkerContext(t)
	scope := knowledge.SharedContextWorker
	global := pinnedBriefFixture(knowledge.SharedContextGlobal, 1, "Project rules")
	old := pinnedBriefFixture(scope, 1, "Old rules")
	latest := pinnedBriefFixture(scope, 2, "Worker rules\r\nKeep changes local.\r\n")
	alternative := pinnedBriefFixture(scope, 2, "Worker rules with conflicting text")
	input := []knowledge.PinnedBrief{old, alternative, global, latest}
	got := buildPinnedBriefForTest(t, ctx, scope, input, "Wave rules")
	if !strings.Contains(got.Text, "Worker rules\nKeep changes local.") ||
		strings.Contains(got.Text, "Old rules") || strings.Contains(got.Text, "conflicting text") {
		t.Fatalf("unexpected selected brief: %+v", got)
	}
	reversed := slices.Clone(input)
	slices.Reverse(reversed)
	if again := buildPinnedBriefForTest(t, ctx, scope, reversed, "Wave rules"); again != got {
		t.Fatalf("reversing inputs changed the brief: %+v", again)
	}
	if input[0].Body != old.Body || input[3].Body != latest.Body {
		t.Fatal("builder changed its inputs")
	}
	latest.Revision++
	if updated := buildPinnedBriefForTest(t, ctx, scope, []knowledge.PinnedBrief{global, latest}, "Wave rules"); updated.SHA256 == got.SHA256 {
		t.Fatal("version change with the same body did not change the digest")
	}
}

func TestCoordinatorPinnedBriefStaleInput(t *testing.T) {
	ctx := pinnedBriefWorkerContext(t)
	scope := knowledge.SharedContextWorker
	global := pinnedBriefFixture(knowledge.SharedContextGlobal, 1, "Project rules")
	active := pinnedBriefFixture(scope, 2, "Obsolete instructions")
	stale := active
	stale.Status = knowledge.SharedContextStaleInput
	closedAt := time.Unix(1, 0)
	stale.InvalidatedAt = &closedAt

	got := buildPinnedBriefForTest(t, ctx, scope, []knowledge.PinnedBrief{global, active, stale}, "Wave rules")
	want := "Pinned Brief (worker, revision 2): stale_input\n\n" +
		"## Pinned Brief (global, revision 1)\n\nProject rules\n\nWave rules"
	if got.Text != want || !got.StaleInput || got.Truncated {
		t.Fatalf("stale brief = %+v, want %q", got, want)
	}
	if reversed := buildPinnedBriefForTest(t, ctx, scope, []knowledge.PinnedBrief{stale, active, global}, "Wave rules"); reversed != got {
		t.Fatalf("reversing active and stale revisions changed the brief: %+v", reversed)
	}
	replacement := pinnedBriefFixture(scope, 3, "Rechecked instructions")
	resolved := buildPinnedBriefForTest(t, ctx, scope, []knowledge.PinnedBrief{replacement, stale, global}, "Wave rules")
	if resolved.StaleInput || strings.Contains(resolved.Text, "stale_input") ||
		!strings.Contains(resolved.Text, replacement.Body) || resolved.SHA256 == got.SHA256 {
		t.Fatalf("replacement did not clear the stale marker: %+v", resolved)
	}
}

func TestCoordinatorPinnedBriefVisibility(t *testing.T) {
	ctx := pinnedBriefWorkerContext(t)
	scope := knowledge.SharedContextWorker
	visible := pinnedBriefFixture(scope, 1, "Worker rules")
	baseline := buildPinnedBriefForTest(t, ctx, scope, []knowledge.PinnedBrief{visible}, "")
	for _, tt := range []struct {
		name   string
		change func(*knowledge.PinnedBrief)
	}{
		{"other project", func(b *knowledge.PinnedBrief) { b.ProjectID = "another-project" }},
		{"other role", func(b *knowledge.PinnedBrief) { b.Scope = knowledge.SharedContextChief }},
		{"private", func(b *knowledge.PinnedBrief) { b.Provenance.Confidentiality = rag.ConfidentialityPrivate }},
		{"untrusted", func(b *knowledge.PinnedBrief) {
			b.Provenance.TrustLevel = rag.TrustUntrustedExternal
			b.Provenance.Endorsed = true
		}},
		{"invalidated", func(b *knowledge.PinnedBrief) { b.Status = knowledge.SharedContextInvalidated }},
		{"superseded", func(b *knowledge.PinnedBrief) { b.Status = knowledge.SharedContextSuperseded }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for _, status := range []knowledge.SharedContextStatus{knowledge.SharedContextActive, knowledge.SharedContextStaleInput} {
				hidden := pinnedBriefFixture(scope, 2, strings.Repeat("secret", pinnedBriefMaxBytes))
				hidden.Status = status
				tt.change(&hidden)
				if got := buildPinnedBriefForTest(t, ctx, scope, []knowledge.PinnedBrief{hidden, visible}, ""); got != baseline {
					t.Fatalf("hidden slice with status %q affected the brief: %+v", status, got)
				}
			}
		})
	}
	query := knowledge.SharedContextQuery{ProjectID: visible.ProjectID, Scope: scope}
	if _, err := BuildCoordinatorPinnedBrief(t.Context(), query, []knowledge.PinnedBrief{visible}, "Wave rules"); err == nil {
		t.Fatal("unauthenticated query accepted")
	}
	query.Scope = "unknown"
	if _, err := BuildCoordinatorPinnedBrief(ctx, query, []knowledge.PinnedBrief{visible}, "Wave rules"); err == nil {
		t.Fatal("invalid scope accepted")
	}
}

func TestCoordinatorPinnedBriefBudget(t *testing.T) {
	ctx := pinnedBriefWorkerContext(t)
	scope := knowledge.SharedContextWorker
	t.Run("UTF-8 byte limit includes header and separator", func(t *testing.T) {
		const title = "## Pinned Brief (global, revision 1)\n\n"
		const wave = "Wave rules"
		room := 6000 - len(title) - len(wave) - len("\n\n")
		body := strings.Repeat("界", room/len("界")) + strings.Repeat("x", room%len("界"))
		global := pinnedBriefFixture(knowledge.SharedContextGlobal, 1, body)
		exact := buildPinnedBriefForTest(t, ctx, scope, []knowledge.PinnedBrief{global}, wave)
		if exact.Truncated || exact.Text != title+body+"\n\n"+wave || len(exact.Text) != 6000 {
			t.Fatalf("exact byte limit: bytes=%d truncated=%v", len(exact.Text), exact.Truncated)
		}
		oneOver := buildPinnedBriefForTest(t, ctx, scope, []knowledge.PinnedBrief{global}, wave+"!")
		if !oneOver.Truncated || oneOver.Text != title+body {
			t.Fatalf("expected the wave section to be omitted: bytes=%d truncated=%v", len(oneOver.Text), oneOver.Truncated)
		}
	})
	t.Run("line limit preserves the stale marker", func(t *testing.T) {
		global := pinnedBriefFixture(knowledge.SharedContextGlobal, 1, "Old rules")
		global.Status = knowledge.SharedContextStaleInput
		const marker = "Pinned Brief (global, revision 1): stale_input"
		wave := strings.Repeat("Rule\r\n", 198)
		exact := buildPinnedBriefForTest(t, ctx, scope, []knowledge.PinnedBrief{global}, wave)
		if exact.Truncated || !exact.StaleInput || strings.Count(exact.Text, "\n")+1 != 200 ||
			strings.Contains(exact.Text, "\r") || !strings.HasPrefix(exact.Text, marker+"\n\n") {
			t.Fatalf("exact line limit: lines=%d truncated=%v stale=%v", strings.Count(exact.Text, "\n")+1, exact.Truncated, exact.StaleInput)
		}
		oneOver := buildPinnedBriefForTest(t, ctx, scope, []knowledge.PinnedBrief{global}, wave+"Extra rule")
		if !oneOver.Truncated || !oneOver.StaleInput || oneOver.Text != marker {
			t.Fatalf("expected the marker alone when the wave exceeds the budget: %+v", oneOver)
		}
	})
	t.Run("oversized section leaves room for later sections", func(t *testing.T) {
		global := pinnedBriefFixture(knowledge.SharedContextGlobal, 1, strings.Repeat("x", 6001))
		role := pinnedBriefFixture(scope, 1, "Worker rules")
		got := buildPinnedBriefForTest(t, ctx, scope, []knowledge.PinnedBrief{global, role}, "Wave rules")
		if !got.Truncated || got.Text != "## Pinned Brief (worker, revision 1)\n\nWorker rules\n\nWave rules" {
			t.Fatalf("oversized global section affected remaining sections: %+v", got)
		}
	})
}

func buildPinnedBriefForTest(t *testing.T, ctx context.Context, scope knowledge.SharedContextScope, briefs []knowledge.PinnedBrief, wave string) CoordinatorPinnedBrief {
	t.Helper()
	query := knowledge.SharedContextQuery{ProjectID: "test-project", Scope: scope}
	got, err := BuildCoordinatorPinnedBrief(ctx, query, briefs, wave)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func pinnedBriefWorkerContext(t *testing.T) context.Context {
	t.Helper()
	return deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleAgent})
}

func pinnedBriefFixture(scope knowledge.SharedContextScope, revision int64, body string) knowledge.PinnedBrief {
	return knowledge.PinnedBrief{
		SharedContextRecord: knowledge.SharedContextRecord{
			ProjectID: "test-project",
			Scope:     scope,
			Status:    knowledge.SharedContextActive,
			Provenance: rag.Provenance{
				TrustLevel:      rag.TrustTrustedLocal,
				Confidentiality: rag.ConfidentialityPublic,
			},
		},
		Revision: revision,
		Body:     body,
	}
}
