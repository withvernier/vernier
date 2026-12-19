package mail

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"vernier/internal/security"
)

// Batch preserves directory order and the first accepted message for each ID.
type Batch struct {
	Order    []string
	Messages map[string]Message
	Skipped  int
}

// Load reads and audits private messages before the caller opens a transaction.
func Load(ctx context.Context, dir string, maxBlobBytes int) (Batch, error) {
	if err := ctx.Err(); err != nil {
		return Batch{}, err
	}
	if strings.TrimSpace(dir) == "" {
		return Batch{}, errors.New("укажите каталог писем")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Batch{}, errors.New("каталог писем недоступен")
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return Batch{}, errors.New("не удалось прочитать каталог писем")
	}

	batch := make(map[string]Message)
	var order []string
	var skipped, size int
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return Batch{}, err
		}
		if !entry.Type().IsRegular() || !strings.EqualFold(filepath.Ext(entry.Name()), ".eml") {
			continue
		}
		m, e := readEML(root, entry.Name())
		if e != nil {
			skipped++
			continue
		}
		if _, exists := batch[m.ExternalID]; exists {
			continue
		}
		sanitized, sErr := Sanitize(ctx, entry.Name(), m, maxBlobBytes)
		if sErr != nil {
			if ctx.Err() != nil {
				return Batch{}, ctx.Err()
			}
			// Fail-closed: audit error rejects the message rather than importing unverified text.
			skipped++
			continue
		}
		m = sanitized
		size += len(m.Body) + len(m.Sender) + len(m.Title) + len(m.ExternalID)
		for _, p := range m.Parents {
			size += len(p)
		}
		if size > 64<<20 || len(order) >= 10000 {
			return Batch{}, errors.New("слишком большой каталог писем, разделите его на части")
		}
		order = append(order, m.ExternalID)
		batch[m.ExternalID] = m
	}
	return Batch{Order: order, Messages: batch, Skipped: skipped}, nil
}

// Sanitize audits an imported email fail-closed, unconditionally strips
// BiDi, Unicode Tag, and Zero-Width runes, redacts any detected secrets before storage,
// and records structured audit findings in message_provenance without mutating the body
// with inline text banners.
func Sanitize(ctx context.Context, filename string, m Message, maxBlobBytes int) (Message, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	rep, err := security.AuditText(ctx, filename, m.Title+"\n"+m.Body)
	if err != nil {
		return Message{}, err
	}

	title, _ := security.StripIngressUnicode(m.Title)
	body, _ := security.StripIngressUnicode(m.Body)

	hasSecret := false
	for _, f := range rep.Findings {
		if f.RuleID == "secret" || strings.HasPrefix(f.RuleID, "secret-") {
			hasSecret = true
			break
		}
	}
	if hasSecret {
		redactedTitle, _, rErr := security.Redact(ctx, title)
		if rErr != nil {
			return Message{}, rErr
		}
		redactedBody, _, rErr := security.Redact(ctx, body)
		if rErr != nil {
			return Message{}, rErr
		}
		title = redactedTitle
		body = redactedBody
	}

	m.Title = NormalizeTitle(title)
	m.Body = strings.TrimSpace(body)
	if m.Body == "" {
		m.Body = "(пустое сообщение)"
	}
	m.AuditFindings = rep.Findings
	if m.AuditFindings == nil {
		m.AuditFindings = []security.AuditFinding{}
	}
	sanitizedPayload := fmt.Sprintf("From: %s\nSubject: %s\n\n%s\n", m.Sender, m.Title, m.Body)
	if len(sanitizedPayload) <= maxBlobBytes {
		m.SanitizedBlob = []byte(sanitizedPayload)
	}
	return m, nil
}

func NormalizeTitle(title string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		return "Без темы"
	}
	if runes := []rune(title); len(runes) > 160 {
		return string(runes[:157]) + "..."
	}
	return title
}
