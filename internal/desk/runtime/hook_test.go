package runtime

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
	"time"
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

	// Independently verify using the exact client derivation formula from internal/hook.DeriveBearerLeaseSecret + VerifyPolicyLease.
	clientSecret := sha256.Sum256([]byte("vernier:policy-lease:v1:" + bearerTok))
	sortedPaths := slices.Clone(resp.PolicyLease.AllowedPaths)
	slices.Sort(sortedPaths)
	canon := *resp.PolicyLease
	canon.AllowedPaths = sortedPaths
	rawCanon, err := json.Marshal(canon)
	if err != nil {
		t.Fatalf("marshal canon lease: %v", err)
	}
	mac := hmac.New(sha256.New, clientSecret[:])
	_, _ = mac.Write(rawCanon)
	wantSig := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(resp.PolicyLeaseSig), []byte(wantSig)) {
		t.Fatalf("signature mismatch: got %q want %q", resp.PolicyLeaseSig, wantSig)
	}

	// Missing Authorization header falls back to VRN_AGENT_TOKEN.
	fallbackCfg := resolveEffectiveHookLeaseConfig(t.Context(), HookLeaseConfig{Now: func() time.Time { return now }}, "")
	wantFallbackSecret := sha256.Sum256([]byte("vernier:policy-lease:v1:fallback_agent_tok"))
	if !hmac.Equal(fallbackCfg.Secret, wantFallbackSecret[:]) {
		t.Fatal("expected fallback to VRN_AGENT_TOKEN when Authorization header is absent")
	}

	// Explicit VRN_HOOK_LEASE_SECRET takes precedence over per-bearer token.
	t.Setenv("VRN_HOOK_LEASE_SECRET", "shared-secret")
	explicitCfg := resolveEffectiveHookLeaseConfig(t.Context(), HookLeaseConfig{Now: func() time.Time { return now }}, bearerTok)
	if string(explicitCfg.Secret) != "shared-secret" {
		t.Fatalf("expected VRN_HOOK_LEASE_SECRET precedence, got %q", string(explicitCfg.Secret))
	}
}
