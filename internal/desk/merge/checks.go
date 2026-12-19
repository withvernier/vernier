package merge

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

type Part struct {
	Key, State string
	Request    int64
	Commits    map[string]string
	Required   []string `json:"required_checks"`
	Due        []string `json:"checks_due"`
	Inputs     []InputSnapshot
	InputCheck struct {
		ID                   int64
		Digest, Status, Part string
		Latest               bool `json:"is_latest"`
		Passed               bool
	} `json:"input_check"`
}

type Review struct {
	ID            int64
	Key, Decision string
	Commits       map[string]string
	Evidence      []openspec.ScenarioEvidence
}

// A request pins immutable evidence. An input check can change independently.
func (p Part) VerificationKey(history []Review, repo, name, expectedTree string) (string, bool) {
	sha := p.Commits[repo]
	if p.State != "accepted" || p.Request <= 0 || len(p.Due) != 0 || sha == "" {
		return "", false
	}
	for _, r := range history {
		if r.ID != p.Request || r.Key != p.Key || r.Decision != "approve" || r.Commits[repo] != sha {
			continue
		}
		key := fmt.Sprintf("%d:%s:%s", p.Request, sha, name)
		if name == InputCheckKey && len(p.Inputs) > 0 {
			check := p.InputCheck
			if check.ID <= 0 || !check.Latest || check.Part != p.Key || !check.Passed || check.Status != "passed" || check.Digest != InputSetDigest(p.Inputs) {
				return "", false
			}
			for _, input := range p.Inputs {
				if input.RequestID <= 0 {
					return "", false
				}
			}
			return fmt.Sprintf("%s:%d:%s", key, check.ID, check.Digest), true
		}
		for _, e := range r.Evidence {
			if e.Scenario == name && e.Required && e.Status == openspec.EvidencePassed && e.SHA == sha && strings.TrimSpace(e.Test) != "" {
				tree := strings.TrimSpace(e.TreeSHA)
				if expectedTree != "" {
					if tree == "" || tree != expectedTree {
						continue
					}
				} else if validSHA(sha) && !validSHA(tree) {
					continue
				}
				if tree != "" {
					return fmt.Sprintf("%s:tree:%s", key, tree), true
				}
				return key, true
			}
		}
	}
	return "", false
}

func IntegrationSuite(ctx context.Context, repo gitcheck.Repository, targetHead string, plans []gitcheck.Integration, data json.RawMessage, isBatch bool) (Suite, error) {
	return BuildIntegrationSuite(ctx, repo,
		func(p Part, repo string) (string, []string) { return p.Commits[repo], p.Required },
		func(p Part, history []Review, repo, name, tree string) (string, bool) {
			return p.VerificationKey(history, repo, name, tree)
		},
		newMissingMergeCheckError, targetHead, plans, data, isBatch)
}

func ValidSHA(s string) bool { return validSHA(s) }
