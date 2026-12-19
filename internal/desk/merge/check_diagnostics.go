package merge

import (
	"encoding/json"
	"fmt"
	"strings"

	"vernier/internal/desk/mergediag"
	"vernier/internal/gitcheck"
)

func newMissingMergeCheckError(scenario string) error {
	return &CheckError{
		Diagnostic: mergediag.Diagnostic{
			Code:     mergediag.MissingCmd,
			Scenario: strings.TrimSpace(scenario),
		},
	}
}

func ResolveArtifactScope(data json.RawMessage, repoKey string, p gitcheck.Integration) (reqID int64, taskKey, partKey string) {
	if len(data) == 0 {
		return 0, "", ""
	}
	var snap struct {
		Tasks []struct {
			Number int `json:"number"`
			Parts  []struct {
				Key     string            `json:"key"`
				Request int64             `json:"request"`
				Commits map[string]string `json:"commits"`
			} `json:"parts"`
		} `json:"tasks"`
	}
	if json.Unmarshal(data, &snap) != nil {
		return 0, "", ""
	}
	commitSet := make(map[string]struct{}, len(p.Commits)+1)
	for _, c := range p.Commits {
		if c != "" {
			commitSet[c] = struct{}{}
		}
	}
	if p.SHA != "" {
		commitSet[p.SHA] = struct{}{}
	}
	for _, task := range snap.Tasks {
		for _, part := range task.Parts {
			sha := part.Commits[repoKey]
			if sha == "" || part.Request <= 0 {
				continue
			}
			if _, ok := commitSet[sha]; !ok {
				continue
			}
			tKey := ""
			if task.Number > 0 {
				tKey = fmt.Sprintf("VRN-%d", task.Number)
			}
			if sha == p.SHA {
				return part.Request, tKey, part.Key
			}
			if reqID == 0 {
				reqID, taskKey, partKey = part.Request, tKey, part.Key
			}
		}
	}
	return reqID, taskKey, partKey
}
