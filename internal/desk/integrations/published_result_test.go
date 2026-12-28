package integrations

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func basePublishedResultInput(t0 time.Time) PublishedResultInput {
	return PublishedResultInput{
		ResultRef:        "QA-17",
		ExternalKey:      "BILL-42",
		Revision:         1,
		Summary:          "Billing retry timeout fixed and verified",
		Checks:           ChecksPassed,
		Acceptance:       AcceptanceAccepted,
		AcceptanceOrigin: AcceptanceOriginHumanDirect,
		GitMerged:        true,
		ObservedAt:       t0,
		LastVerifiedAt:   t0,
		Basis: []PublishedBasisInput{
			{
				Ref:        "check:eval-91",
				Kind:       "check_proof",
				Tier:       TrustTierT0,
				Origin:     "machine_verified",
				Title:      "A0 suite passed",
				Allowed:    true,
				ObservedAt: t0,
			},
			{
				Ref:        "adr:ADR-0055",
				Kind:       "adr",
				Tier:       TrustTierT1,
				Origin:     "human_direct",
				Title:      "Published result contract",
				Allowed:    true,
				ObservedAt: t0,
			},
		},
	}
}

func TestPublishedResultThreeIndependentAxesAndOrigin(t *testing.T) {
	t0 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

	// GitMerged=true without separate verified release attestation MUST keep deployment unconfirmed.
	in := basePublishedResultInput(t0)
	got, err := ProjectPublishedResult(in)
	if err != nil {
		t.Fatalf("ProjectPublishedResult: %v", err)
	}
	if got.Checks != ChecksPassed || got.Acceptance != AcceptanceAccepted || got.AcceptanceOrigin != AcceptanceOriginHumanDirect || got.Deployment != DeploymentUnconfirmed {
		t.Fatalf("axes = (%s, %s/%s, %s); want (passed, accepted/human_direct, unconfirmed)", got.Checks, got.Acceptance, got.AcceptanceOrigin, got.Deployment)
	}

	// Rejected deployment evidences (git merge, unverified, missing fields) MUST stay unconfirmed.
	for name, ev := range map[string]*DeploymentEvidence{
		"from git merge": {System: "release-bot", Attestation: "rel-1", Verified: true, FromGitMerge: true, ConfirmedAt: t0},
		"git system":     {System: "git", Attestation: "commit-abc", Verified: true, ConfirmedAt: t0},
		"git_merge sys":  {System: "git_merge", Attestation: "merge-1", Verified: true, ConfirmedAt: t0},
		"unverified":     {System: "release-bot", Attestation: "rel-1", Verified: false, ConfirmedAt: t0},
		"no timestamp":   {System: "release-bot", Attestation: "rel-1", Verified: true},
		"no attestation": {System: "release-bot", Verified: true, ConfirmedAt: t0},
	} {
		t.Run(name, func(t *testing.T) {
			candidate := basePublishedResultInput(t0)
			candidate.DeploymentEvidence = ev
			res, err := ProjectPublishedResult(candidate)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if res.Deployment != DeploymentUnconfirmed {
				t.Fatalf("deployment = %q, want unconfirmed", res.Deployment)
			}
		})
	}

	// Standalone verified release attestation confirms deployment independently of checks/origin.
	inConfirmed := basePublishedResultInput(t0)
	inConfirmed.Checks = ChecksStale
	inConfirmed.AcceptanceOrigin = AcceptanceOriginDelegatedAuto
	inConfirmed.GitMerged = false
	inConfirmed.DeploymentEvidence = &DeploymentEvidence{
		System:      "release-bot",
		Attestation: "prod-2026-12-23",
		Verified:    true,
		ConfirmedAt: t0.Add(time.Minute),
	}
	confirmed, err := ProjectPublishedResult(inConfirmed)
	if err != nil {
		t.Fatalf("confirmed projection: %v", err)
	}
	if confirmed.Checks != ChecksStale || confirmed.AcceptanceOrigin != AcceptanceOriginDelegatedAuto || confirmed.Deployment != DeploymentConfirmed {
		t.Fatalf("independent axes broken: %+v", confirmed)
	}

	// Missing or invalid acceptance_origin MUST fail (no silent default to human_direct).
	for _, badOrigin := range []AcceptanceOrigin{"", "autopilot", "external_ai"} {
		bad := basePublishedResultInput(t0)
		bad.AcceptanceOrigin = badOrigin
		if _, err := ProjectPublishedResult(bad); err == nil {
			t.Fatalf("expected error for invalid acceptance_origin %q", badOrigin)
		}
	}
}

func TestPublishedResultFreshnessWindowAndAging(t *testing.T) {
	t0 := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	freshIn := basePublishedResultInput(t0)
	freshIn.FreshnessWindow = 48 * time.Hour
	freshIn.Now = t0.Add(24 * time.Hour)
	fresh, err := ProjectPublishedResult(freshIn)
	if err != nil {
		t.Fatalf("fresh projection: %v", err)
	}
	if fresh.Aging || fresh.FreshnessWindow != "48h0m0s" {
		t.Fatalf("fresh result = aging:%t window:%q; want false, 48h0m0s", fresh.Aging, fresh.FreshnessWindow)
	}

	agedIn := basePublishedResultInput(t0)
	agedIn.FreshnessWindow = 48 * time.Hour
	agedIn.Now = t0.Add(49 * time.Hour)
	aged, err := ProjectPublishedResult(agedIn)
	if err != nil {
		t.Fatalf("aged projection: %v", err)
	}
	if !aged.Aging || aged.FreshnessWindow != "48h0m0s" || aged.LastVerifiedAt != t0.Format(time.RFC3339) {
		t.Fatalf("aged result = aging:%t window:%q last_verified_at:%q", aged.Aging, aged.FreshnessWindow, aged.LastVerifiedAt)
	}
	if aged.Checks != ChecksPassed || aged.Acceptance != AcceptanceAccepted {
		t.Fatalf("aging must not fabricate or overwrite truth axes: %+v", aged)
	}
}

func TestPublishedResultBasisStrictT0T1AndNoInternalLeaks(t *testing.T) {
	t0 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	in := basePublishedResultInput(t0)
	in.Basis = append(in.Basis,
		// Duplicate T0 should be deduplicated.
		PublishedBasisInput{Ref: "check:eval-91", Kind: "check_proof", Tier: TrustTierT0, Origin: "machine_verified", Allowed: true},
		// Valid T1-auto should be retained.
		PublishedBasisInput{Ref: "gate:auto-7", Kind: "acceptance", Tier: TrustTierT1Auto, Origin: "delegated_auto", Title: "Green gate", Allowed: true},
		// Must be excluded: T2..T5, private, disallowed, code path, internal task ID, mismatched AI origin.
		PublishedBasisInput{Ref: "signal:jira-42", Kind: "signal", Tier: TrustTierT2, Origin: "human_direct", Allowed: true},
		PublishedBasisInput{Ref: "docs:huma-v2", Kind: "docs", Tier: TrustTierT3, Origin: "human_direct", Allowed: true},
		PublishedBasisInput{Ref: "note:quarantine-1", Kind: "note", Tier: TrustTierT4, Origin: "human_via_assistant", Allowed: true},
		PublishedBasisInput{Ref: "obs:ai-summary", Kind: "opinion", Tier: TrustTierT5, Origin: "agent_derived", Allowed: true},
		PublishedBasisInput{Ref: "adr:ADR-0099", Kind: "adr", Tier: TrustTierT1, Origin: "human_direct", Private: true, Allowed: true},
		PublishedBasisInput{Ref: "adr:ADR-0098", Kind: "adr", Tier: TrustTierT1, Origin: "human_direct", Allowed: false},
		PublishedBasisInput{Ref: "internal/desk/integrations/mcp.go", Kind: "code", Tier: TrustTierT0, Origin: "machine_verified", Allowed: true},
		PublishedBasisInput{Ref: "task:VRN-1070", Kind: "task", Tier: TrustTierT1, Origin: "human_direct", Allowed: true},
		PublishedBasisInput{Ref: "adr:ADR-0054", Kind: "adr", Tier: TrustTierT1, Origin: "human_direct", Title: "Fixed in internal/desk/mcp.go for VRN-1070", Allowed: true},
		PublishedBasisInput{Ref: "spoof:ai-1", Kind: "adr", Tier: TrustTierT1, Origin: "external_ai", Allowed: true},
	)

	res, err := ProjectPublishedResult(in)
	if err != nil {
		t.Fatalf("ProjectPublishedResult: %v", err)
	}
	if len(res.Basis) != 3 {
		t.Fatalf("basis len = %d (%+v); want 3 safe T0/T1 items", len(res.Basis), res.Basis)
	}

	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	serialized := string(raw)
	for _, forbidden := range []string{
		"internal/desk",
		"mcp.go",
		"VRN-1070",
		"ADR-0099",
		"ADR-0098",
		"jira-42",
		"huma-v2",
		"quarantine-1",
		"ai-summary",
		"spoof:ai-1",
		"hidden",
		"private",
		"git_merged",
	} {
		if strings.Contains(serialized, forbidden) {
			t.Fatalf("serialized PublishedResult leaked %q: %s", forbidden, serialized)
		}
	}

	// Summary or result_ref leaking internal paths or VRN IDs MUST be rejected.
	for _, leak := range []string{"See internal/desk/mcp.go", "Closed VRN-1070", "Updated openspec/architecture.yaml"} {
		bad := basePublishedResultInput(t0)
		bad.Summary = leak
		if _, err := ProjectPublishedResult(bad); err == nil {
			t.Fatalf("expected error for leaking summary %q", leak)
		}
	}
	badRef := basePublishedResultInput(t0)
	badRef.ResultRef = "VRN-1070"
	if _, err := ProjectPublishedResult(badRef); err == nil {
		t.Fatal("expected error when result_ref exposes internal task ID")
	}
}

func TestPublishedResultStaleInputAndWithdrawalLifecycle(t *testing.T) {
	t0 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

	// Underlying hidden T2 basis transitioning to stale_input MUST move PublishedResult to needs_recheck without leaking the T2 item.
	in := basePublishedResultInput(t0)
	in.Basis = append(in.Basis, PublishedBasisInput{
		Ref:        "signal:ticket-42",
		Kind:       "signal",
		Tier:       TrustTierT2,
		Private:    true,
		Allowed:    false,
		StaleInput: true,
	})
	staleRes, err := ProjectPublishedResult(in)
	if err != nil {
		t.Fatalf("stale projection: %v", err)
	}
	if staleRes.Acceptance != AcceptanceNeedsRecheck || staleRes.AcceptanceOrigin != AcceptanceOriginHumanDirect {
		t.Fatalf("expected needs_recheck preserving origin, got %s/%s", staleRes.Acceptance, staleRes.AcceptanceOrigin)
	}
	for _, b := range staleRes.Basis {
		if b.Ref == "signal:ticket-42" {
			t.Fatal("private T2 stale basis leaked into published basis")
		}
	}

	// ApplyStaleInput on active result moves to needs_recheck; withdrawn stays withdrawn with empty summary/basis.
	active, err := ProjectPublishedResult(basePublishedResultInput(t0))
	if err != nil {
		t.Fatalf("active projection: %v", err)
	}
	recheck := active.ApplyStaleInput(t0.Add(time.Hour))
	if recheck.Acceptance != AcceptanceNeedsRecheck || recheck.ObservedAt != t0.Add(time.Hour).Format(time.RFC3339) {
		t.Fatalf("ApplyStaleInput = %+v", recheck)
	}

	withdrawn := active.WithdrawnCopy(2, t0.Add(2*time.Hour))
	if withdrawn.Acceptance != AcceptanceWithdrawn || withdrawn.Summary != "" || len(withdrawn.Basis) != 0 || withdrawn.Revision != 2 {
		t.Fatalf("WithdrawnCopy leaked text or basis: %+v", withdrawn)
	}
	stillWithdrawn := withdrawn.ApplyStaleInput(t0.Add(3 * time.Hour))
	if stillWithdrawn.Acceptance != AcceptanceWithdrawn {
		t.Fatalf("withdrawn result reverted on stale_input: %+v", stillWithdrawn)
	}
}

func TestPublishedResultCustomTaskPrefixLeakProtection(t *testing.T) {
	t0 := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)

	t.Run("custom prefix blocks custom internal IDs in summary identifiers and basis", func(t *testing.T) {
		in := basePublishedResultInput(t0)
		in.TaskPrefix = "app"
		in.Basis = append(in.Basis,
			PublishedBasisInput{Ref: "task:APP-42", Kind: "task", Tier: TrustTierT1, Origin: "human_direct", Allowed: true},
			PublishedBasisInput{Ref: "adr:ADR-0056", Kind: "adr", Tier: TrustTierT1, Origin: "human_direct", Title: "Follow-up for app-42", Allowed: true},
		)

		res, err := ProjectPublishedResult(in)
		if err != nil {
			t.Fatalf("ProjectPublishedResult(APP): %v", err)
		}
		if len(res.Basis) != 2 {
			t.Fatalf("basis len = %d (%+v); want 2 safe items excluding APP-42 basis leaks", len(res.Basis), res.Basis)
		}

		for _, leak := range []string{"Closed APP-42", "Merged app-42 in release"} {
			bad := basePublishedResultInput(t0)
			bad.TaskPrefix = "APP"
			bad.Summary = leak
			if _, err := ProjectPublishedResult(bad); err == nil {
				t.Fatalf("expected error for leaking custom task ID summary %q", leak)
			}
		}

		badRef := basePublishedResultInput(t0)
		badRef.TaskPrefix = "APP"
		badRef.ResultRef = "APP-42"
		if _, err := ProjectPublishedResult(badRef); err == nil {
			t.Fatal("expected error when result_ref exposes custom internal task ID APP-42")
		}

		badExt := basePublishedResultInput(t0)
		badExt.TaskPrefix = "APP"
		badExt.ExternalKey = "app-42"
		if _, err := ProjectPublishedResult(badExt); err == nil {
			t.Fatal("expected error when external_key exposes custom internal task ID app-42")
		}
	})

	t.Run("default VRN control case remains protected when prefix omitted or invalid", func(t *testing.T) {
		for _, prefix := range []string{"", "   ", "bad-prefix"} {
			bad := basePublishedResultInput(t0)
			bad.TaskPrefix = prefix
			bad.Summary = "Closed VRN-1344"
			if _, err := ProjectPublishedResult(bad); err == nil {
				t.Fatalf("prefix=%q: expected error for VRN-1344 leak", prefix)
			}

			ok := basePublishedResultInput(t0)
			ok.TaskPrefix = prefix
			ok.Summary = "External partner ticket APP-42 verified"
			if _, err := ProjectPublishedResult(ok); err != nil {
				t.Fatalf("prefix=%q: unexpected error for non-internal key APP-42: %v", prefix, err)
			}
		}
	})
}
