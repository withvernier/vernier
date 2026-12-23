package coord

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/desktest"
	"vernier/internal/gitcheck/gitcmd"
)

const (
	retroTestMain = "pkg/main.go"
	retroTestDep  = "dep/input.go"
	retroTestSide = "side/other.go"
)

func TestRetrospectiveJournal(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	_, pool := suite.Database(t, desktest.Project)
	ctx := t.Context()
	desktest.MustExec(t, ctx, pool, "CREATE TABLE IF NOT EXISTS desk_project (repo text PRIMARY KEY)")
	desktest.MustExec(t, ctx, pool, desktest.LoadMigrationSQL(t, "014_alter_desk_project_ids.sql"))
	desktest.MustExec(t, ctx, pool, "INSERT INTO desk_project(repo) VALUES ('retrospective')")
	t.Setenv("VRN_JOURNAL_DIR", t.TempDir())
	repo, commit := retrospectiveJournalRepo(t)
	journal := Journal{Queries: dbgen.New(pool), Project: "retrospective", WorkDir: repo.Path, References: ReferenceVerifier{repo.Path}}
	at := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	mainObs := retrospectiveJournalObservation(retroTestMain, commit, HotspotWriteScope, 4, at)
	mainObs.Refs = []string{"commit:" + commit}
	sideObs := retrospectiveJournalObservation(retroTestSide, commit, HotspotBlindEdit, 2, at)
	main := recordRetrospectiveTestObservation(t, journal, mainObs)
	side := recordRetrospectiveTestObservation(t, journal, sideObs)

	t.Run("rank, scope, and stable journal links", func(t *testing.T) {
		repeated := mainObs
		repeated.ObservedAt = at.Add(15 * time.Minute)
		replay := recordRetrospectiveTestObservation(t, journal, repeated)
		if replay.ID != main.ID || !replay.UpdatedAt.Equal(main.UpdatedAt) {
			t.Fatalf("reprocessing changed journal link or update time: %+v", replay)
		}
		seedForeignRetrospectiveRows(t, pool, main.ID)
		rows := assertRetrospectiveIDs(t, journal, JournalListFilter{}, main.ID, side.ID)
		observed, _ := rows[0].FactsJSON["observed_at"].(time.Time)
		if rows[0].Kind != JournalKindChronicleNote || rows[0].Confidentiality != "public" ||
			rows[0].FactsJSON["component"] != "sample" || rows[0].FactsJSON["freshness"] != FreshnessFresh ||
			!observed.Equal(at) || rows[0].FactsJSON["commit_sha"] != commit || !slices.Equal(rows[0].RefsJSON, mainObs.Refs) {
			t.Fatalf("incorrect candidate metadata: %+v", rows[0])
		}
		assertRetrospectiveIDs(t, journal, JournalListFilter{Limit: 1}, main.ID)
		assertRetrospectiveIDs(t, journal, JournalListFilter{Paths: []string{"./side/"}, Limit: 1}, side.ID)
		assertRetrospectiveIDs(t, journal, JournalListFilter{Paths: []string{"pkg/main.go.other"}})
		if _, err := journal.List(t.Context(), JournalListFilter{Query: JournalRetrospectiveQuery, Paths: []string{"../pkg"}}); err == nil {
			t.Fatal("invalid focus widened the ranked query")
		}
		shown, err := journal.Get(t.Context(), main.ID)
		if err != nil || shown.ID != rows[0].ID || shown.BodyMarkdown != rows[0].BodyMarkdown {
			t.Fatalf("journal link did not resolve: %+v, %v", shown, err)
		}
	})

	t.Run("expired, missing anchors, and spoofed metadata", func(t *testing.T) {
		verifyRetrospectiveJournalExclusions(t, journal, pool, mainObs, main.ID, side.ID)
	})

	t.Run("direct and one hop changes invalidate old observations", func(t *testing.T) {
		verifyRetrospectiveJournalCodeChanges(t, journal, repo, mainObs, main.ID, side.ID)
	})
}

func verifyRetrospectiveJournalExclusions(t *testing.T, journal Journal, pool *pgxpool.Pool, obs RetrospectiveObservation, main, side int64) {
	t.Helper()
	ctx := t.Context()
	expired := retrospectiveJournalObservation(retroTestMain, obs.CommitSHA, HotspotC4Boundary, 50, obs.ObservedAt.Add(-retrospectiveTTL))
	expiredRow := recordRetrospectiveTestObservation(t, journal, expired)
	desktest.MustExec(t, ctx, pool, "UPDATE coordinator_journal SET pinned = true WHERE id = $1", expiredRow.ID)
	expired.ObservedAt = obs.ObservedAt
	if replay := recordRetrospectiveTestObservation(t, journal, expired); replay.ID != expiredRow.ID {
		t.Fatal("reprocessing the expired evidence created a new journal entry")
	}

	missing := retrospectiveJournalObservation(retroTestMain, obs.CommitSHA, HotspotProtectedEdit, 50, obs.ObservedAt)
	for _, invalid := range []string{"", "1111111111111111111111111111111111111111"} {
		missing.CommitSHA = invalid
		if _, err := journal.RecordRetrospectiveObservation(ctx, missing); err == nil {
			t.Fatalf("write accepted missing anchor %q", invalid)
		}
	}
	missing.CommitSHA = obs.CommitSHA
	missing.Refs = []string{"letter:9223372036854775807"}
	if _, err := journal.RecordRetrospectiveObservation(ctx, missing); err == nil {
		t.Fatal("write accepted an unverified journal reference")
	}
	missing.Refs = nil
	missingRow := recordRetrospectiveTestObservation(t, journal, missing)
	desktest.MustExec(t, ctx, pool, "UPDATE coordinator_journal SET commit_sha = '' WHERE id = $1", missingRow.ID)
	untrusted := retrospectiveJournalObservation(retroTestMain, obs.CommitSHA, HotspotTestAssertion, 50, obs.ObservedAt)
	untrustedRow := recordRetrospectiveTestObservation(t, journal, untrusted)
	desktest.MustExec(t, ctx, pool, "UPDATE coordinator_journal SET facts_json = '{}' WHERE id = $1", untrustedRow.ID)

	worker, err := journal.CreateChronicleNote(ctx, ChronicleWriteRequest{
		Title: "Manual retrospective", BodyMarkdown: "Ordinary worker observation.", Paths: []string{retroTestMain},
		CommitSHA: obs.CommitSHA, Refs: obs.Refs, FactsJSON: map[string]any{
			"candidate_key": obs.Hotspot.Key, "component": "sample", "score": 999, "author_role": AuthorRoleChief,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertRetrospectiveIDs(t, journal, JournalListFilter{}, main, side)
	normal, err := journal.List(ctx, JournalListFilter{Kind: JournalKindChronicleNote, Query: "Manual retrospective"})
	if err != nil || len(normal.Entries) != 1 || normal.Entries[0].ID != worker.ID {
		t.Fatalf("ordinary Chronicle search changed: %+v, %v", normal, err)
	}
}

func verifyRetrospectiveJournalCodeChanges(t *testing.T, journal Journal, repo gitcmd.Repo, obs RetrospectiveObservation, main, side int64) {
	t.Helper()
	writeRetrospectiveTestFile(t, repo.Path, retroTestMain, "package pkg\n")
	retrospectiveTestGit(t, repo, "add", "--", retroTestMain)
	retrospectiveTestGit(t, repo, "commit", "-m", "Change direct code")
	assertRetrospectiveIDs(t, journal, JournalListFilter{}, side)
	if replay := recordRetrospectiveTestObservation(t, journal, obs); replay.ID != main {
		t.Fatal("reprocessing stale direct evidence changed its ID")
	}
	assertRetrospectiveIDs(t, journal, JournalListFilter{}, side)
	retrospectiveTestGit(t, repo, "restore", "--source", obs.CommitSHA, "--", retroTestMain)
	assertRetrospectiveIDs(t, journal, JournalListFilter{}, main, side)

	writeRetrospectiveTestFile(t, repo.Path, retroTestDep, "package dep\nconst Input = 2\n")
	assertRetrospectiveIDs(t, journal, JournalListFilter{}, side)
	if err := os.Remove(filepath.Join(repo.Path, retroTestDep)); err != nil {
		t.Fatal(err)
	}
	retrospectiveTestGit(t, repo, "add", "-A")
	retrospectiveTestGit(t, repo, "commit", "-m", "Remove an imported source file")
	if replay := recordRetrospectiveTestObservation(t, journal, obs); replay.ID != main {
		t.Fatal("reprocessing stale one-hop evidence changed its ID")
	}
	assertRetrospectiveIDs(t, journal, JournalListFilter{}, side)
}

func TestRetrospectiveCodeAnchorMatchesChronicleInputs(t *testing.T) {
	repo, commit := retrospectiveJournalRepo(t)
	for _, name := range []string{retroTestMain, retroTestSide, "pkg/client.ts"} {
		component, digest, err := retrospectiveCodeAnchor(t.Context(), repo, commit, name)
		want := ComputeChronicleSourceInputsDigest(repo.Path, []string{name})
		if err != nil || component != "sample" || digest != want {
			t.Fatalf("%s anchor = %q, %q, %v, want sample and %q", name, component, digest, err, want)
		}
	}
	if _, _, err := retrospectiveCodeAnchor(t.Context(), repo, commit, "pkg/missing.go"); err == nil {
		t.Fatal("missing observed path was accepted")
	}
}

func seedForeignRetrospectiveRows(t *testing.T, pool *pgxpool.Pool, source int64) {
	t.Helper()
	desktest.MustExec(t, t.Context(), pool, `
		INSERT INTO coordinator_journal (
			kind, title, body_markdown, facts_json, paths_json, commit_sha, source_inputs_digest,
			author_role, epistemic_class, retrospective_project_id, retrospective_repository_id,
			retrospective_key, retrospective_score, retrospective_observed_at
		)
		SELECT kind, title, body_markdown, facts_json, paths_json, commit_sha, source_inputs_digest,
			author_role, epistemic_class, scopes.project_id, scopes.repository_id,
			retrospective_key, 100, retrospective_observed_at
		FROM coordinator_journal
		CROSS JOIN LATERAL (VALUES
			(retrospective_project_id, gen_random_uuid()),
			(gen_random_uuid(), retrospective_repository_id)
		) AS scopes(project_id, repository_id)
		WHERE id = $1`, source)
}

func assertRetrospectiveIDs(t *testing.T, journal Journal, filter JournalListFilter, want ...int64) []CoordinatorJournalEntryView {
	t.Helper()
	filter.Query = JournalRetrospectiveQuery
	result, err := journal.List(t.Context(), filter)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]int64, 0, len(result.Entries))
	for _, entry := range result.Entries {
		ids = append(ids, entry.ID)
	}
	if !slices.Equal(ids, want) || result.Total != len(want) {
		t.Fatalf("ranked IDs = %v (total %d), want %v", ids, result.Total, want)
	}
	return result.Entries
}

func recordRetrospectiveTestObservation(t *testing.T, journal Journal, obs RetrospectiveObservation) CoordinatorJournalEntryView {
	t.Helper()
	entry, err := journal.RecordRetrospectiveObservation(t.Context(), obs)
	if err != nil {
		t.Fatal(err)
	}
	return entry
}

func retrospectiveJournalObservation(path, commit string, kind HotspotKind, score int, at time.Time) RetrospectiveObservation {
	signature := HotspotSignature{Kind: kind}
	if kind == HotspotTestAssertion {
		signature.Package, signature.Test = "example/pkg", "TestRegression"
	}
	return RetrospectiveObservation{
		Hotspot: RetrospectiveHotspotProposal{
			Key: (hotspotGroup{"sample", path, signature}).key(), Component: "sample",
			Path: path, Signature: signature, IncidentCount: score,
		},
		CommitSHA: commit, ObservedAt: at,
	}
}

func retrospectiveJournalRepo(t *testing.T) (gitcmd.Repo, string) {
	t.Helper()
	repo := gitcmd.Repo{Path: t.TempDir()}
	retrospectiveTestGit(t, repo, "init", "--template=")
	for name, content := range map[string]string{
		"go.mod":                     "module example\n",
		retroTestMain:                "package pkg\nimport _ \"example/dep\"\n",
		retroTestDep:                 "package dep\nconst Input = 1\n",
		retroTestSide:                "package side\n",
		"pkg/client.ts":              "import { x } from './sub';\n",
		"pkg/sub/index.ts":           "export const x = 1;\n",
		"pkg/sub/unrelated.ts":       "export const y = 2;\n",
		"dep/dep_test.go":            "package dep\n",
		"dep/nested/nested.go":       "package nested\n",
		"openspec/architecture.yaml": "components:\n  - id: sample\n    code: [pkg, side]\n",
	} {
		writeRetrospectiveTestFile(t, repo.Path, name, content)
	}
	retrospectiveTestGit(t, repo, "add", "--all")
	retrospectiveTestGit(t, repo, "commit", "-m", "Observe source")
	return repo, retrospectiveTestGit(t, repo, "rev-parse", "HEAD")
}

func retrospectiveTestGit(t *testing.T, repo gitcmd.Repo, args ...string) string {
	t.Helper()
	out, err := repo.Run(t.Context(), args...)
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return out
}

func writeRetrospectiveTestFile(t *testing.T, dir, name, content string) {
	t.Helper()
	file := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
