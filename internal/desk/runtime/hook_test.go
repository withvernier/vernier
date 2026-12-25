package runtime

import (
	"context"
	"crypto/hmac"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"vernier/internal/desk/dbgen"
	"vernier/internal/security"
)

func TestBindingPhaseAndWorktreeFilter(t *testing.T) {
	for _, tc := range []struct{ verdict, state, critical, want string }{
		{"return", "review", "", "spec"},
		{"return", "active", "pending", "spec"},
		{"approve", "review", "", "review"},
		{"approve", "review", "approved", "review"},
		{"approve", "active", "", "implement"},
		{"approve", "active", "approved", "implement"},
		{"approve", "active", "pending", "review"},
		{"approve", "active", "returned", "review"},
		{"approve", "active", "renew", "review"},
		{"approve", "active", "unauthorized", "review"},
	} {
		if got := hookBindingPhase(tc.verdict, tc.state, tc.critical); got != tc.want {
			t.Errorf("%+v gave %q", tc, got)
		}
	}
	root := t.TempDir()
	if !sameOrChildWorktreePath(root, root) || !sameOrChildWorktreePath(root, filepath.Join(root, ".")) {
		t.Fatal("worktree root excluded")
	}
	if sameOrChildWorktreePath(root, root+"-other") || sameOrChildWorktreePath("", root) {
		t.Fatal("unrelated worktree included")
	}
}

func TestPerBearerPolicyLeaseIssuanceAndVerification(t *testing.T) {
	t.Setenv("VRN_HOOK_LEASE_SECRET", "")
	t.Setenv("VRN_HOOK_LEASE_KEY_ID", "")
	t.Setenv("VRN_AGENT_TOKEN", "fallback_agent_tok")

	const bearerTok = "vrn_agt_test"
	if got := extractBearerToken("  bearer " + bearerTok + "  "); got != bearerTok {
		t.Fatalf("extractBearerToken = %q, want %q", got, bearerTok)
	}
	if got := extractBearerToken("Basic abc123"); got != "" {
		t.Fatalf("extractBearerToken(Basic) = %q, want empty", got)
	}

	now := time.Unix(1_766_300_000, 0).UTC()
	cfg := resolveEffectiveHookLeaseConfig(t.Context(), HookLeaseConfig{Now: func() time.Time { return now }}, extractBearerToken("Bearer "+bearerTok))
	if cfg.KeyID != bearerDerivedLeaseKeyID {
		t.Fatalf("KeyID = %q, want %q", cfg.KeyID, bearerDerivedLeaseKeyID)
	}

	resp := HookBindingResponse{
		Rev:     42,
		Project: "demo",
		Binding: &HookBindingItem{
			RunID:        1254,
			TaskKey:      "VRN-947",
			Part:         "R1",
			Plan:         2,
			Phase:        "review",
			Verdict:      "approve",
			PartState:    "review",
			AllowedPaths: []string{"internal/desk/runtime/hook.go", "internal/agentcli/hooks/"},
		},
	}
	AttachPolicyLease(&resp, cfg)
	if resp.PolicyLease == nil || resp.PolicyLeaseSig == "" {
		t.Fatalf("expected signed PolicyLease, got %+v", resp)
	}
	if resp.LeaseKeyID != "bearer-derived" {
		t.Fatalf("LeaseKeyID = %q, want bearer-derived", resp.LeaseKeyID)
	}
	if resp.PolicyLease.Phase != "review" {
		t.Fatalf("PolicyLease.Phase = %q, want review", resp.PolicyLease.Phase)
	}

	clientSecret := security.DeriveBearerLeaseSecret(bearerTok)
	if err := security.VerifyPolicyLease(*resp.PolicyLease, resp.PolicyLeaseSig, clientSecret, now.Add(5*time.Second)); err != nil {
		t.Fatalf("VerifyPolicyLease failed: %v", err)
	}

	// Tampering Phase must invalidate the HMAC signature.
	tampered := *resp.PolicyLease
	tampered.Phase = "implement"
	if err := security.VerifyPolicyLease(tampered, resp.PolicyLeaseSig, clientSecret, now.Add(5*time.Second)); !errors.Is(err, security.ErrPolicyLeaseSignature) {
		t.Fatalf("tampered phase err=%v, want ErrPolicyLeaseSignature", err)
	}

	// Empty Binding.Phase falls back to hookBindingPhase(Verdict, PartState).
	derivedResp := HookBindingResponse{
		Rev:     43,
		Project: "demo",
		Binding: &HookBindingItem{
			RunID:        1255,
			TaskKey:      "VRN-954",
			Part:         "R1",
			Plan:         1,
			Verdict:      "approve",
			PartState:    "active",
			AllowedPaths: []string{"internal/security/"},
		},
	}
	AttachPolicyLease(&derivedResp, cfg)
	if derivedResp.PolicyLease == nil || derivedResp.PolicyLease.Phase != "implement" {
		t.Fatalf("derived Phase = %+v, want implement", derivedResp.PolicyLease)
	}
	if err := security.VerifyPolicyLease(*derivedResp.PolicyLease, derivedResp.PolicyLeaseSig, clientSecret, now); err != nil {
		t.Fatalf("VerifyPolicyLease derived phase: %v", err)
	}

	// Missing Authorization header falls back to VRN_AGENT_TOKEN.
	fallbackCfg := resolveEffectiveHookLeaseConfig(t.Context(), HookLeaseConfig{Now: func() time.Time { return now }}, "")
	wantFallbackSecret := security.DeriveBearerLeaseSecret("fallback_agent_tok")
	if !hmac.Equal(fallbackCfg.Secret, wantFallbackSecret) {
		t.Fatal("expected fallback to VRN_AGENT_TOKEN when Authorization header is absent")
	}

	// Explicit VRN_HOOK_LEASE_SECRET takes precedence over per-bearer token.
	t.Setenv("VRN_HOOK_LEASE_SECRET", "shared-secret")
	explicitCfg := resolveEffectiveHookLeaseConfig(t.Context(), HookLeaseConfig{Now: func() time.Time { return now }}, bearerTok)
	if string(explicitCfg.Secret) != "shared-secret" {
		t.Fatalf("expected VRN_HOOK_LEASE_SECRET precedence, got %q", string(explicitCfg.Secret))
	}
}

func TestReadHookBindingsPropagatesCriticalStatus(t *testing.T) {
	root := t.TempDir()
	num := int32(1198)
	makeRow := func(id int64, verdict, partState, critical string) dbgen.HookListActiveBindingsRow {
		return dbgen.HookListActiveBindingsRow{
			ID:             id,
			TaskID:         "task-1198",
			Number:         &num,
			Part:           "R5",
			PlanRev:        3,
			Root:           root,
			Branch:         "feat/r5",
			BaseSha:        "41349a4306382a9c4573bf69b7b85544022e5ed9",
			Holder:         "worker-r5",
			SessionMode:    "worker",
			Verdict:        verdict,
			PartState:      partState,
			CriticalStatus: critical,
			AllowedPaths:   json.RawMessage(`["internal/desk/runtime/hook.go"]`),
		}
	}

	cases := []struct {
		name           string
		verdict        string
		partState      string
		criticalStatus string
		wantPhase      string
	}{
		{"no_gate", "approve", "active", "", "implement"},
		{"approved", "approve", "active", "approved", "implement"},
		{"pending", "approve", "active", "pending", "review"},
		{"returned", "approve", "active", "returned", "review"},
		{"renew", "approve", "active", "renew", "review"},
		{"unauthorized", "approve", "active", "unauthorized", "review"},
		{"unapproved_plan_with_pending_gate", "return", "active", "pending", "spec"},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := &stubHookBindingDB{
				rev:  int64(100 + i),
				rows: []dbgen.HookListActiveBindingsRow{makeRow(int64(2000+i), tc.verdict, tc.partState, tc.criticalStatus)},
			}
			resp, err := ReadHookBindings(t.Context(), dbgen.New(db), "demo", root, HookBindingFilter{Worktree: root})
			if err != nil {
				t.Fatalf("ReadHookBindings: %v", err)
			}
			if resp.Rev != db.rev || resp.Binding == nil || len(resp.Bindings) != 1 {
				t.Fatalf("unexpected response: %+v", resp)
			}
			if resp.Binding.CriticalStatus != tc.criticalStatus {
				t.Fatalf("CriticalStatus = %q, want %q", resp.Binding.CriticalStatus, tc.criticalStatus)
			}
			if resp.Binding.Phase != tc.wantPhase {
				t.Fatalf("Phase = %q, want %q", resp.Binding.Phase, tc.wantPhase)
			}
		})
	}
}

func TestHookPolicyLeaseBlocksCriticalGate(t *testing.T) {
	now := time.Unix(1_766_300_000, 0).UTC()
	secret := []byte("lease-test-secret")
	cfg := HookLeaseConfig{Secret: secret, KeyID: "test-key", Now: func() time.Time { return now }}

	for _, tc := range []struct {
		name           string
		phase          string
		verdict        string
		partState      string
		criticalStatus string
		wantPhase      string
	}{
		{"empty_gate_allows_implement", "", "approve", "active", "", "implement"},
		{"approved_gate_allows_implement", "", "approve", "active", "approved", "implement"},
		{"pending_gate_blocks_derived", "", "approve", "active", "pending", "review"},
		{"returned_gate_blocks_derived", "", "approve", "active", "returned", "review"},
		{"renew_gate_blocks_derived", "", "approve", "active", "renew", "review"},
		{"unauthorized_gate_blocks_derived", "", "approve", "active", "unauthorized", "review"},
		{"pending_gate_overrides_implement_phase", "implement", "approve", "active", "pending", "review"},
		{"pending_gate_before_plan_approval_stays_spec", "", "return", "active", "pending", "spec"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := HookBindingResponse{
				Rev:     55,
				Project: "demo",
				Binding: &HookBindingItem{
					RunID:          2064,
					TaskKey:        "VRN-1198",
					Part:           "R5",
					Plan:           3,
					Phase:          tc.phase,
					Verdict:        tc.verdict,
					PartState:      tc.partState,
					CriticalStatus: tc.criticalStatus,
					AllowedPaths:   []string{"internal/desk/runtime/hook.go"},
				},
			}
			AttachPolicyLease(&resp, cfg)
			if resp.PolicyLease == nil || resp.PolicyLeaseSig == "" {
				t.Fatalf("expected signed PolicyLease, got %+v", resp)
			}
			if resp.PolicyLease.Phase != tc.wantPhase {
				t.Fatalf("PolicyLease.Phase = %q, want %q", resp.PolicyLease.Phase, tc.wantPhase)
			}
			if err := security.VerifyPolicyLease(*resp.PolicyLease, resp.PolicyLeaseSig, secret, now.Add(5*time.Second)); err != nil {
				t.Fatalf("VerifyPolicyLease failed: %v", err)
			}
		})
	}
}

type stubHookBindingDB struct {
	rev         int64
	rows        []dbgen.HookListActiveBindingsRow
	pendingRows []dbgen.HookListPendingAttentionByRunsRow
}

func (s *stubHookBindingDB) Exec(context.Context, string, ...interface{}) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errors.New("unexpected Exec")
}

func (s *stubHookBindingDB) CopyFrom(context.Context, pgx.Identifier, []string, pgx.CopyFromSource) (int64, error) {
	return 0, errors.New("unexpected CopyFrom")
}

func (s *stubHookBindingDB) QueryRow(context.Context, string, ...interface{}) pgx.Row {
	return stubRevRow{rev: s.rev}
}

func (s *stubHookBindingDB) Query(_ context.Context, sql string, _ ...interface{}) (pgx.Rows, error) {
	if strings.Contains(sql, "HookListPendingAttentionByRuns") {
		return &stubPendingAttentionRows{rows: s.pendingRows, idx: -1}, nil
	}
	return &stubBindingRows{rows: s.rows, idx: -1}, nil
}

type stubPendingAttentionRows struct {
	pgx.Rows
	rows []dbgen.HookListPendingAttentionByRunsRow
	idx  int
}

func (r *stubPendingAttentionRows) Close()     {}
func (r *stubPendingAttentionRows) Err() error { return nil }
func (r *stubPendingAttentionRows) Next() bool {
	r.idx++
	return r.idx < len(r.rows)
}

func (r *stubPendingAttentionRows) Scan(dest ...any) error {
	row := r.rows[r.idx]
	if len(dest) != 7 {
		return fmt.Errorf("unexpected pending attention scan count %d", len(dest))
	}
	*(dest[0].(*int64)) = row.ID
	*(dest[1].(*int64)) = row.AssignedRunID
	*(dest[2].(*int64)) = row.SourceLetterID
	*(dest[3].(*string)) = row.Title
	*(dest[4].(*string)) = row.Body
	*(dest[5].(*bool)) = row.Truncated
	*(dest[6].(*time.Time)) = row.CreatedAt
	return nil
}

func TestReadHookBindingsProjectsSanitizedPendingAttention(t *testing.T) {
	root := t.TempDir()
	num := int32(1209)
	now := time.Unix(1_766_300_000, 0).UTC()
	longBody := strings.Repeat("уточнение ", 60)
	fakeSecret := "ghp_" + "9xK2mPqR7vN4wL8sT3bF6hJ1cD5zA0yE2uW4"

	pending := []dbgen.HookListPendingAttentionByRunsRow{
		{
			ID:             11,
			AssignedRunID:  2095,
			SourceLetterID: 1262,
			Title:          "Уточнение\u202e\nпо\tтреду " + fakeSecret,
			Body:           "Проверь\u200b крайний случай " + fakeSecret + " " + longBody,
			CreatedAt:      now,
		},
		{
			ID:             12,
			AssignedRunID:  9999,
			SourceLetterID: 1263,
			Title:          "Другой запуск",
			Body:           "Не должно попасть в run 2095",
			CreatedAt:      now.Add(time.Second),
		},
	}
	for i := 0; i < 25; i++ {
		pending = append(pending, dbgen.HookListPendingAttentionByRunsRow{
			ID:             int64(100 + i),
			AssignedRunID:  2095,
			SourceLetterID: int64(2000 + i),
			Title:          fmt.Sprintf("Item %d", i),
			Body:           "Short body",
			CreatedAt:      now.Add(time.Duration(i+2) * time.Second),
		})
	}

	db := &stubHookBindingDB{
		rev: 77,
		rows: []dbgen.HookListActiveBindingsRow{{
			ID:           2095,
			TaskID:       "task-1209",
			Number:       &num,
			Part:         "R1",
			PlanRev:      2,
			Root:         root,
			Branch:       "feat/r1",
			BaseSha:      "41349a4306382a9c4573bf69b7b85544022e5ed9",
			Holder:       "worker-r1",
			SessionMode:  "standard",
			Verdict:      "approve",
			PartState:    "missing",
			AllowedPaths: json.RawMessage(`["internal/desk/runtime/hook.go"]`),
		}},
		pendingRows: pending,
	}

	resp, err := ReadHookBindings(t.Context(), dbgen.New(db), "demo", root, HookBindingFilter{RunID: 2095})
	if err != nil {
		t.Fatalf("ReadHookBindings: %v", err)
	}
	if resp.Binding == nil || len(resp.Binding.PendingAttention) != maxPendingAttentionPerRun {
		t.Fatalf("pending count = %d, want %d", len(resp.Binding.PendingAttention), maxPendingAttentionPerRun)
	}
	first := resp.Binding.PendingAttention[0]
	if first.AttentionID != 11 || first.SourceLetterID != 1262 || first.SourceURI != "vernier://self/this/-/letters/1262" {
		t.Fatalf("unexpected identity: %+v", first)
	}
	if strings.Contains(first.Title, fakeSecret) || strings.Contains(first.Excerpt, fakeSecret) {
		t.Fatalf("secret leaked in pending_attention: %+v", first)
	}
	if strings.ContainsAny(first.Title, "\n\r\u202e") || strings.Contains(first.Excerpt, "\u200b") {
		t.Fatalf("control/hidden unicode leaked: %+v", first)
	}
	if !first.Truncated || !strings.HasSuffix(first.Excerpt, "…") {
		t.Fatalf("expected truncated excerpt, got %+v", first)
	}
	for _, item := range resp.Binding.PendingAttention {
		if item.AttentionID == 12 {
			t.Fatalf("unrelated run attention leaked into run 2095: %+v", item)
		}
	}
}

type stubRevRow struct{ rev int64 }

func (r stubRevRow) Scan(dest ...any) error {
	if len(dest) != 1 {
		return fmt.Errorf("unexpected rev scan count %d", len(dest))
	}
	*(dest[0].(*int64)) = r.rev
	return nil
}

type stubBindingRows struct {
	pgx.Rows
	rows []dbgen.HookListActiveBindingsRow
	idx  int
}

func (r *stubBindingRows) Close()     {}
func (r *stubBindingRows) Err() error { return nil }
func (r *stubBindingRows) Next() bool {
	r.idx++
	return r.idx < len(r.rows)
}

func (r *stubBindingRows) Scan(dest ...any) error {
	row := r.rows[r.idx]
	if len(dest) != 21 {
		return fmt.Errorf("unexpected binding scan count %d", len(dest))
	}
	*(dest[0].(*int64)) = row.ID
	*(dest[1].(*string)) = row.TaskID
	*(dest[2].(**int32)) = row.Number
	*(dest[3].(*string)) = row.Part
	*(dest[4].(*int32)) = row.PlanRev
	*(dest[5].(*string)) = row.Root
	*(dest[6].(*string)) = row.Branch
	*(dest[7].(*string)) = row.BaseSha
	*(dest[8].(*string)) = row.Holder
	*(dest[9].(*string)) = row.SessionMode
	*(dest[10].(*string)) = row.WaveID
	*(dest[11].(**int64)) = row.ParentRunID
	*(dest[12].(*bool)) = row.Tainted
	*(dest[13].(*string)) = row.TaintSource
	*(dest[14].(**time.Time)) = row.TaintedAt
	*(dest[15].(**time.Time)) = row.TaintEndorsedAt
	*(dest[16].(*string)) = row.TaintEndorsedBy
	*(dest[17].(*string)) = row.Verdict
	*(dest[18].(*string)) = row.PartState
	*(dest[19].(*string)) = row.CriticalStatus
	*(dest[20].(*json.RawMessage)) = row.AllowedPaths
	return nil
}
