package agentcli

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"vernier/internal/gitcheck"
)

const (
	contextMailLimit        = 12
	contextCursorVersion    = 2
	contextCursorMaxFiles   = 256
	contextCursorMaxBytes   = 32 << 10
	contextFileDigestLength = 24
)

type contextCursor struct {
	V         int               `json:"v"`
	Rev       int64             `json:"rev"`
	Work      string            `json:"w"`
	Git       string            `json:"g"`
	Materials string            `json:"mat,omitempty"`
	Mail      string            `json:"m"`
	Letters   []string          `json:"l,omitempty"`
	Scope     string            `json:"s,omitempty"`
	Files     map[string]string `json:"f,omitempty"`
	Overflow  bool              `json:"ov,omitempty"`
}

func (c client) contextLetters(s state, t task) []object {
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
		row := object{"id": l.ID, "status": letterStatus(l), "title": excerpt(l.Title, 120), "url": c.link("msg", l.ID), "sender": excerpt(l.Sender, 64)}
		if visible[l.Parent] {
			row["parent"] = l.Parent
		}
		if crit := c.letterCriterionView(l); crit != nil {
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

// A stateless cursor compares sections, desk revision, and scoped file fingerprints.
// The scope checksum detects foreign or broken cursors; raw file contents are never stored.
func contextChanges(out object, scope, since string, rev int64, work object, letters []object, git object, snap fileSnapshot, materials object) {
	digest := func(v any) string { return fingerprint(v)[:32] }
	n := min(contextMailLimit, len(letters))
	letterDigests := make([]string, 0, n)
	for _, row := range letters[:n] {
		letterDigests = append(letterDigests, digest(row))
	}
	compactFiles := compactFileDigests(snap.files)
	now := contextCursor{
		V:         contextCursorVersion,
		Rev:       rev,
		Work:      digest(work),
		Git:       digest(git),
		Materials: digest(materials),
		Mail:      digest(letters),
		Letters:   letterDigests,
		Scope:     snap.scope,
		Files:     compactFiles,
	}
	cursorToken, overflow := encodeContextCursor(scope, now)

	delta := false
	var prior contextCursor
	var fullCode, fullReason string
	if since != "" {
		var errCode string
		prior, errCode = decodeContextCursor(scope, since)
		switch {
		case errCode == "cursor_overflow":
			fullCode = "cursor_overflow"
			fullReason = "Превышен лимит размера курсора для отпечатков файлов: возвращена полная сводка."
		case errCode != "":
			fullCode = "cursor_invalid"
			fullReason = "Курсор повреждён или относится к другой задаче или проекту: возвращена полная сводка."
		case rev < prior.Rev:
			fullCode = "rev_rollback"
			fullReason = fmt.Sprintf("Откат ревизии Почты с %d до %d: возвращена полная сводка.", prior.Rev, rev)
		case prior.Overflow || overflow:
			fullCode = "cursor_overflow"
			fullReason = "Превышен лимит размера курсора для отпечатков файлов: возвращена полная сводка."
		default:
			delta = true
		}
	}
	out["mode"] = "full"
	if delta {
		out["mode"] = "delta"
	} else if fullCode != "" {
		out["full_reason"] = fullCode
		out["reason"] = fullReason
	}
	out["cursor"] = cursorToken

	var changedFiles []string
	if delta && snap.scope != "" && prior.Scope == snap.scope {
		changedFiles = gitcheck.DiffFingerprints(prior.Files, compactFiles)
	}
	if !delta || prior.Work != now.Work {
		out["work"] = work
	}
	if !delta || prior.Git != now.Git || len(changedFiles) > 0 || overflow {
		gitOut := git
		if len(changedFiles) > 0 || overflow {
			if gitOut == nil {
				gitOut = object{}
			} else {
				gitOut = maps.Clone(gitOut)
			}
			if len(changedFiles) > 0 {
				gitOut["changed_files"] = changedFiles
				gitOut["read"] = "Файлы в разрешённых путях изменились. Перечитайте их перед записью."
			}
			if overflow {
				gitOut["files_warning"] = "Превышен лимит размера курсора для отслеживания файлов; следующий вызов вернёт полную сводку."
			}
		}
		out["git"] = gitOut
	}
	if materials != nil && (!delta || prior.Materials != now.Materials) {
		out["materials"] = materials
	}
	if !delta || prior.Mail != now.Mail {
		messages := []object{}
		for i, row := range letters[:n] {
			if !delta || !slices.Contains(prior.Letters, now.Letters[i]) {
				messages = append(messages, row)
			}
		}
		mail := object{"messages": messages, "total": len(letters), "omitted": len(letters) - n}
		if len(letters) > n || len(messages) == 0 {
			mail["read"] = "Проверьте inbox, затем show и thread для изменённых писем."
		}
		out["mail"] = mail
	}
}

func compactFileDigests(files map[string]string) map[string]string {
	if len(files) == 0 {
		return nil
	}
	out := make(map[string]string, len(files))
	for name, d := range files {
		if len(d) > contextFileDigestLength {
			d = d[:contextFileDigestLength]
		}
		out[name] = d
	}
	return out
}

func encodeContextCursor(scope string, cur contextCursor) (string, bool) {
	encode := func(c contextCursor) string {
		raw, _ := json.Marshal(c)
		payload := base64.RawURLEncoding.EncodeToString(raw)
		mac := fingerprint([]any{scope, payload})[:32]
		return mac + "." + payload
	}
	overflow := len(cur.Files) > contextCursorMaxFiles
	if overflow {
		cur.Files = nil
		cur.Overflow = true
	}
	token := encode(cur)
	if len(token) > contextCursorMaxBytes {
		overflow = true
		cur.Files = nil
		cur.Overflow = true
		token = encode(cur)
	}
	return token, overflow
}

func decodeContextCursor(scope, since string) (contextCursor, string) {
	if len(since) > contextCursorMaxBytes {
		return contextCursor{}, "cursor_overflow"
	}
	mac, payload, ok := strings.Cut(since, ".")
	if !ok || len(mac) != 32 || payload == "" || strings.Contains(payload, ".") {
		return contextCursor{}, "cursor_invalid"
	}
	if mac != fingerprint([]any{scope, payload})[:32] {
		return contextCursor{}, "cursor_invalid"
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return contextCursor{}, "cursor_invalid"
	}
	var cur contextCursor
	if err := json.Unmarshal(raw, &cur); err != nil {
		return contextCursor{}, "cursor_invalid"
	}
	if cur.V != contextCursorVersion || cur.Rev < 0 || len(cur.Letters) > contextMailLimit || len(cur.Files) > contextCursorMaxFiles {
		return contextCursor{}, "cursor_invalid"
	}
	return cur, ""
}

// stripVRNPlanBlock removes embedded ```vrn-plan ... ``` fenced JSON blocks that duplicate work.parts.
func stripVRNPlanBlock(body string) string {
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
				row["text"] = stripVRNPlanBlock(txt)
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
				body, limit = stripVRNPlanBlock(body), primaryTaskLetterL0MaxRunes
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
