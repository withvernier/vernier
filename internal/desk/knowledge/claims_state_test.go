package knowledge

import (
	"encoding/json"
	"testing"
)

func TestClaimSnapshotDistinguishesUnreachableAndDeleted(t *testing.T) {
	claims := Claims{}
	ref := json.RawMessage(`{"inputs":[{"kind":"git_file","path":"spec.md"}]}`)
	for _, tc := range []struct {
		name               string
		snap               *claimGitSnapshot
		deleted, available bool
	}{
		{"offline", nil, false, false},
		{"deleted", &claimGitSnapshot{available: true}, true, true},
		{"present", &claimGitSnapshot{available: true, head: "first", docs: map[string]string{"spec.md": "same"}}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			digest, deleted, ok := claims.currentDigestForObservationWithSnapshot(t.Context(), ref, tc.snap)
			if deleted != tc.deleted || ok != tc.available {
				t.Fatalf("deleted=%t available=%t", deleted, ok)
			}
			if ok && !deleted {
				tc.snap.head = "second"
				got, _, _ := claims.currentDigestForObservationWithSnapshot(t.Context(), ref, tc.snap)
				if digest == "" || digest != got {
					t.Fatalf("digest changed after unrelated commit: %q -> %q", digest, got)
				}
			}
		})
	}
}
