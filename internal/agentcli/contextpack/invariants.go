package contextpack

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"vernier/internal/openspec"
)

const maxDomainInvariantClasses = 2

// DomainInvariantChecklist holds a compact set of edge-case checks for one path class.
type DomainInvariantChecklist struct {
	Class  string   `json:"class"`
	Title  string   `json:"title"`
	Checks []string `json:"checks"`
}

// Body renders the checklist as a compact multiline bullet list.
func (c DomainInvariantChecklist) Body() string {
	if len(c.Checks) == 0 {
		return ""
	}
	var b strings.Builder
	for i, check := range c.Checks {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("- ")
		b.WriteString(check)
	}
	return b.String()
}

// Material renders the checklist as an openspec.Material of kind "invariants".
func (c DomainInvariantChecklist) Material() openspec.Material {
	body := c.Body()
	return openspec.Material{
		Kind:    "invariants",
		ID:      "invariants:" + c.Class,
		Title:   c.Title,
		Reason:  fmt.Sprintf("профильные инварианты класса %s по путям плана", c.Class),
		Version: "builtin",
		Open:    "invariants:" + c.Class,
		Tier:    openspec.TierL1,
		Content: body,
		Body:    body,
	}
}

type domainInvariantSpec struct {
	class    string
	title    string
	patterns []string
	checks   []string
}

var domainInvariantCatalog = []domainInvariantSpec{
	{
		class:    "parsers",
		title:    "Инварианты: parsers",
		patterns: []string{"rag/", "openspec/", "research/", "plan-draft", "diff_patch", "markdown"},
		checks: []string{
			"UTF-8/BOM и эмодзи-границы без разрыва многобайтовых рун",
			"Вложенные 4-символьные ограждения (fences) и пустой вход",
			"Лимиты буфера (>8 KiB / >64 KiB) без скрытой потери данных",
			"Детерминированный порядок элементов и однократное декодирование сущностей",
		},
	},
	{
		class:    "security-perimeter",
		title:    "Инварианты: security-perimeter",
		patterns: []string{"auth/", "routes/", "hook/", "backup", "pgops/", "testguard/", "knowledge/"},
		checks: []string{
			"Монотонность прав: min роли/TTL и немедленное действие отзыва",
			"Обёртки (env/sudo/subshell) не обходят ограничения команд",
			"Разделение кешей по видимости и ролям без утечек",
			"Запрет мета-команд/обходов и сохранение режима fail-closed",
		},
	},
	{
		class:    "ui-state-streaming",
		title:    "Инварианты: ui-state-streaming",
		patterns: []string{"sliding/", "inbox/", "coordinator/", "stream/", "app/use-desk"},
		checks: []string{
			"Сохранность черновика при ошибке отправки и входящем чужом письме",
			"Переключение контекста A->B->A и корректная работа пустого проекта",
			"Переподключение стрима, дедупликация дублей и корреляция по ID",
			"Возврат подтверждённого результата по всей цепочке вызовов",
		},
	},
	{
		class:    "concurrency-git",
		title:    "Инварианты: concurrency-git",
		patterns: []string{"schedule/", "merge/", "eval/", "factsheet/", "langast/", "observability/"},
		checks: []string{
			"Отмена фонового соседа (singleflight) без порчи активного запроса",
			"Инвариантность к порядку входов и границы временных окон [since, now]",
			"Переименование, пустой diff и не-ASCII/пробельные пути",
			"Поддержка нестандартных префиксов задач (не только VRN-*)",
		},
	},
}

// DomainInvariantHints selects up to 2 relevant domain invariant checklists for the given plan paths.
// The output is deterministic and independent of input order or duplicate paths.
func DomainInvariantHints(paths []string) []DomainInvariantChecklist {
	if len(paths) == 0 {
		return nil
	}
	uniquePaths := make([]string, 0, len(paths))
	seen := make(map[string]struct{}, len(paths))
	for _, raw := range paths {
		norm := normalizeInvariantPath(raw)
		if norm == "" {
			continue
		}
		if _, exists := seen[norm]; exists {
			continue
		}
		seen[norm] = struct{}{}
		uniquePaths = append(uniquePaths, norm)
	}
	if len(uniquePaths) == 0 {
		return nil
	}

	type scoredSpec struct {
		order int
		hits  int
		spec  domainInvariantSpec
	}
	var matched []scoredSpec
	for idx, spec := range domainInvariantCatalog {
		hits := 0
		for _, p := range uniquePaths {
			if pathMatchesDomainPatterns(p, spec.patterns) {
				hits++
			}
		}
		if hits > 0 {
			matched = append(matched, scoredSpec{order: idx, hits: hits, spec: spec})
		}
	}
	if len(matched) == 0 {
		return nil
	}
	slices.SortFunc(matched, func(a, b scoredSpec) int {
		return cmp.Or(cmp.Compare(b.hits, a.hits), cmp.Compare(a.order, b.order))
	})
	if len(matched) > maxDomainInvariantClasses {
		matched = matched[:maxDomainInvariantClasses]
	}

	out := make([]DomainInvariantChecklist, 0, len(matched))
	for _, m := range matched {
		out = append(out, DomainInvariantChecklist{
			Class:  m.spec.class,
			Title:  m.spec.title,
			Checks: slices.Clone(m.spec.checks),
		})
	}
	return out
}

func normalizeInvariantPath(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	p = strings.ReplaceAll(p, "\\", "/")
	for strings.HasPrefix(p, "./") {
		p = strings.TrimPrefix(p, "./")
	}
	p = strings.TrimPrefix(p, "/")
	for strings.Contains(p, "//") {
		p = strings.ReplaceAll(p, "//", "/")
	}
	p = strings.TrimSuffix(p, "/")
	if p == "" || p == "." {
		return ""
	}
	return strings.ToLower(p)
}

func pathMatchesDomainPatterns(normPath string, patterns []string) bool {
	padded := "/" + normPath + "/"
	for _, pat := range patterns {
		if strings.HasSuffix(pat, "/") {
			if strings.Contains(padded, "/"+pat) {
				return true
			}
			continue
		}
		if strings.Contains(pat, "/") {
			if strings.Contains("/"+normPath, "/"+pat) {
				return true
			}
			continue
		}
		if strings.Contains(normPath, pat) {
			return true
		}
	}
	return false
}

func attachDomainInvariants(out object, items []object, paths []string, tier string, budget, usedBytes int) ([]object, int, int) {
	if tier == openspec.TierL0 || len(paths) == 0 {
		return items, usedBytes, 0
	}
	hints := DomainInvariantHints(paths)
	if len(hints) == 0 {
		return items, usedBytes, 0
	}
	added := 0
	for _, h := range hints {
		m := h.Material()
		bodyLen := len(m.Content)
		if bodyLen == 0 {
			continue
		}
		if budget > 0 && budget-usedBytes < bodyLen {
			continue
		}
		items = append(items, MaterialObject(m))
		usedBytes += bodyLen
		added++
	}
	if added > 0 {
		out["items"] = items
		out["used_bytes"] = usedBytes
	}
	return items, usedBytes, added
}
