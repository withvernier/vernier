package integrations

import (
	"testing"

	"vernier/internal/gitcheck"
)

func TestPRBranchesFollowActiveCheckout(t *testing.T) {
	active := "feature"
	s := PRService{ActiveBranch: func() string { return active }, BaseBranch: func() string { return "main" }}
	repo := gitcheck.Repository{Branch: "main"}
	for _, current := range []string{"feature", "other"} {
		active = current
		if source, target := s.resolvePRBranches(repo, "", ""); source != current || target != "main" {
			t.Fatalf("branches %q -> %q", source, target)
		}
	}
}

func TestPRServiceConnectNilReceiverDoesNotPanic(t *testing.T) {
	var s *PRService

	if client, _, err := s.Connect(t.Context(), "", ""); err == nil || client != nil {
		t.Fatalf("Connect(nil, empty) = (%v, %v), want nil client and error", client, err)
	}

	client, remote, err := s.ConnectWithToken(t.Context(), "https://github.com/acme/repo.git", "github", "scoped-test-token")
	if err != nil {
		t.Fatalf("ConnectWithToken(nil, explicit remote) unexpected error: %v", err)
	}
	if client == nil {
		t.Fatal("ConnectWithToken(nil, explicit remote) returned nil client")
	}
	if remote.Host != "github.com" {
		t.Fatalf("remote.Host = %q, want github.com", remote.Host)
	}
}
