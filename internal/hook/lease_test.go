package hook

import (
	"errors"
	"testing"
	"time"
)

func TestPolicyLeaseSignAndVerify(t *testing.T) {
	t.Parallel()

	secret := []byte("super-secret-lease-key-2026")
	now := time.Unix(1_766_000_000, 0).UTC()
	base := PolicyLease{
		RunID:        1246,
		TaskKey:      "VRN-943",
		PartKey:      "R1",
		PlanVersion:  2,
		Phase:        string(PhaseImplement),
		AllowedPaths: []string{"internal/hook/", "internal/agentcli/hooks/"},
		Rev:          7788,
		TaintBlocked: false,
		IssuedAt:     now.Unix(),
		ExpiresAt:    now.Add(DefaultPolicyLeaseTTL).Unix(),
	}

	sig, err := SignPolicyLease(base, secret)
	if err != nil {
		t.Fatalf("SignPolicyLease: %v", err)
	}

	t.Run("valid lease passes verification", func(t *testing.T) {
		if err := VerifyPolicyLease(base, sig, secret, now.Add(10*time.Second)); err != nil {
			t.Fatalf("VerifyPolicyLease valid: %v", err)
		}
		// Canonical path order invariance.
		reordered := base
		reordered.AllowedPaths = []string{"internal/agentcli/hooks/", "internal/hook/"}
		if err := VerifyPolicyLease(reordered, sig, secret, now.Add(10*time.Second)); err != nil {
			t.Fatalf("VerifyPolicyLease reordered paths: %v", err)
		}
	})

	t.Run("tampered phase rejected", func(t *testing.T) {
		tampered := base
		tampered.Phase = string(PhaseReview)
		if err := VerifyPolicyLease(tampered, sig, secret, now.Add(5*time.Second)); !errors.Is(err, ErrPolicyLeaseSignature) {
			t.Fatalf("tampered phase err=%v, want ErrPolicyLeaseSignature", err)
		}
	})

	t.Run("tampered allowed path rejected", func(t *testing.T) {
		tampered := base
		tampered.AllowedPaths = []string{"internal/hook/", "internal/desk/"}
		err := VerifyPolicyLease(tampered, sig, secret, now.Add(10*time.Second))
		if !errors.Is(err, ErrPolicyLeaseSignature) {
			t.Fatalf("got err=%v, want ErrPolicyLeaseSignature", err)
		}
	})

	t.Run("tampered rev or run_id rejected", func(t *testing.T) {
		tampered := base
		tampered.Rev++
		if err := VerifyPolicyLease(tampered, sig, secret, now); !errors.Is(err, ErrPolicyLeaseSignature) {
			t.Fatalf("tampered rev err=%v, want ErrPolicyLeaseSignature", err)
		}
		tamperedRun := base
		tamperedRun.RunID++
		if err := VerifyPolicyLease(tamperedRun, sig, secret, now); !errors.Is(err, ErrPolicyLeaseSignature) {
			t.Fatalf("tampered run_id err=%v, want ErrPolicyLeaseSignature", err)
		}
	})

	t.Run("expired lease rejected", func(t *testing.T) {
		if err := VerifyPolicyLease(base, sig, secret, time.Unix(base.ExpiresAt, 0)); !errors.Is(err, ErrPolicyLeaseExpired) {
			t.Fatalf("exact expiry err=%v, want ErrPolicyLeaseExpired", err)
		}
		if err := VerifyPolicyLease(base, sig, secret, time.Unix(base.ExpiresAt+5, 0)); !errors.Is(err, ErrPolicyLeaseExpired) {
			t.Fatalf("past expiry err=%v, want ErrPolicyLeaseExpired", err)
		}
	})

	t.Run("tainted lease rejected even with valid signature", func(t *testing.T) {
		tainted := base
		tainted.TaintBlocked = true
		tSig, err := SignPolicyLease(tainted, secret)
		if err != nil {
			t.Fatalf("SignPolicyLease tainted: %v", err)
		}
		if err := VerifyPolicyLease(tainted, tSig, secret, now.Add(5*time.Second)); !errors.Is(err, ErrPolicyLeaseTainted) {
			t.Fatalf("tainted err=%v, want ErrPolicyLeaseTainted", err)
		}
	})

	t.Run("wrong secret or malformed signature rejected", func(t *testing.T) {
		if err := VerifyPolicyLease(base, sig, []byte("wrong-secret"), now); !errors.Is(err, ErrPolicyLeaseSignature) {
			t.Fatalf("wrong secret err=%v, want ErrPolicyLeaseSignature", err)
		}
		if err := VerifyPolicyLease(base, "", secret, now); !errors.Is(err, ErrPolicyLeaseSignature) {
			t.Fatalf("empty sig err=%v, want ErrPolicyLeaseSignature", err)
		}
		if err := VerifyPolicyLease(base, "not-hex", secret, now); !errors.Is(err, ErrPolicyLeaseSignature) {
			t.Fatalf("malformed sig err=%v, want ErrPolicyLeaseSignature", err)
		}
	})
}

func TestPolicyLeaseTTLCanonicalAndKeyDerivation(t *testing.T) {
	t.Parallel()

	secret := []byte("super-secret-lease-key-2026")
	now := time.Unix(1_766_000_000, 0).UTC()
	base := PolicyLease{
		RunID:        1246,
		TaskKey:      "VRN-943",
		PartKey:      "R1",
		PlanVersion:  2,
		Phase:        string(PhaseImplement),
		AllowedPaths: []string{"internal/hook/"},
		Rev:          7788,
		IssuedAt:     now.Unix(),
		ExpiresAt:    now.Add(DefaultPolicyLeaseTTL).Unix(),
	}

	t.Run("ttl above 60s rejected even when not expired", func(t *testing.T) {
		longLease := base
		longLease.ExpiresAt = now.Add(61 * time.Second).Unix()
		lSig, err := SignPolicyLease(longLease, secret)
		if err != nil {
			t.Fatalf("SignPolicyLease long: %v", err)
		}
		if err := VerifyPolicyLease(longLease, lSig, secret, now.Add(1*time.Second)); !errors.Is(err, ErrPolicyLeaseTTL) {
			t.Fatalf("long ttl err=%v, want ErrPolicyLeaseTTL", err)
		}
	})

	t.Run("nil and empty allowed paths canonicalize identically", func(t *testing.T) {
		nilLease := base
		nilLease.AllowedPaths = nil
		emptyLease := base
		emptyLease.AllowedPaths = []string{}
		nSig, err := SignPolicyLease(nilLease, secret)
		if err != nil {
			t.Fatalf("SignPolicyLease nil paths: %v", err)
		}
		if err := VerifyPolicyLease(emptyLease, nSig, secret, now); err != nil {
			t.Fatalf("VerifyPolicyLease empty vs nil paths: %v", err)
		}
	})

	t.Run("derived bearer secret and key id are deterministic", func(t *testing.T) {
		k1 := DeriveBearerLeaseSecret("vrn_agt_token123")
		k2 := DeriveBearerLeaseSecret("  vrn_agt_token123  ")
		if len(k1) != 32 || string(k1) != string(k2) {
			t.Fatalf("unexpected derived bearer keys: %x vs %x", k1, k2)
		}
		if DeriveBearerLeaseSecret("  ") != nil {
			t.Fatal("empty bearer token should return nil secret")
		}
		id := PolicyLeaseKeyID(k1)
		if len(id) != len("hmac-")+12 || id != PolicyLeaseKeyID(k2) {
			t.Fatalf("unexpected key id: %q", id)
		}
	})
}

func TestPolicyLeaseStructuralHoldAndCriticalStatus(t *testing.T) {
	t.Parallel()

	secret := []byte("hook-structural-lease-secret")
	now := time.Unix(1_766_500_000, 0).UTC()
	base := PolicyLease{
		RunID:          2169,
		TaskID:         "task-1223",
		TaskKey:        "VRN-1223",
		PartKey:        "R1",
		PlanVersion:    2,
		Phase:          string(PhaseImplement),
		CriticalStatus: "approved",
		HoldActive:     false,
		AllowedPaths:   []string{"internal/hook/", "internal/security/"},
		Rev:            11894,
		IssuedAt:       now.Unix(),
		ExpiresAt:      now.Add(DefaultPolicyLeaseTTL).Unix(),
	}
	fp, err := base.ComputeFingerprint()
	if err != nil || len(fp) != 64 {
		t.Fatalf("ComputeFingerprint = (%q, %v)", fp, err)
	}
	base.LeaseFingerprint = fp

	sig, err := SignPolicyLease(base, secret)
	if err != nil {
		t.Fatalf("SignPolicyLease: %v", err)
	}
	if err := VerifyPolicyLease(base, sig, secret, now.Add(5*time.Second)); err != nil {
		t.Fatalf("VerifyPolicyLease valid: %v", err)
	}

	// Active hold is rejected fail-closed even with a valid signature and matching fingerprint.
	held := base
	held.HoldActive = true
	held.LeaseFingerprint, _ = held.ComputeFingerprint()
	hSig, err := SignPolicyLease(held, secret)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyPolicyLease(held, hSig, secret, now); !errors.Is(err, ErrPolicyLeaseHeld) {
		t.Fatalf("held lease err=%v, want ErrPolicyLeaseHeld", err)
	}

	// Implement phase with non-approved critical_status is rejected fail-closed.
	crit := base
	crit.CriticalStatus = "pending"
	crit.LeaseFingerprint, _ = crit.ComputeFingerprint()
	cSig, err := SignPolicyLease(crit, secret)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyPolicyLease(crit, cSig, secret, now); !errors.Is(err, ErrPolicyLeaseCritical) {
		t.Fatalf("critical lease err=%v, want ErrPolicyLeaseCritical", err)
	}

	// Mismatched fingerprint is rejected fail-closed.
	badFP := base
	badFP.LeaseFingerprint = "deadbeef"
	bSig, err := SignPolicyLease(badFP, secret)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyPolicyLease(badFP, bSig, secret, now); !errors.Is(err, ErrPolicyLeaseFingerprint) {
		t.Fatalf("mismatched fingerprint err=%v, want ErrPolicyLeaseFingerprint", err)
	}
}
