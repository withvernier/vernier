package desk

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
)

func TestMigrations044MultiUserIdentityAndTriggers(t *testing.T) {
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-mig-044-")
	app := &App{db: pool}

	_, trace, err := migrationsFor(app).migrateWithTrace(ctx)
	if err != nil {
		t.Fatalf("migrateWithTrace: %v", err)
	}
	if !slices.Contains(trace, "044_multi_user_git_identity_and_sessions.sql") {
		t.Fatalf("expected 044 migration in trace, got %v", trace)
	}
	assertRepeatMigrateNoop(t, ctx, app)

	assertTablesExist(t, ctx, pool,
		"ctx_next.actor",
		"ctx_next.actor_git_identity",
		"ctx_next.project_member",
		"ctx_next.user_session",
		"ctx_next.api_token",
		"ctx_next.actor_encrypted_secret",
		"ctx_next.security_audit_log",
	)

	q := dbgen.New(pool)
	for _, seededID := range []string{"local", "system:green_autopilot", "coordinator:chief"} {
		a, err := q.IdentityGetActor(ctx, seededID)
		if err != nil || a.Kind != "system" {
			t.Fatalf("seeded actor %q = (%+v, %v), want kind=system", seededID, a, err)
		}
	}

	verifyIdentityCRUD(t, ctx, pool, q)
	verifyValidateAnswerTrigger044(t, ctx, pool)
	verifyCriticalHistoryView044(t, ctx, pool)
}

func verifyIdentityCRUD(t *testing.T, ctx context.Context, pool *pgxpool.Pool, q *dbgen.Queries) {
	t.Helper()
	aliceID, now := verifyIdentityActorsAndMembers(t, ctx, q)
	verifyIdentitySessionsTokensAndSecrets(t, ctx, pool, q, aliceID, now)
}

func verifyIdentityActorsAndMembers(t *testing.T, ctx context.Context, q *dbgen.Queries) (string, time.Time) {
	t.Helper()
	alice, err := q.IdentityUpsertActor(ctx, dbgen.IdentityUpsertActorParams{
		ID:          "usr:alice",
		Kind:        "human",
		DisplayName: "Alice",
		AvatarUrl:   "https://gitea.local/avatars/alice.png",
		GitName:     "Alice Dev",
		GitEmail:    "alice@example.org",
	})
	if err != nil || alice.GitEmail != "alice@example.org" {
		t.Fatalf("IdentityUpsertActor alice: (%+v, %v)", alice, err)
	}

	gitID, err := q.IdentityUpsertGitIdentity(ctx, dbgen.IdentityUpsertGitIdentityParams{
		ActorID:           alice.ID,
		Provider:          "gitea",
		Host:              "gitea.corp.local",
		ExternalSubjectID: "4201",
		Login:             "alice",
		Email:             "alice@example.org",
		EmailVerified:     true,
	})
	if err != nil || gitID.ExternalSubjectID != "4201" {
		t.Fatalf("IdentityUpsertGitIdentity: (%+v, %v)", gitID, err)
	}
	foundGit, err := q.IdentityGetGitIdentityBySubject(ctx, dbgen.IdentityGetGitIdentityBySubjectParams{
		Provider:          "gitea",
		Host:              "gitea.corp.local",
		ExternalSubjectID: "4201",
	})
	if err != nil || foundGit.ActorID != alice.ID {
		t.Fatalf("IdentityGetGitIdentityBySubject: (%+v, %v)", foundGit, err)
	}

	now := time.Now().UTC()
	pm, err := q.IdentityUpsertProjectMember(ctx, dbgen.IdentityUpsertProjectMemberParams{
		ProjectID:         "proj-1",
		ActorID:           alice.ID,
		Role:              "maintainer",
		SyncedFromGitPerm: "push",
		SyncedAt:          &now,
	})
	if err != nil || pm.Role != "maintainer" {
		t.Fatalf("IdentityUpsertProjectMember: (%+v, %v)", pm, err)
	}
	gotRole, err := q.IdentityGetProjectMemberRole(ctx, dbgen.IdentityGetProjectMemberRoleParams{
		ProjectID: "proj-1",
		ActorID:   alice.ID,
	})
	if err != nil || gotRole.Role != "maintainer" {
		t.Fatalf("IdentityGetProjectMemberRole: (%+v, %v)", gotRole, err)
	}
	members, err := q.IdentityListProjectMembers(ctx, "proj-1")
	if err != nil || len(members) != 1 || members[0].ActorGitName != "Alice Dev" {
		t.Fatalf("IdentityListProjectMembers: (%+v, %v)", members, err)
	}
	return alice.ID, now
}

func verifyIdentitySessionsTokensAndSecrets(t *testing.T, ctx context.Context, pool *pgxpool.Pool, q *dbgen.Queries, actorID string, now time.Time) {
	t.Helper()
	exp := now.Add(time.Hour)
	if _, err := q.IdentityCreateUserSession(ctx, dbgen.IdentityCreateUserSessionParams{
		TokenHash: "sha256:sess-alice",
		ActorID:   actorID,
		ExpiresAt: exp,
		UserAgent: "VernierApp/1.0",
	}); err != nil {
		t.Fatalf("IdentityCreateUserSession: %v", err)
	}
	activeSess, err := q.IdentityGetActiveUserSessionByHash(ctx, "sha256:sess-alice")
	if err != nil || activeSess.ActorID != actorID {
		t.Fatalf("IdentityGetActiveUserSessionByHash: (%+v, %v)", activeSess, err)
	}
	if err := q.IdentityTouchUserSession(ctx, "sha256:sess-alice"); err != nil {
		t.Fatalf("IdentityTouchUserSession: %v", err)
	}
	if err := q.IdentityRevokeUserSession(ctx, "sha256:sess-alice"); err != nil {
		t.Fatalf("IdentityRevokeUserSession: %v", err)
	}
	if _, err := q.IdentityGetActiveUserSessionByHash(ctx, "sha256:sess-alice"); err == nil {
		t.Fatal("revoked session must not be returned as active")
	}

	tok, err := q.IdentityCreateAPIToken(ctx, dbgen.IdentityCreateAPITokenParams{
		Prefix:     "vrn_pat_",
		TokenHash:  "sha256:tok-alice",
		ActorID:    actorID,
		Role:       "maintainer",
		ProjectIds: []string{"proj-1"},
		Scopes:     []string{"read", "review"},
		Label:      "laptop",
		ExpiresAt:  &exp,
	})
	if err != nil || tok.Prefix != "vrn_pat_" {
		t.Fatalf("IdentityCreateAPIToken: (%+v, %v)", tok, err)
	}
	if activeTok, err := q.IdentityGetActiveAPITokenByHash(ctx, "sha256:tok-alice"); err != nil || activeTok.ID != tok.ID {
		t.Fatalf("IdentityGetActiveAPITokenByHash: (%+v, %v)", activeTok, err)
	}
	if err := q.IdentityRevokeAPIToken(ctx, dbgen.IdentityRevokeAPITokenParams{ID: tok.ID, ActorID: actorID}); err != nil {
		t.Fatalf("IdentityRevokeAPIToken: %v", err)
	}
	if _, err := q.IdentityGetActiveAPITokenByHash(ctx, "sha256:tok-alice"); err == nil {
		t.Fatal("revoked api_token must not be returned as active")
	}

	if _, err := q.IdentityUpsertActorSecret(ctx, dbgen.IdentityUpsertActorSecretParams{
		ActorID:    actorID,
		Provider:   "gitea",
		Host:       "gitea.corp.local",
		ScopeKind:  "pr_publish",
		KeyID:      "k-2026",
		Nonce:      []byte("123456789012"),
		Ciphertext: []byte("sealed-bytes"),
		ExpiresAt:  &exp,
	}); err != nil {
		t.Fatalf("IdentityUpsertActorSecret: %v", err)
	}
	sec, err := q.IdentityGetActorSecret(ctx, dbgen.IdentityGetActorSecretParams{
		ActorID:   actorID,
		Provider:  "gitea",
		Host:      "gitea.corp.local",
		ScopeKind: "pr_publish",
	})
	if err != nil || sec.KeyID != "k-2026" {
		t.Fatalf("IdentityGetActorSecret: (%+v, %v)", sec, err)
	}
	if err := q.IdentityDeleteActorSecret(ctx, dbgen.IdentityDeleteActorSecretParams{
		ActorID:   actorID,
		Provider:  "gitea",
		Host:      "gitea.corp.local",
		ScopeKind: "pr_publish",
	}); err != nil {
		t.Fatalf("IdentityDeleteActorSecret: %v", err)
	}

	auditRow, err := q.IdentityInsertSecurityAuditLog(ctx, dbgen.IdentityInsertSecurityAuditLogParams{
		ActorID:    actorID,
		Action:     "session.create",
		TargetType: "user_session",
		TargetID:   "sha256:sess-alice",
		Outcome:    "ok",
		DetailJson: json.RawMessage(`{"provider":"gitea"}`),
	})
	if err != nil || auditRow.ActorID != actorID {
		t.Fatalf("IdentityInsertSecurityAuditLog: (%+v, %v)", auditRow, err)
	}
	if recent, err := q.IdentityListRecentSecurityAuditLog(ctx, 5); err != nil || len(recent) != 1 {
		t.Fatalf("IdentityListRecentSecurityAuditLog: (%+v, %v)", recent, err)
	}
	if _, err := pool.Exec(ctx, "DELETE FROM ctx_next.security_audit_log WHERE id = $1", auditRow.ID); err == nil {
		t.Fatal("security_audit_log must reject DELETE (append-only)")
	}
}

func seedPlanReviewRequest(t *testing.T, ctx context.Context, pool *pgxpool.Pool, taskID, owner, reviewer string) int64 {
	t.Helper()
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.task(id, kind, title, owner_id) VALUES ($1, 'work', 'Trigger test task', $2)", taskID, owner)
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.criterion(task_id, code, revision, meaning) VALUES ($1, 'C1', 1, 'check')", taskID)
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.plan(task_id, rev, body_ref) VALUES ($1, 1, 'plan:1')", taskID)
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.plan_part(task_id, plan_rev, part) VALUES ($1, 1, 'R1')", taskID)
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.part_criterion(task_id, plan_rev, part, code, revision) VALUES ($1, 1, 'R1', 'C1', 1)", taskID)
	var reqID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO ctx_next.review_request(task_id, plan_rev, part, reviewer, requested_by, artifact_ref)
		VALUES ($1, 1, NULL, $2, 'agent:test', 'plan:1')
		RETURNING id
	`, taskID, reviewer).Scan(&reqID); err != nil {
		t.Fatalf("insert review_request: %v", err)
	}
	return reqID
}

func verifyValidateAnswerTrigger044(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	mustExec(t, ctx, pool, `
		INSERT INTO ctx_next.actor(id, kind, display_name) VALUES
			('usr:viewer', 'human', 'Viewer'),
			('usr:disabled_admin', 'human', 'Disabled Admin')
		ON CONFLICT (id) DO NOTHING
	`)
	mustExec(t, ctx, pool, "UPDATE ctx_next.actor SET disabled_at = now() WHERE id = 'usr:disabled_admin'")
	mustExec(t, ctx, pool, `
		INSERT INTO ctx_next.project_member(project_id, actor_id, role) VALUES
			('proj-1', 'usr:viewer', 'viewer'),
			('proj-1', 'usr:disabled_admin', 'admin')
		ON CONFLICT (project_id, actor_id) DO NOTHING
	`)

	reqLocal := seedPlanReviewRequest(t, ctx, pool, "44444444-4444-4444-4444-444444444401", "local", "local")
	if _, err := pool.Exec(ctx, "INSERT INTO ctx_next.decision(request_id, actor_id, verdict) VALUES ($1, 'usr:viewer', 'approve')", reqLocal); err == nil {
		t.Fatal("viewer must not be allowed to answer review_request assigned to local")
	}
	if _, err := pool.Exec(ctx, "INSERT INTO ctx_next.decision(request_id, actor_id, verdict) VALUES ($1, 'usr:disabled_admin', 'approve')", reqLocal); err == nil {
		t.Fatal("disabled admin must not be allowed to answer review_request")
	}
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.decision(request_id, actor_id, verdict) VALUES ($1, 'usr:alice', 'approve')", reqLocal)

	reqWildcard := seedPlanReviewRequest(t, ctx, pool, "44444444-4444-4444-4444-444444444402", "usr:alice", "*")
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.decision(request_id, actor_id, verdict) VALUES ($1, 'usr:alice', 'approve')", reqWildcard)

	reqAuto := seedPlanReviewRequest(t, ctx, pool, "44444444-4444-4444-4444-444444444403", "local", "local")
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.decision(request_id, actor_id, verdict) VALUES ($1, 'system:green_autopilot', 'approve')", reqAuto)
}

func verifyCriticalHistoryView044(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	insertCritical := func(taskID, owner, reviewer, extID string) bool {
		t.Helper()
		reqID := seedPlanReviewRequest(t, ctx, pool, taskID, owner, reviewer)
		mustExec(t, ctx, pool, "INSERT INTO ctx_next.decision(request_id, actor_id, verdict) VALUES ($1, $2, 'approve')", reqID, reviewer)
		var msgID int64
		if err := pool.QueryRow(ctx, `
			INSERT INTO ctx_next.message(account, thread_key, external_id)
			VALUES ('desk', $1, $1) RETURNING id
		`, extID).Scan(&msgID); err != nil {
			t.Fatalf("insert message: %v", err)
		}
		mustExec(t, ctx, pool, "INSERT INTO ctx_next.letter(id, sender, title, body, private) VALUES ($1, 'agent', 'crit', 'body', false)", msgID)
		mustExec(t, ctx, pool, "INSERT INTO ctx_next.message_task(message_id, task_id) VALUES ($1, $2)", msgID, taskID)
		mustExec(t, ctx, pool, `
			INSERT INTO ctx_next.critical_request(letter_id, task_id, plan_rev, part, baseline, change_text, page_sha256)
			VALUES ($1, $2, 1, 'R1', 'base', 'chg', $3)
		`, msgID, taskID, strings.Repeat("a", 64))
		var allowed bool
		if err := pool.QueryRow(ctx, "SELECT allowed FROM ctx_next.critical_history WHERE letter_id = $1", msgID).Scan(&allowed); err != nil {
			t.Fatalf("query critical_history: %v", err)
		}
		return allowed
	}

	if !insertCritical("44444444-4444-4444-4444-444444444411", "usr:alice", "usr:alice", "crit-alice") {
		t.Fatal("expected critical_history.allowed=true for project member owner & maintainer reviewer")
	}
	if !insertCritical("44444444-4444-4444-4444-444444444412", "local", "local", "crit-local") {
		t.Fatal("expected critical_history.allowed=true for local owner & local reviewer")
	}
	if insertCritical("44444444-4444-4444-4444-444444444413", "usr:outsider", "usr:outsider", "crit-outsider") {
		t.Fatal("expected critical_history.allowed=false for non-member owner/reviewer")
	}
}
