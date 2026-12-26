package security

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
		RunID:        1259,
		TaskKey:      "VRN-954",
		PartKey:      "R1",
		PlanVersion:  1,
		Phase:        "implement",
		AllowedPaths: []string{"internal/security/", "internal/hook/"},
		Rev:          7871,
		TaintBlocked: false,
		IssuedAt:     now.Unix(),
		ExpiresAt:    now.Add(DefaultPolicyLeaseTTL).Unix(),
	}

	sig, err := SignPolicyLease(base, secret)
	if err != nil {
		t.Fatalf("SignPolicyLease: %v", err)
	}

	t.Run("valid lease and path order invariance", func(t *testing.T) {
		if err := VerifyPolicyLease(base, sig, secret, now.Add(10*time.Second)); err != nil {
			t.Fatalf("VerifyPolicyLease valid: %v", err)
		}
		reordered := base
		reordered.AllowedPaths = []string{"internal/hook/", "internal/security/"}
		if err := VerifyPolicyLease(reordered, sig, secret, now.Add(10*time.Second)); err != nil {
			t.Fatalf("VerifyPolicyLease reordered paths: %v", err)
		}
	})

	t.Run("tampered phase breaks signature", func(t *testing.T) {
		for _, mutatedPhase := range []string{"spec", "review", "", "admin"} {
			tampered := base
			tampered.Phase = mutatedPhase
			err := VerifyPolicyLease(tampered, sig, secret, now.Add(5*time.Second))
			if !errors.Is(err, ErrPolicyLeaseSignature) {
				t.Fatalf("phase=%q: got err=%v, want ErrPolicyLeaseSignature", mutatedPhase, err)
			}
		}
	})

	t.Run("signed empty or unknown phase rejected as invalid", func(t *testing.T) {
		for _, badPhase := range []string{"", "   ", "unknown"} {
			bad := base
			bad.Phase = badPhase
			badSig, err := SignPolicyLease(bad, secret)
			if err != nil {
				t.Fatalf("SignPolicyLease phase=%q: %v", badPhase, err)
			}
			err = VerifyPolicyLease(bad, badSig, secret, now.Add(5*time.Second))
			if !errors.Is(err, ErrPolicyLeaseInvalid) {
				t.Fatalf("phase=%q: got err=%v, want ErrPolicyLeaseInvalid", badPhase, err)
			}
		}
	})

	t.Run("tampered allowed path rev or run_id rejected", func(t *testing.T) {
		tamperedPath := base
		tamperedPath.AllowedPaths = []string{"internal/desk/"}
		if err := VerifyPolicyLease(tamperedPath, sig, secret, now); !errors.Is(err, ErrPolicyLeaseSignature) {
			t.Fatalf("tampered path err=%v, want ErrPolicyLeaseSignature", err)
		}
		tamperedRev := base
		tamperedRev.Rev++
		if err := VerifyPolicyLease(tamperedRev, sig, secret, now); !errors.Is(err, ErrPolicyLeaseSignature) {
			t.Fatalf("tampered rev err=%v, want ErrPolicyLeaseSignature", err)
		}
		tamperedRun := base
		tamperedRun.RunID++
		if err := VerifyPolicyLease(tamperedRun, sig, secret, now); !errors.Is(err, ErrPolicyLeaseSignature) {
			t.Fatalf("tampered run_id err=%v, want ErrPolicyLeaseSignature", err)
		}
	})

	t.Run("expired tainted and over-ttl leases rejected", func(t *testing.T) {
		if err := VerifyPolicyLease(base, sig, secret, time.Unix(base.ExpiresAt, 0)); !errors.Is(err, ErrPolicyLeaseExpired) {
			t.Fatalf("exact expiry err=%v, want ErrPolicyLeaseExpired", err)
		}
		tainted := base
		tainted.TaintBlocked = true
		tSig, err := SignPolicyLease(tainted, secret)
		if err != nil {
			t.Fatalf("SignPolicyLease tainted: %v", err)
		}
		if err := VerifyPolicyLease(tainted, tSig, secret, now); !errors.Is(err, ErrPolicyLeaseTainted) {
			t.Fatalf("tainted err=%v, want ErrPolicyLeaseTainted", err)
		}
		longLease := base
		longLease.ExpiresAt = now.Add(MaxPolicyLeaseTTL + time.Second).Unix()
		lSig, err := SignPolicyLease(longLease, secret)
		if err != nil {
			t.Fatalf("SignPolicyLease long: %v", err)
		}
		if err := VerifyPolicyLease(longLease, lSig, secret, now); !errors.Is(err, ErrPolicyLeaseTTL) {
			t.Fatalf("long ttl err=%v, want ErrPolicyLeaseTTL", err)
		}
	})
}

func TestPolicyLeaseKeyDerivationAndCanonicalNilPaths(t *testing.T) {
	t.Parallel()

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
	if PolicyLeaseKeyID(nil) != "" {
		t.Fatal("empty secret should return empty key id")
	}

	now := time.Unix(1_766_000_000, 0).UTC()
	nilLease := PolicyLease{
		RunID:        1,
		TaskKey:      "VRN-1",
		PartKey:      "R1",
		PlanVersion:  1,
		Phase:        "review",
		AllowedPaths: nil,
		Rev:          1,
		IssuedAt:     now.Unix(),
		ExpiresAt:    now.Add(DefaultPolicyLeaseTTL).Unix(),
	}
	emptyLease := nilLease
	emptyLease.AllowedPaths = []string{}
	sig, err := SignPolicyLease(nilLease, k1)
	if err != nil {
		t.Fatalf("SignPolicyLease nil paths: %v", err)
	}
	if err := VerifyPolicyLease(emptyLease, sig, k1, now); err != nil {
		t.Fatalf("VerifyPolicyLease empty vs nil paths: %v", err)
	}
}

func sampleStructuralPolicyLease(now time.Time) PolicyLease {
	lease := PolicyLease{
		RunID:          2169,
		TaskID:         "task-1223",
		TaskKey:        "VRN-1223",
		PartKey:        "R1",
		PlanVersion:    2,
		Phase:          "implement",
		CriticalStatus: "approved",
		HoldActive:     false,
		AllowedPaths:   []string{"internal/security/", "internal/hook/"},
		Rev:            11894,
		TaintBlocked:   false,
		IssuedAt:       now.Unix(),
		ExpiresAt:      now.Add(DefaultPolicyLeaseTTL).Unix(),
	}
	lease.LeaseFingerprint, _ = lease.ComputeFingerprint()
	return lease
}

func TestStructuralLeaseTupleFingerprint(t *testing.T) {
	t.Parallel()

	now := time.Unix(1_766_500_000, 0).UTC()
	base := sampleStructuralPolicyLease(now)
	fp := base.LeaseFingerprint
	if len(fp) != 64 {
		t.Fatalf("ComputeFingerprint = %q, want 64-char hex", fp)
	}

	// Noise isolation: rev bump and path reordering keep identical structural fingerprint.
	noisy := base
	noisy.Rev += 99
	noisy.AllowedPaths = []string{"internal/hook/", "internal/security/"}
	noisyFP, err := noisy.ComputeFingerprint()
	if err != nil || noisyFP != fp {
		t.Fatalf("expected noise-isolated fingerprint %q, got (%q, %v)", fp, noisyFP, err)
	}

	// Every field in StructuralLeaseTuple must alter the fingerprint.
	baseTuple := base.StructuralTuple(true)
	mutations := []struct {
		name  string
		tuple StructuralLeaseTuple
	}{
		{"run_id", func() StructuralLeaseTuple { c := baseTuple; c.RunID++; return c }()},
		{"task_id", func() StructuralLeaseTuple { c := baseTuple; c.TaskID = "task-other"; return c }()},
		{"part", func() StructuralLeaseTuple { c := baseTuple; c.Part = "R2"; return c }()},
		{"plan_version", func() StructuralLeaseTuple { c := baseTuple; c.PlanVersion++; return c }()},
		{"phase", func() StructuralLeaseTuple { c := baseTuple; c.Phase = "review"; return c }()},
		{"critical_status", func() StructuralLeaseTuple { c := baseTuple; c.CriticalStatus = "pending"; return c }()},
		{"hold_active", func() StructuralLeaseTuple { c := baseTuple; c.HoldActive = true; return c }()},
		{"allowed_paths", func() StructuralLeaseTuple { c := baseTuple; c.AllowedPaths = []string{"internal/security/"}; return c }()},
		{"taint_blocked", func() StructuralLeaseTuple { c := baseTuple; c.TaintBlocked = true; return c }()},
		{"run_active", func() StructuralLeaseTuple { c := baseTuple; c.RunActive = false; return c }()},
	}
	for _, m := range mutations {
		got, err := ComputeLeaseFingerprint(m.tuple)
		if err != nil {
			t.Fatalf("%s: ComputeLeaseFingerprint: %v", m.name, err)
		}
		if got == fp {
			t.Fatalf("%s: expected fingerprint to change from %q", m.name, fp)
		}
	}
}

func TestStructuralLeaseFailClosedVerification(t *testing.T) {
	t.Parallel()

	secret := []byte("structural-lease-secret-2026")
	now := time.Unix(1_766_500_000, 0).UTC()
	base := sampleStructuralPolicyLease(now)

	sig, err := SignPolicyLease(base, secret)
	if err != nil {
		t.Fatalf("SignPolicyLease: %v", err)
	}
	if err := VerifyPolicyLease(base, sig, secret, now.Add(5*time.Second)); err != nil {
		t.Fatalf("VerifyPolicyLease valid structural lease: %v", err)
	}

	t.Run("tampering structural fields breaks signature", func(t *testing.T) {
		tamperedHold := base
		tamperedHold.HoldActive = true
		if err := VerifyPolicyLease(tamperedHold, sig, secret, now); !errors.Is(err, ErrPolicyLeaseSignature) {
			t.Fatalf("tampered hold_active err=%v, want ErrPolicyLeaseSignature", err)
		}
		tamperedCrit := base
		tamperedCrit.CriticalStatus = "pending"
		if err := VerifyPolicyLease(tamperedCrit, sig, secret, now); !errors.Is(err, ErrPolicyLeaseSignature) {
			t.Fatalf("tampered critical_status err=%v, want ErrPolicyLeaseSignature", err)
		}
		tamperedFP := base
		tamperedFP.LeaseFingerprint = "0000000000000000000000000000000000000000000000000000000000000000"
		if err := VerifyPolicyLease(tamperedFP, sig, secret, now); !errors.Is(err, ErrPolicyLeaseSignature) {
			t.Fatalf("tampered lease_fingerprint err=%v, want ErrPolicyLeaseSignature", err)
		}
	})

	t.Run("signed hold_active rejected fail-closed", func(t *testing.T) {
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
	})

	t.Run("signed implement lease with blocked critical_status rejected fail-closed", func(t *testing.T) {
		for _, st := range []string{"pending", "returned", "renew", "unauthorized"} {
			crit := base
			crit.CriticalStatus = st
			crit.LeaseFingerprint, _ = crit.ComputeFingerprint()
			cSig, err := SignPolicyLease(crit, secret)
			if err != nil {
				t.Fatal(err)
			}
			if err := VerifyPolicyLease(crit, cSig, secret, now); !errors.Is(err, ErrPolicyLeaseCritical) {
				t.Fatalf("critical_status=%q err=%v, want ErrPolicyLeaseCritical", st, err)
			}
		}
		reviewCrit := base
		reviewCrit.Phase = "review"
		reviewCrit.CriticalStatus = "pending"
		reviewCrit.LeaseFingerprint, _ = reviewCrit.ComputeFingerprint()
		rSig, err := SignPolicyLease(reviewCrit, secret)
		if err != nil {
			t.Fatal(err)
		}
		if err := VerifyPolicyLease(reviewCrit, rSig, secret, now); err != nil {
			t.Fatalf("review phase with pending critical_status should pass VerifyPolicyLease: %v", err)
		}
	})

	t.Run("signed mismatched lease_fingerprint rejected fail-closed", func(t *testing.T) {
		badFP := base
		badFP.LeaseFingerprint = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		bSig, err := SignPolicyLease(badFP, secret)
		if err != nil {
			t.Fatal(err)
		}
		if err := VerifyPolicyLease(badFP, bSig, secret, now); !errors.Is(err, ErrPolicyLeaseFingerprint) {
			t.Fatalf("mismatched fingerprint err=%v, want ErrPolicyLeaseFingerprint", err)
		}
	})
}
