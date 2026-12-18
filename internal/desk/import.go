package desk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/security"
)

const mailAccount = "maildir"

// ImportMail commits one batch of valid messages. A positive count with an
// error means that some files were skipped without blocking other threads.
func (a *App) ImportMail(ctx context.Context, dir string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if strings.TrimSpace(dir) == "" {
		return 0, errors.New("укажите каталог писем")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return 0, errors.New("каталог писем недоступен")
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return 0, errors.New("не удалось прочитать каталог писем")
	}

	batch := make(map[string]incoming)
	var order []string
	var skipped, size int
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if !entry.Type().IsRegular() || !strings.EqualFold(filepath.Ext(entry.Name()), ".eml") {
			continue
		}
		m, e := readEML(root, entry.Name())
		if e != nil {
			skipped++
			continue
		}
		if _, exists := batch[m.external]; exists {
			continue
		}
		sanitized, sErr := sanitizeImportedEML(ctx, entry.Name(), m)
		if sErr != nil {
			if ctx.Err() != nil {
				return 0, ctx.Err()
			}
			// Fail-closed: audit error rejects the message rather than importing unverified text.
			skipped++
			continue
		}
		m = sanitized
		size += len(m.cmd.Body) + len(m.cmd.Sender) + len(m.cmd.Title) + len(m.external)
		for _, p := range m.parents {
			size += len(p)
		}
		if size > 64<<20 || len(order) >= 10000 {
			return 0, errors.New("слишком большой каталог писем, разделите его на части")
		}
		order = append(order, m.external)
		batch[m.external] = m
	}
	count := 0
	var nextRev int64
	if len(order) > 0 {
		ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		err = pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
			q := dbgen.New(tx)
			if _, e := q.LockDeskRevForUpdate(ctx); e != nil {
				return e
			}
			w := work{ctx, tx, a}
			added, bad, e := w.importBatch(order, batch)
			if e != nil {
				return e
			}
			count = added
			skipped += bad
			if count == 0 {
				return nil
			}
			nextRev, e = q.BumpDeskRev(ctx)
			return e
		})
		if err != nil {
			if ctx.Err() != nil {
				return 0, ctx.Err()
			}
			return 0, errors.New("ошибка записи почты в локальную базу")
		}
		if nextRev > 0 {
			// Imported EML mail is always private — publish strictly to events:operator.
			a.publishEvent(StreamEvent{Rev: nextRev, Kind: "mail", Private: true})
		}
	}
	if skipped > 0 {
		return count, fmt.Errorf("пропущено писем .eml: %d", skipped)
	}
	return count, nil
}

// Resolve parents before children even when filenames are in reverse order.
// Deduplication against existing messages runs BEFORE writing sanitized blobs into desk_blobs.
func (w work) importBatch(order []string, batch map[string]incoming) (int, int, error) {
	q := dbgen.New(w.Tx)
	existingRows, err := q.ImportListAccountMessages(w.Context, mailAccount)
	if err != nil {
		return 0, 0, err
	}
	known := make(map[string]int64, len(existingRows))
	for _, r := range existingRows {
		known[r.ExternalID] = r.ID
	}

	var added, skipped int
	var visit func(string) error
	visit = func(ext string) error {
		if _, seen := known[ext]; seen {
			return nil
		}
		m := batch[ext]
		// A zero marks an unfinished or cyclic branch.
		known[ext] = 0
		for _, parent := range m.parents {
			_, stored := known[parent]
			_, queued := batch[parent]
			if !stored && !queued {
				continue
			}
			if err := visit(parent); err != nil {
				return err
			}
			if known[parent] == 0 {
				skipped++
				return nil
			}
			m.cmd.ID = known[parent]
			break
		}

		// Store sanitized payload in desk_blobs only AFTER deduplication confirms this message is new.
		sanitizedBlobSHA := ""
		if len(m.sanitizedBlob) > 0 && len(m.sanitizedBlob) <= maxBlobBytes {
			sum := sha256.Sum256(m.sanitizedBlob)
			digest := hex.EncodeToString(sum[:])
			if err := q.IngestInsertSanitizedBlob(w.Context, dbgen.IngestInsertSanitizedBlobParams{
				Sha256:    digest,
				SizeBytes: int64(len(m.sanitizedBlob)),
				Data:      m.sanitizedBlob,
			}); err != nil {
				return err
			}
			sanitizedBlobSHA = digest
		}

		prov := provenanceInput{
			Channel:             "eml",
			SenderKind:          "unknown",
			IngressPrincipalID:  "maildir",
			Integrity:           "untrusted",
			Confidentiality:     "private",
			SanitizedBlobSHA256: sanitizedBlobSHA,
			OriginalSHA256:      m.rawSHA256,
			AuditFindings:       m.auditFindings,
		}
		m.cmd.Private = true
		_, id, _, err := w.receiveWithProvenance(m.cmd, mailAccount, ext, prov, true)
		if err != nil {
			return err
		}
		known[ext] = id
		added++
		return nil
	}
	for _, ext := range order {
		if err := visit(ext); err != nil {
			return 0, 0, err
		}
	}
	return added, skipped, nil
}

// sanitizeImportedEML audits an imported email fail-closed, unconditionally strips
// BiDi, Unicode Tag, and Zero-Width runes, redacts any detected secrets before storage,
// and records structured audit findings in message_provenance without mutating the body
// with inline text banners.
func sanitizeImportedEML(ctx context.Context, filename string, m incoming) (incoming, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	rep, err := security.AuditText(ctx, filename, m.cmd.Title+"\n"+m.cmd.Body)
	if err != nil {
		return incoming{}, err
	}

	title, _ := security.StripIngressUnicode(m.cmd.Title)
	body, _ := security.StripIngressUnicode(m.cmd.Body)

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
			return incoming{}, rErr
		}
		redactedBody, _, rErr := security.Redact(ctx, body)
		if rErr != nil {
			return incoming{}, rErr
		}
		title = redactedTitle
		body = redactedBody
	}

	m.cmd.Title = normalizeImportedTitle(title)
	m.cmd.Body = strings.TrimSpace(body)
	if m.cmd.Body == "" {
		m.cmd.Body = "(пустое сообщение)"
	}
	m.auditFindings = rep.Findings
	if m.auditFindings == nil {
		m.auditFindings = []security.AuditFinding{}
	}
	sanitizedPayload := fmt.Sprintf("From: %s\nSubject: %s\n\n%s\n", m.cmd.Sender, m.cmd.Title, m.cmd.Body)
	if len(sanitizedPayload) <= maxBlobBytes {
		m.sanitizedBlob = []byte(sanitizedPayload)
	}
	return m, nil
}

func normalizeImportedTitle(title string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		return "Без темы"
	}
	if runes := []rune(title); len(runes) > 160 {
		return string(runes[:157]) + "..."
	}
	return title
}
