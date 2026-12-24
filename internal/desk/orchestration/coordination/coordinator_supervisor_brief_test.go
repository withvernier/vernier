package coordination_test

import (
	"context"
	"strings"
	"testing"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/rag"
)

func TestSupervisorPinnedBrief(t *testing.T) {
	t.Setenv("VRN_PROMPTS_DIR", t.TempDir())
	r := funcRAGRetriever(func(_ context.Context, query string, _ int) ([]coordinator.RAGContextSnippet, error) {
		return []coordinator.RAGContextSnippet{{
			SourceKey: "brief-test", Title: "Reference", Locator: "urn:reference", Excerpt: "Reference for " + query,
		}}, nil
	})
	f, sup, _ := newSupervisorFixture(t, coordination.WithSupervisorRAGRetriever(r))
	ctx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleOperator})
	project := f.app.project
	repo := f.app.repos[project].Path
	provider := knowledge.NewLocalPG17Provider(f.app.db)
	q := dbgen.New(f.app.db)
	taskID := createEnrichApprovedTask(t, f, "Brief task", []Criteria{{Text: "Keep the prefix stable", Paths: []string{"pkg/a.go"}}})
	dispatch := coordination.CoordinatorDispatch{TaskID: taskID, TaskKey: "VRN-1", PartKey: "R1", PlanVersion: 1}
	const wave = "## Wave conventions\n\nUse the assigned paths."
	var runID int64
	if err := f.app.db.QueryRow(ctx, `INSERT INTO work_run (task_id, plan_rev, part, root, branch, base_sha, convention_block)
		VALUES ($1, 1, 'R1', $2, 'coord/brief', 'base', $3) RETURNING id`, taskID, repo, wave).Scan(&runID); err != nil {
		t.Fatal(err)
	}

	global := supervisorBrief(project, knowledge.SharedContextGlobal, "Project rules\r\nVRN_SESSION_SECRET=example-value")
	worker := supervisorBrief(project, knowledge.SharedContextWorker, "Worker rules")
	basis := knowledge.SharedContextInput{
		SharedContextAnchor: knowledge.SharedContextAnchor{SourceURI: "urn:brief-basis", Revision: "1", ContentSHA256: "basis-digest"},
		Provenance:          worker.Provenance,
	}
	worker.DerivedFrom = []knowledge.SharedContextInput{basis}
	chief := supervisorBrief(project, knowledge.SharedContextChief, "Chief-only rules")
	foreign := supervisorBrief("other-project", knowledge.SharedContextWorker, "Other project rules")
	for _, brief := range []knowledge.PinnedBrief{global, worker, chief, foreign} {
		retainSupervisorBrief(t, ctx, provider, brief)
	}
	const globalPrefix = "## Pinned Brief (global, revision 1)\n\nProject rules\nVRN_SESSION_SECRET=[REDACTED]\n\n"
	buildPrompts := func(title string) []string {
		t.Helper()
		d := dispatch
		d.TaskTitle = title
		prompt, err := sup.BuildPrompt(ctx, q, d, taskID, runID, title, repo, "coord/brief", "main")
		if err != nil {
			t.Fatal(err)
		}
		prompts := []string{prompt}
		for _, native := range []bool{false, true} {
			prompt, err := sup.BuildResumePrompt(ctx, q, d, d, taskID, runID, title, repo, "coord/brief", "main", " M pkg/a.go", title, native)
			if err != nil {
				t.Fatal(err)
			}
			prompts = append(prompts, prompt)
		}
		return prompts
	}
	activePrefix := globalPrefix + "## Pinned Brief (worker, revision 1)\n\nWorker rules\n\n" + wave + "\n\n"
	for _, title := range []string{"First run", "Updated run"} {
		for _, prompt := range buildPrompts(title) {
			assertSupervisorBriefPrompt(t, prompt, activePrefix, title, "stale_input", "Chief-only rules", "Other project rules", "example-value")
		}
	}

	if err := provider.Invalidate(ctx, knowledge.SharedContextInvalidation{
		ProjectID: project, SourceURI: basis.SourceURI, Revision: basis.Revision, Reason: "withdrawn",
	}); err != nil {
		t.Fatal(err)
	}
	stalePrefix := "Pinned Brief (worker, revision 1): stale_input\n\n" + globalPrefix + wave + "\n\n"
	for _, prompt := range buildPrompts("After withdrawal") {
		assertSupervisorBriefPrompt(t, prompt, stalePrefix, "After withdrawal", "Worker rules")
	}

	private := supervisorBrief(project, knowledge.SharedContextWorker, "Private worker rules")
	private.Revision, private.Anchor.Revision = 2, "2"
	private.Provenance.Confidentiality = rag.ConfidentialityPrivate
	basis.Revision = "2"
	private.DerivedFrom = []knowledge.SharedContextInput{basis}
	retainSupervisorBrief(t, ctx, provider, private)
	for _, prompt := range buildPrompts("After replacement") {
		assertSupervisorBriefPrompt(t, prompt, globalPrefix+wave+"\n\n", "After replacement", "Private worker rules", "stale_input")
	}
	if err := provider.Invalidate(ctx, knowledge.SharedContextInvalidation{
		ProjectID: project, SourceURI: basis.SourceURI, Revision: basis.Revision, Reason: "withdrawn",
	}); err != nil {
		t.Fatal(err)
	}
	for _, prompt := range buildPrompts("After private withdrawal") {
		assertSupervisorBriefPrompt(t, prompt, globalPrefix+wave+"\n\n", "After private withdrawal", "Private worker rules", "stale_input")
	}
}

func supervisorBrief(project string, scope knowledge.SharedContextScope, body string) knowledge.PinnedBrief {
	return knowledge.PinnedBrief{
		Revision: 1,
		Body:     body,
		SharedContextRecord: knowledge.SharedContextRecord{
			ProjectID: project,
			Scope:     scope,
			Anchor: knowledge.SharedContextAnchor{
				SourceURI: "urn:brief:" + string(scope), Revision: "1", ContentSHA256: "brief-digest",
			},
			Provenance: rag.Provenance{TrustLevel: rag.TrustTrustedLocal, Confidentiality: rag.ConfidentialityPublic},
		},
	}
}

func retainSupervisorBrief(t *testing.T, ctx context.Context, p *knowledge.LocalPG17Provider, brief knowledge.PinnedBrief) {
	t.Helper()
	if err := p.Retain(ctx, knowledge.SharedContextWrite{Brief: &brief, SessionProvenance: brief.Provenance}); err != nil {
		t.Fatal(err)
	}
}

func assertSupervisorBriefPrompt(t *testing.T, prompt, prefix, title string, forbidden ...string) {
	t.Helper()
	tail, ok := strings.CutPrefix(prompt, prefix)
	if !ok || !strings.Contains(tail, "Reference for "+title) || strings.Contains(tail, "## Wave conventions") {
		t.Fatalf("expected stable prefix %q followed by RAG results for %q, got:\n%s", prefix, title, prompt)
	}
	for _, banned := range forbidden {
		if strings.Contains(prompt, banned) {
			t.Fatalf("unexpected %q in prompt:\n%s", banned, prompt)
		}
	}
}
