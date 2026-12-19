package desk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"vernier/internal/desk/knowledge"
	"vernier/internal/gitcheck"
)

const (
	ClaimStateUnverified   = "unverified"
	ClaimStateVerified     = "verified"
	ClaimStateStaleInput   = "stale_input"
	ClaimStateContradicted = "contradicted"
)

// ClaimSourceInput represents one versioned input used to verify an observation.
// Commit (HEAD) is preserved for audit display, while ContentSHA256/Digest drives
// the canonical input_digest so advancing HEAD on unrelated files does not cause stale_input.
type ClaimSourceInput struct {
	Kind          string `json:"kind"`
	Path          string `json:"path,omitempty"`
	Ref           string `json:"ref,omitempty"`
	Commit        string `json:"commit,omitempty"`
	ContentSHA256 string `json:"content_sha256,omitempty"`
	Digest        string `json:"digest,omitempty"`
}

type claimSourceRefEnvelope struct {
	Version int                `json:"version,omitempty"`
	Inputs  []ClaimSourceInput `json:"inputs,omitempty"`
}

type claimEvidenceRecord = knowledge.ClaimEvidenceRecord

type claimView struct {
	ID              string                `json:"id"`
	Statement       string                `json:"statement"`
	OriginMessageID *int64                `json:"origin_message_id,omitempty"`
	SourceLocator   json.RawMessage       `json:"source_locator"`
	Scope           json.RawMessage       `json:"scope"`
	TopicKey        string                `json:"topic_key,omitempty"`
	Integrity       string                `json:"integrity"`
	Confidentiality string                `json:"confidentiality"`
	CreatedAt       time.Time             `json:"created_at"`
	ClaimState      string                `json:"claim_state"`
	Evidence        []claimEvidenceRecord `json:"evidence"`
}

type claimsListResponse struct {
	Claims []claimView `json:"claims"`
}

// CanonicalSourceInputsDigest sorts and hashes versioned observation inputs.
// When content_sha256 or digest is provided, Commit (HEAD) is intentionally excluded
// from the digest so advancing HEAD without touching significant inputs stays fresh.
func CanonicalSourceInputsDigest(inputs []ClaimSourceInput) string {
	if len(inputs) == 0 {
		return ""
	}
	type canonical struct {
		Kind          string `json:"kind"`
		Path          string `json:"path,omitempty"`
		Ref           string `json:"ref,omitempty"`
		ContentSHA256 string `json:"content_sha256,omitempty"`
		Digest        string `json:"digest,omitempty"`
	}
	canon := make([]canonical, len(inputs))
	for i, in := range inputs {
		c := canonical{
			Kind:          strings.TrimSpace(in.Kind),
			Path:          strings.TrimSpace(in.Path),
			Ref:           strings.TrimSpace(in.Ref),
			ContentSHA256: strings.ToLower(strings.TrimSpace(in.ContentSHA256)),
			Digest:        strings.ToLower(strings.TrimSpace(in.Digest)),
		}
		if c.ContentSHA256 == "" && c.Digest == "" {
			c.Digest = strings.TrimSpace(in.Commit)
		}
		canon[i] = c
	}
	slices.SortFunc(canon, func(a, b canonical) int {
		if a.Kind != b.Kind {
			return strings.Compare(a.Kind, b.Kind)
		}
		if a.Path != b.Path {
			return strings.Compare(a.Path, b.Path)
		}
		if a.Ref != b.Ref {
			return strings.Compare(a.Ref, b.Ref)
		}
		if a.ContentSHA256 != b.ContentSHA256 {
			return strings.Compare(a.ContentSHA256, b.ContentSHA256)
		}
		return strings.Compare(a.Digest, b.Digest)
	})
	raw, _ := json.Marshal(canon)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func extractInputsFromSourceRef(raw json.RawMessage) []ClaimSourceInput {
	if len(raw) == 0 {
		return nil
	}
	var env claimSourceRefEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil
	}
	return env.Inputs
}

type claimGitSnapshot struct {
	available bool
	head      string
	docs      map[string]string
}

func isSafeGitRelPath(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") || strings.ContainsRune(p, 0) {
		return false
	}
	for seg := range strings.SplitSeq(p, "/") {
		if seg == ".." {
			return false
		}
	}
	return true
}

func (a *App) loadClaimGitSnapshot(ctx context.Context, claims []claimView, recordedAt, validAt *time.Time) *claimGitSnapshot {
	if a.project == "" {
		return &claimGitSnapshot{}
	}
	repo, ok := a.repos[a.project]
	if !ok {
		return &claimGitSnapshot{}
	}

	pathSet := make(map[string]struct{})
	needGit := false
	for _, c := range claims {
		for _, ev := range c.Evidence {
			if recordedAt != nil && ev.RecordedAt.After(*recordedAt) {
				continue
			}
			if ev.Kind != "observation" || ev.InputDigest == "" || ev.Relation == "supersedes" || !knowledge.EvidenceActiveAt(ev, validAt) {
				continue
			}
			for _, in := range extractInputsFromSourceRef(ev.SourceRef) {
				if in.Kind == "git_file" {
					needGit = true
					if p := strings.TrimSpace(in.Path); isSafeGitRelPath(p) {
						pathSet[p] = struct{}{}
					}
				}
			}
		}
	}
	if !needGit {
		return &claimGitSnapshot{}
	}
	return a.fetchClaimGitSnapshot(ctx, repo, pathSet)
}

func (a *App) loadClaimGitSnapshotForInputs(ctx context.Context, inputs []ClaimSourceInput) *claimGitSnapshot {
	if a.project == "" {
		return &claimGitSnapshot{}
	}
	repo, ok := a.repos[a.project]
	if !ok {
		return &claimGitSnapshot{}
	}
	pathSet := make(map[string]struct{})
	for _, in := range inputs {
		if in.Kind == "git_file" {
			if p := strings.TrimSpace(in.Path); isSafeGitRelPath(p) {
				pathSet[p] = struct{}{}
			}
		}
	}
	return a.fetchClaimGitSnapshot(ctx, repo, pathSet)
}

func (a *App) fetchClaimGitSnapshot(ctx context.Context, repo gitcheck.Repository, pathSet map[string]struct{}) *claimGitSnapshot {
	head, err := repo.Head(ctx, repo.Branch)
	if err != nil || head == "" {
		return &claimGitSnapshot{}
	}
	docs := map[string]string{}
	if len(pathSet) > 0 {
		paths := make([]string, 0, len(pathSet))
		for p := range pathSet {
			paths = append(paths, p)
		}
		slices.Sort(paths)
		fetched, dErr := repo.Documents(ctx, head, func(p string) bool {
			_, want := pathSet[p]
			return want
		}, paths...)
		if dErr != nil {
			return &claimGitSnapshot{}
		}
		docs = fetched
	}
	return &claimGitSnapshot{
		available: true,
		head:      head,
		docs:      docs,
	}
}

// currentDigestForObservationWithSnapshot resolves live git_file content SHA-256 against a batched
// Git snapshot. It distinguishes a deleted git_file at HEAD (deleted=true, ok=true -> stale_input)
// from Git unavailability (ok=false -> preserve existing history without false staleness).
func (a *App) currentDigestForObservationWithSnapshot(ctx context.Context, sourceRef json.RawMessage, snapshot *claimGitSnapshot) (string, bool, bool) {
	inputs := extractInputsFromSourceRef(sourceRef)
	if len(inputs) == 0 {
		return "", false, false
	}
	resolved := make([]ClaimSourceInput, len(inputs))
	copy(resolved, inputs)

	hasGitFile := false
	for _, in := range resolved {
		if in.Kind == "git_file" && strings.TrimSpace(in.Path) != "" {
			hasGitFile = true
			break
		}
	}
	if hasGitFile {
		snap := snapshot
		if snap == nil {
			snap = a.loadClaimGitSnapshotForInputs(ctx, resolved)
		}
		if !snap.available {
			return "", false, false
		}
		for i, in := range resolved {
			if in.Kind == "git_file" {
				p := strings.TrimSpace(in.Path)
				if p == "" {
					continue
				}
				content, exists := snap.docs[p]
				if !exists {
					return "", true, true
				}
				sum := sha256.Sum256([]byte(content))
				resolved[i].ContentSHA256 = hex.EncodeToString(sum[:])
				resolved[i].Commit = snap.head
			}
		}
	}
	return CanonicalSourceInputsDigest(resolved), false, true
}

func (a *App) evaluateClaimStateWithSnapshot(ctx context.Context, all []claimEvidenceRecord, recordedAt, validAt *time.Time, snapshot *claimGitSnapshot) (string, []claimEvidenceRecord) {
	return knowledge.EvaluateClaimState(ctx, all, recordedAt, validAt, func(ctx context.Context, raw json.RawMessage) (string, bool, bool) {
		return a.currentDigestForObservationWithSnapshot(ctx, raw, snapshot)
	})
}
