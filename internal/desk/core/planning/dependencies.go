// Package planning validates plan dependencies and shared check scenarios.
package planning

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"vernier/internal/desk/core/action"
	"vernier/internal/desk/deskkit"
)

const defaultTaskPrefix = "VRN"

func normalizeTaskPrefix(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) < 2 || len(trimmed) > 10 {
		return defaultTaskPrefix
	}
	var buf [10]byte
	for i := 0; i < len(trimmed); i++ {
		b := trimmed[i]
		if b >= 'a' && b <= 'z' {
			b -= 'a' - 'A'
		}
		isLetter := b >= 'A' && b <= 'Z'
		isDigit := b >= '0' && b <= '9'
		if (i == 0 && !isLetter) || (i > 0 && !isLetter && !isDigit) {
			return defaultTaskPrefix
		}
		buf[i] = b
	}
	return string(buf[:len(trimmed)])
}

func formatTaskKey(prefix string, number int) string {
	return normalizeTaskPrefix(prefix) + "-" + strconv.Itoa(number)
}

var (
	depPartPattern     = regexp.MustCompile(`^R[1-9][0-9]?$`)
	depTaskPattern     = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,9}-[1-9][0-9]*$`)
	depTaskPartPattern = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,9}-[1-9][0-9]*:R[1-9][0-9]?$`)
)

func NormalizeDepends(rows []action.Criteria, taskNumber int) error {
	return NormalizeDependsWithPrefix(rows, taskNumber, defaultTaskPrefix)
}

func NormalizeDependsWithPrefix(rows []action.Criteria, taskNumber int, taskPrefix string) error {
	prefix := normalizeTaskPrefix(taskPrefix)
	selfTask := formatTaskKey(prefix, taskNumber)
	exampleTask := formatTaskKey(prefix, 101)
	edges := make(map[int][]int, len(rows))
	for i := range rows {
		if len(rows[i].Depends) == 0 {
			rows[i].Depends = nil
			continue
		}
		selfPart := fmt.Sprintf("R%d", i+1)
		seen := make(map[string]bool, len(rows[i].Depends))
		norm := make([]string, 0, len(rows[i].Depends))
		for _, raw := range rows[i].Depends {
			dep := strings.ToUpper(strings.TrimSpace(raw))
			if dep == "" {
				return deskkit.Problem(fmt.Sprintf("%s: пустая зависимость", selfPart))
			}
			isTaskDep := depTaskPattern.MatchString(dep)
			isTaskPartDep := depTaskPartPattern.MatchString(dep)
			if isTaskDep || isTaskPartDep {
				depPrefix, _, _ := strings.Cut(dep, "-")
				if depPrefix != prefix {
					return deskkit.Problem(fmt.Sprintf("%s: зависимость %q использует неверный префикс проекта %s, ожидается %s (укажите R1, %s или %s:R1)", selfPart, raw, depPrefix, prefix, exampleTask, exampleTask))
				}
			}
			if isTaskPartDep {
				taskKey, partKey, _ := strings.Cut(dep, ":")
				if taskKey == selfTask {
					dep = partKey
				}
			}
			switch {
			case depPartPattern.MatchString(dep):
				target, _ := strconv.Atoi(dep[1:])
				if target < 1 || target > len(rows) {
					return deskkit.Problem(fmt.Sprintf("%s: зависимость %s отсутствует в текущем плане", selfPart, dep))
				}
				if dep == selfPart {
					return deskkit.Problem(fmt.Sprintf("%s: часть не может зависеть сама от себя", selfPart))
				}
				edges[i+1] = append(edges[i+1], target)
			case isTaskDep:
				if dep == selfTask {
					return deskkit.Problem(fmt.Sprintf("%s: часть не может зависеть от своей задачи %s", selfPart, dep))
				}
			case isTaskPartDep:
				// Valid cross-task part dependency with matching project prefix.
			default:
				return deskkit.Problem(fmt.Sprintf("%s: недопустимая зависимость %q. Укажите R1, %s или %s:R1", selfPart, raw, exampleTask, exampleTask))
			}
			if !seen[dep] {
				seen[dep] = true
				norm = append(norm, dep)
			}
		}
		slices.Sort(norm)
		rows[i].Depends = norm
	}
	// Detect circular intra-task dependencies via 3-color DFS.
	color := make([]int, len(rows)+1)
	var visit func(int) bool
	visit = func(u int) bool {
		color[u] = 1
		for _, v := range edges[u] {
			if color[v] == 1 || (color[v] == 0 && visit(v)) {
				return true
			}
		}
		color[u] = 2
		return false
	}
	for i := 1; i <= len(rows); i++ {
		if color[i] == 0 && visit(i) {
			return deskkit.Problem("Обнаружена циклическая зависимость между частями плана")
		}
	}
	return nil
}

func IsPart(key string) bool     { return depPartPattern.MatchString(key) }
func IsTask(key string) bool     { return depTaskPattern.MatchString(key) }
func IsTaskPart(key string) bool { return depTaskPartPattern.MatchString(key) }

// ParseTaskNumber extracts the positive task number from a "<PREFIX>-<N>" or "<PREFIX>-<N>:R<K>" dependency key.
func ParseTaskNumber(dep string) (int, bool) {
	key := strings.ToUpper(strings.TrimSpace(dep))
	taskKey, _, hasPart := strings.Cut(key, ":")
	if hasPart {
		if !depTaskPartPattern.MatchString(key) {
			return 0, false
		}
	} else if !depTaskPattern.MatchString(key) {
		return 0, false
	}
	_, rawNum, ok := strings.Cut(taskKey, "-")
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(rawNum)
	return n, err == nil && n > 0
}
