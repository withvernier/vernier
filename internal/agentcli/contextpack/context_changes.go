package contextpack

import (
	"cmp"
	"slices"
	"strings"

	"vernier/internal/agentcli/deskclient"
)

func ContextLetters(c deskclient.Client, s state, t task) []object {
	visible := map[int64]bool{}
	for _, l := range s.Data.Letters {
		if l.Task == t.ID && l.Private != nil && !*l.Private {
			visible[l.ID] = true
		}
	}
	var rows []object
	for _, l := range s.Data.Letters {
		if !visible[l.ID] {
			continue
		}
		row := object{"id": l.ID, "status": deskclient.LetterStatus(l), "title": excerpt(l.Title, 120), "url": c.Link("msg", l.ID), "sender": excerpt(l.Sender, 64)}
		if visible[l.Parent] {
			row["parent"] = l.Parent
		}
		if crit := c.LetterCriterionView(l); crit != nil {
			row["criterion"] = crit
		}
		if !l.Obsolete {
			row["text"] = excerpt(l.Body, 320)
			if row["text"] != l.Body {
				row["body_sha256"] = textDigest(l.Body)
			}
			if len(l.Options) > 0 && l.Answer != "" {
				row["answer"] = excerpt(l.Answer, 240)
			}
			if l.Critical != nil {
				row["part"] = l.Critical.Part
				row["plan"] = l.Critical.Plan
				row["reason"] = excerpt(l.Critical.Reason, 200)
			}
		}
		rows = append(rows, row)
	}
	// Reserve space for recent replies even when earlier questions fill the summary.
	slices.SortFunc(rows, func(a, b object) int {
		return cmp.Compare(b["id"].(int64), a["id"].(int64))
	})
	recent := map[int64]bool{}
	for _, row := range rows {
		if row["status"] != "obsolete" {
			recent[row["id"].(int64)] = true
			if len(recent) == 4 {
				break
			}
		}
	}
	priority := func(row object) int {
		if recent[row["id"].(int64)] {
			return 0
		}
		switch row["status"] {
		case "accepted":
			return 0
		case "answered", "return":
			return 1
		case "pending":
			return 2
		case "obsolete":
			return 4
		default:
			return 3
		}
	}
	slices.SortStableFunc(rows, func(a, b object) int {
		return cmp.Compare(priority(a), priority(b))
	})
	return rows
}

// stripVRNPlanBlock removes embedded ```vrn-plan ... ``` fenced JSON blocks that duplicate work.parts.
func StripVRNPlanBlock(body string) string {
	const fence = "```vrn-plan"
	var b strings.Builder
	rest := body
	for {
		idx := strings.Index(rest, fence)
		if idx < 0 {
			b.WriteString(rest)
			break
		}
		b.WriteString(rest[:idx])
		after := rest[idx+len(fence):]
		if end := strings.Index(after, "\n```"); end >= 0 {
			rest = after[end+4:]
		} else {
			rest = ""
		}
	}
	return strings.TrimSpace(b.String())
}

func expandPrimaryTaskLetter(s state, t task, rows []object, compactL0 bool) {
	if compactL0 {
		for _, row := range rows {
			if txt, ok := row["text"].(string); ok {
				row["text"] = StripVRNPlanBlock(txt)
			}
		}
	}
	var primary *letter
	for i := range s.Data.Letters {
		l := &s.Data.Letters[i]
		if l.Task != t.ID || l.Private == nil || *l.Private || l.Obsolete {
			continue
		}
		if primary == nil || (l.Parent == 0 && primary.Parent != 0) || ((l.Parent == 0) == (primary.Parent == 0) && l.ID < primary.ID) {
			primary = l
		}
	}
	if primary == nil {
		return
	}
	for _, row := range rows {
		if id, ok := row["id"].(int64); ok && id == primary.ID {
			body, limit := primary.Body, primaryTaskLetterMaxRunes
			if compactL0 {
				body, limit = StripVRNPlanBlock(body), primaryTaskLetterL0MaxRunes
			}
			text := excerpt(body, limit)
			row["text"] = text
			if text == primary.Body {
				delete(row, "body_sha256")
			} else {
				row["body_sha256"] = textDigest(primary.Body)
			}
			break
		}
	}
}
