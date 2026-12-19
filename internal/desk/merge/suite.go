package merge

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/mergepolicy"
	"vernier/internal/gitcheck"
)

type Suite struct {
	Timeout             time.Duration
	ID                  string
	Commands, Scenarios []string
}

func validSHA(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := range s {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func BuildIntegrationSuite[P any, R any](
	ctx context.Context,
	repo gitcheck.Repository,
	loadPolicy func() (mergepolicy.Policy, error), partData func(P, string) (string, []string), verify func(P, []R, string, string, string) (string, bool), match func(map[string]mergepolicy.Check, string) int, missing func(string) error,
	targetHead string,
	plans []gitcheck.Integration,
	data json.RawMessage,
	isBatch bool,
) (Suite, error) {
	if len(plans) == 0 {
		return Suite{}, deskkit.Problem("Не указаны ветки для проверки слияния.")
	}
	diffCmd := "git -c core.hooksPath=/dev/null diff --no-ext-diff --no-textconv --check HEAD^1 HEAD --"
	if isBatch {
		if !validSHA(targetHead) {
			return Suite{}, deskkit.Problem("Некорректный SHA целевой ветки для пакетной проверки.")
		}
		diffCmd = "git -c core.hooksPath=/dev/null diff --no-ext-diff --no-textconv --check " + targetHead + " HEAD --"
	} else if validSHA(targetHead) {
		diffCmd = "git -c core.hooksPath=/dev/null diff --no-ext-diff --no-textconv --check " + targetHead + " HEAD --"
	}
	var snapshot struct {
		Tasks []struct {
			Parts   []P
			History []R
		}
	}
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return Suite{}, err
	}
	settings, err := loadPolicy()
	if err != nil {
		return Suite{}, err
	}
	approved := settings.Checks
	commitSet := make(map[string]struct{})
	shas := make([]string, 0, len(plans))
	for _, p := range plans {
		shas = append(shas, p.SHA)
		for _, c := range p.Commits {
			commitSet[c] = struct{}{}
		}
	}
	var names, verified []string
	commitTrees := make(map[string]string)
	for _, task := range snapshot.Tasks {
		for _, part := range task.Parts {
			partSHA, required := partData(part, repo.Key)
			if _, ok := commitSet[partSHA]; !ok {
				continue
			}
			for _, name := range required {
				switch match(approved, name) {
				case 1:
					names = append(names, name)
					continue
				case 0:
					return Suite{}, missing(name)
				}
				expectedTree := ""
				if repo.Path != "" && partSHA != "" {
					var cached bool
					expectedTree, cached = commitTrees[partSHA]
					if !cached {
						var treeErr error
						expectedTree, treeErr = repo.CommitTreeSHA(ctx, partSHA)
						if treeErr != nil || expectedTree == "" {
							return Suite{}, deskkit.Problem("Не удалось определить tree_sha принятого коммита для сверки проверки.")
						}
						commitTrees[partSHA] = expectedTree
					}
				}
				key, ok := verify(part, task.History, repo.Key, name, expectedTree)
				if !ok {
					return Suite{}, deskkit.Problem(fmt.Sprintf("Нет успешной проверки «%s» на принятом коммите. Сверьте результат и версию.", name))
				}
				verified = append(verified, key)
			}
		}
	}
	slices.Sort(verified)
	if _, ok := approved["*"]; ok {
		names = append(names, "*")
	}
	slices.Sort(names)
	names = slices.Compact(names)
	if len(names) == 0 {
		for _, p := range plans {
			stats, err := repo.DiffStats(ctx, p.TargetHead, p.SHA)
			if err != nil || stats.Unknown {
				return Suite{}, deskkit.Problem("Не удалось определить состав проверки. Настройте VRN_MERGE_CHECKS.")
			}
			for _, path := range stats.Paths {
				if !strings.HasSuffix(path, ".txt") && !strings.HasSuffix(path, ".md") {
					return Suite{}, missing("*")
				}
			}
		}
	}
	commands := []string{diffCmd}
	scenarios := []string{"git diff --check"}
	for _, name := range names {
		commands = append(commands, approved[name].Command)
		scenarios = append(scenarios, name)
	}
	var policy []byte
	if isBatch {
		slices.Sort(shas)
		policy, _ = json.Marshal([]any{"batch", names, commands, targetHead, shas, approved["*"].AcceptVerified, verified})
	} else {
		policy, _ = json.Marshal([]any{names, commands, plans[0].TargetHead, plans[0].SHA, approved["*"].AcceptVerified, verified})
	}
	if settings.ChecksTimeout != 0 {
		policy = fmt.Appendf(policy, "/timeout=%d", settings.ChecksTimeout)
	}
	return Suite{Timeout: settings.ChecksTimeout.Duration(), ID: fmt.Sprintf("%x", sha256.Sum256(policy)), Commands: commands, Scenarios: scenarios}, nil
}
