package agentcli

import (
	"fmt"
	"os"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"

	"vernier/internal/openspec"
)

type gardenRecommendation struct {
	Kind     string `json:"kind"`
	ID       string `json:"id"`
	Status   string `json:"status"`
	Source   string `json:"source"`
	Reason   string `json:"reason"`
	NextStep string `json:"next_step"`
	NextCmd  string `json:"next_cmd,omitempty"`
}

var gardenCheckbox = regexp.MustCompile("^(?:[-+*]|[0-9]{1,9}[.)])[ \t]+\\[([ xX])\\](?:[ \t]|$)")

func recommendChange(root *os.Root, change string) gardenRecommendation {
	dir := path.Join("openspec", "changes", change)
	checklist := path.Join(dir, "tasks.md")
	result := gardenRecommendation{
		Kind: "change", ID: change, Status: "insufficient_data", Source: dir + "/",
		Reason: "Нет доступного файла tasks.md.", NextStep: "Уточните состояние работы и добавьте чеклист.",
	}
	if root == nil {
		return result
	}
	info, err := root.Stat(checklist)
	if err != nil || !info.Mode().IsRegular() {
		return result
	}
	data, err := root.ReadFile(checklist)
	if err != nil {
		return result
	}
	result.Source = checklist
	if !utf8.Valid(data) || strings.ContainsRune(string(data), 0) {
		result.Reason = "Для чеклиста нужен текст UTF-8."
		return result
	}
	done, pending := countGardenTasks(string(data))
	switch {
	case pending > 0:
		result.Status = "active"
		result.Reason = fmt.Sprintf("Выполнено %d из %d пунктов чеклиста.", done, done+pending)
		result.NextStep = "Проверьте открытые пункты и продолжите работу."
	case done > 0:
		result.Status = "archive_candidate"
		result.Reason = fmt.Sprintf("Отмечены все пункты чеклиста (%d).", done)
		result.NextStep = "Подтвердите завершение работы и перенос требований в базовые спецификации, затем решите, архивировать ли изменение."
		if openspec.IsValidChangeSlug(change) {
			result.NextCmd = fmt.Sprintf("vrn agent spec archive %s --dry-run", change)
		}
	default:
		result.Reason = "В tasks.md нет распознанных пунктов чеклиста."
	}
	return result
}

func countGardenTasks(body string) (done, pending int) {
	var fence string
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(line, fence) && strings.Trim(line, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(line, "~~~") || strings.HasPrefix(line, "```") {
			fence = line[:len(line)-len(strings.TrimLeft(line, line[:1]))]
			continue
		}
		match := gardenCheckbox.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		if match[1] == " " {
			pending++
		} else {
			done++
		}
	}
	return done, pending
}

func recommendADR(id, source, status string) gardenRecommendation {
	result := gardenRecommendation{Kind: "adr", ID: id, Source: source}
	switch strings.ToLower(status) {
	case "proposed":
		result.Status = "decision_pending"
		result.Reason = "В метаданных ADR указан статус proposed."
		result.NextStep = "Рассмотрите предложение и зафиксируйте решение."
	case "draft":
		result.Status = "active"
		result.Reason = "В метаданных ADR указан статус draft."
		result.NextStep = "Доработайте черновик перед вынесением на решение."
	case "accepted", "superseded", "rejected", "deprecated", "amended":
		result.Status = "recorded"
		result.Reason = fmt.Sprintf("В метаданных ADR указан статус %s.", status)
		result.NextStep = "Сверьтесь с ADR при работе с затронутыми контрактами."
	default:
		result.Status = "insufficient_data"
		result.Reason = "Статус ADR отсутствует или не распознан."
		result.NextStep = "Уточните статус ADR и проверьте YAML в начале файла."
	}
	return result
}
