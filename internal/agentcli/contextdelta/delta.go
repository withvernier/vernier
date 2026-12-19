// Package contextdelta projects a snapshot into a full response or changes
// since a previous cursor. It does not read the repository or contact Desk.
package contextdelta

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"vernier/internal/gitcheck"
)

const (
	mailLimit        = 12
	cursorVersion    = 2
	MaxFiles         = 256
	MaxBytes         = 32 << 10
	FileDigestLength = 24
)

// Cursor is the v2 wire format. Field order matters for byte-compatible tokens.
type Cursor struct {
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

// Snapshot contains only the sections visible to the caller. M preserves the
// caller's named map type in nested sections and message slices.
type Snapshot[M ~map[string]any] struct {
	Rev                  int64
	Work, Git, Materials M
	Letters              []M
	FileScope            string
	Files                map[string]string
}

// Apply writes the cursor and changed sections into out, preserving action hints.
// scope identifies the project and task. FileScope identifies the tracked paths.
func (s Snapshot[M]) Apply(out M, scope, since string) {
	n := min(mailLimit, len(s.Letters))
	now := Cursor{
		V:         cursorVersion,
		Rev:       s.Rev,
		Work:      digest(s.Work),
		Git:       digest(s.Git),
		Materials: digest(s.Materials),
		Mail:      digest(s.Letters),
		Letters:   make([]string, n),
		Scope:     s.FileScope,
		Files:     compactFileDigests(s.Files),
	}
	for i, row := range s.Letters[:n] {
		now.Letters[i] = digest(row)
	}
	token, overflow := encodeCursor(scope, now)
	out["cursor"] = token
	out["mode"] = "full"
	prior, code, message := previous(scope, since, s.Rev, overflow)
	delta := since != "" && code == ""
	if delta {
		out["mode"] = "delta"
	} else if code != "" {
		out["full_reason"] = code
		out["reason"] = message
	}

	var changed []string
	if delta && s.FileScope != "" && prior.Scope == s.FileScope {
		changed = gitcheck.DiffFingerprints(prior.Files, now.Files)
	}
	if !delta || prior.Work != now.Work {
		out["work"] = s.Work
	}
	if len(changed) > 0 || overflow {
		git := maps.Clone(s.Git)
		if git == nil {
			git = M{}
		}
		if len(changed) > 0 {
			git["changed_files"] = changed
			git["read"] = "Файлы в разрешённых путях изменились. Перечитайте их перед записью."
		}
		if overflow {
			git["files_warning"] = "Превышен лимит размера курсора для отслеживания файлов; следующий вызов вернёт полную сводку."
		}
		out["git"] = git
	} else if !delta || prior.Git != now.Git {
		out["git"] = s.Git
	}
	if s.Materials != nil && (!delta || prior.Materials != now.Materials) {
		out["materials"] = s.Materials
	}
	if !delta || prior.Mail != now.Mail {
		messages := []M{}
		for i, row := range s.Letters[:n] {
			if !delta || !slices.Contains(prior.Letters, now.Letters[i]) {
				messages = append(messages, row)
			}
		}
		mail := M{"messages": messages, "total": len(s.Letters), "omitted": len(s.Letters) - n}
		if len(s.Letters) > n || len(messages) == 0 {
			mail["read"] = "Проверьте inbox, затем show и thread для изменённых писем."
		}
		out["mail"] = mail
	}
}

// A rollback takes precedence over overflow in an otherwise valid cursor.
func previous(scope, since string, revision int64, overflow bool) (Cursor, string, string) {
	if since == "" {
		return Cursor{}, "", ""
	}
	const overflowMessage = "Превышен лимит размера курсора для отпечатков файлов: возвращена полная сводка."
	if len(since) > MaxBytes {
		return Cursor{}, "cursor_overflow", overflowMessage
	}
	prior, valid := decodeCursor(scope, since)
	switch {
	case !valid:
		return Cursor{}, "cursor_invalid", "Курсор повреждён или относится к другой задаче или проекту: возвращена полная сводка."
	case revision < prior.Rev:
		return Cursor{}, "rev_rollback", fmt.Sprintf("Откат ревизии Почты с %d до %d: возвращена полная сводка.", prior.Rev, revision)
	case prior.Overflow || overflow:
		return Cursor{}, "cursor_overflow", overflowMessage
	default:
		return prior, "", ""
	}
}

func digest(v any) string {
	raw, _ := json.Marshal(v)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:16])
}

func compactFileDigests(files map[string]string) map[string]string {
	if len(files) == 0 {
		return nil
	}
	out := make(map[string]string, len(files))
	for name, d := range files {
		if len(d) > FileDigestLength {
			d = d[:FileDigestLength]
		}
		out[name] = d
	}
	return out
}

func encodeCursor(scope string, cur Cursor) (string, bool) {
	encode := func(c Cursor) string {
		raw, _ := json.Marshal(c)
		payload := base64.RawURLEncoding.EncodeToString(raw)
		return digest([]string{scope, payload}) + "." + payload
	}
	if len(cur.Files) <= MaxFiles {
		if token := encode(cur); len(token) <= MaxBytes {
			return token, false
		}
	}
	cur.Files = nil
	cur.Overflow = true
	return encode(cur), true
}

func decodeCursor(scope, since string) (Cursor, bool) {
	checksum, payload, ok := strings.Cut(since, ".")
	if !ok || len(checksum) != 32 || payload == "" || strings.Contains(payload, ".") {
		return Cursor{}, false
	}
	if checksum != digest([]string{scope, payload}) {
		return Cursor{}, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return Cursor{}, false
	}
	var cur Cursor
	if err := json.Unmarshal(raw, &cur); err != nil {
		return Cursor{}, false
	}
	if cur.V != cursorVersion || cur.Rev < 0 || len(cur.Letters) > mailLimit || len(cur.Files) > MaxFiles {
		return Cursor{}, false
	}
	return cur, true
}
