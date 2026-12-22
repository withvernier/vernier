package runtime

import (
	"crypto/hmac"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"vernier/internal/security"
)

func TestBindingPhaseAndWorktreeFilter(t *testing.T) {
	for _, tc := range []struct{ verdict, state, want string }{
		{"return", "review", "spec"},
		{"approve", "review", "review"},
		{"approve", "active", "implement"},
	} {
		if got := hookBindingPhase(tc.verdict, tc.state); got != tc.want {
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
