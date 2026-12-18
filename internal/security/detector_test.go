package security

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
)

func syntheticGitHubPAT() string {
	return "ghp_" + "9xK2mPqR7vN4wL8sT3bF6hJ1cD5zA0yE2uW4"
}

func syntheticAWSKey() string {
	return "AKIA" + "4T7R6Q2M3N5P7K6L"
}

func syntheticPEMPrivateKey() string {
	return strings.Join([]string{
		"-----BEGIN " + "RSA PRIVATE KEY-----",
		"MIIEowIBAAKCAQEA0Z3VS5JJcds3xfn/ygWyF8PbnGy0AHB7Mhgw5n8s9k2l3m4n",
		"-----END " + "RSA PRIVATE KEY-----",
	}, "\n")
}

func TestScanStringDetectsStructuredSecretsWithoutLeakingRawValue(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name   string
		input  string
		secret string
	}{
		{
			name:   "github pat",
			input:  "token=" + syntheticGitHubPAT(),
			secret: syntheticGitHubPAT(),
		},
		{
			name:   "aws access key",
			input:  "AWS_ACCESS_KEY_ID=" + syntheticAWSKey(),
			secret: syntheticAWSKey(),
		},
		{
			name:   "pem private key",
			input:  syntheticPEMPrivateKey(),
			secret: "MIIEowIBAAKCAQEA0Z3VS5JJcds3xfn/ygWyF8PbnGy0AHB7Mhgw5n8s9k2l3m4n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			has, findings, err := HasSecrets(ctx, tc.input)
			if err != nil {
				t.Fatalf("HasSecrets error: %v", err)
			}
			if !has || len(findings) == 0 {
				t.Fatalf("expected secret detection for %s, got findings=%+v", tc.name, findings)
			}
			rawJSON, err := json.Marshal(findings)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(rawJSON), tc.secret) {
				t.Fatalf("findings leaked raw secret: %s", string(rawJSON))
			}
			for _, f := range findings {
				if f.RuleID == "" {
					t.Fatalf("empty RuleID in finding: %+v", f)
				}
				if f.Redacted != "[REDACTED:"+f.RuleID+"]" {
					t.Fatalf("unexpected Redacted marker: %q", f.Redacted)
				}
			}
		})
	}
}

func TestScanStringIgnoresEmptyAndBenignTexts(t *testing.T) {
	ctx := context.Background()
	benign := []string{
		"",
		"   \n\t  ",
		"Обычный текст письма на русском языке без секретов и токенов.",
		"TOP_SECRET_PRIVATE_MAIL_BODY",
		"Please review ADR-0004 and openspec/specs/mail/spec.md before merging.",
		"secret management guide: do not commit .env files",
	}
	for _, text := range benign {
		has, findings, err := HasSecrets(ctx, text)
		if err != nil {
			t.Fatalf("HasSecrets(%q) error: %v", text, err)
		}
		if has || len(findings) != 0 {
			t.Fatalf("false positive on %q: %+v", text, findings)
		}
	}
}

func TestRedactMasksMultipleSecretsDeterministically(t *testing.T) {
	ctx := context.Background()
	ghp := syntheticGitHubPAT()
	aws := syntheticAWSKey()
	input := "first=" + ghp + "\nsecond=" + aws + "\nagain=" + ghp + "\nbenign=hello"

	redacted, findings, err := Redact(ctx, input)
	if err != nil {
		t.Fatalf("Redact error: %v", err)
	}
	if len(findings) < 2 {
		t.Fatalf("expected at least 2 findings, got %+v", findings)
	}
	if strings.Contains(redacted, ghp) || strings.Contains(redacted, aws) {
		t.Fatalf("redacted output still contains raw secret: %s", redacted)
	}
	if !strings.Contains(redacted, "[REDACTED:") || !strings.Contains(redacted, "benign=hello") {
		t.Fatalf("unexpected redacted output: %s", redacted)
	}

	// Benign text is returned unchanged.
	unchanged, none, err := Redact(ctx, "plain text without keys")
	if err != nil || len(none) != 0 || unchanged != "plain text without keys" {
		t.Fatalf("Redact benign = (%q, %+v, %v)", unchanged, none, err)
	}
}

func TestScanAndRedactHonorCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := ScanString(ctx, "token="+syntheticGitHubPAT()); !errors.Is(err, context.Canceled) {
		t.Fatalf("ScanString with cancelled ctx: got %v, want context.Canceled", err)
	}
	if _, _, err := Redact(ctx, "token="+syntheticGitHubPAT()); !errors.Is(err, context.Canceled) {
		t.Fatalf("Redact with cancelled ctx: got %v, want context.Canceled", err)
	}
}

func TestFailClosedOnDetectorInitError(t *testing.T) {
	initErr := errors.New("boom")
	if _, _, err := scanWithDetector(context.Background(), nil, initErr, "hello"); !errors.Is(err, initErr) {
		t.Fatalf("expected fail-closed init error, got %v", err)
	}
	if _, _, err := redactWithDetector(context.Background(), nil, initErr, "hello"); !errors.Is(err, initErr) {
		t.Fatalf("expected fail-closed redact error, got %v", err)
	}
	if _, _, err := scanWithDetector(context.Background(), nil, nil, "hello"); err == nil {
		t.Fatal("expected fail-closed error on nil detector")
	}
}

func TestDetectorConcurrentRaceSafety(t *testing.T) {
	ctx := context.Background()
	ghp := syntheticGitHubPAT()
	aws := syntheticAWSKey()

	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if idx%2 == 0 {
				redacted, findings, err := Redact(ctx, "key="+ghp+" aws="+aws)
				if err != nil {
					t.Errorf("worker %d Redact err: %v", idx, err)
					return
				}
				if len(findings) < 2 || strings.Contains(redacted, ghp) || strings.Contains(redacted, aws) {
					t.Errorf("worker %d unexpected redact: %q findings=%+v", idx, redacted, findings)
				}
			} else {
				has, findings, err := HasSecrets(ctx, "обычный рабочий текст без секретов")
				if err != nil || has || len(findings) != 0 {
					t.Errorf("worker %d unexpected benign scan: has=%v findings=%+v err=%v", idx, has, findings, err)
				}
			}
		}(i)
	}
	wg.Wait()
}
