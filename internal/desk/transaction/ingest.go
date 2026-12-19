package transaction

import (
	"crypto/sha256"
	"encoding/hex"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/mail"
)

// Resolve parents before children, deduplicating before writing sanitized blobs.
func (w Work) ImportBatch(order []string, batch map[string]mail.Message) (int, int, error) {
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
		cmd := Command{Sender: m.Sender, Title: m.Title, Body: m.Body, Private: true}
		// A zero marks an unfinished or cyclic branch.
		known[ext] = 0
		for _, parent := range m.Parents {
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
			cmd.ID = known[parent]
			break
		}

		// Store sanitized payload in desk_blobs only AFTER deduplication confirms this message is new.
		sanitizedBlobSHA := ""
		if len(m.SanitizedBlob) > 0 && len(m.SanitizedBlob) <= knowledge.MaxBlobBytes {
			sum := sha256.Sum256(m.SanitizedBlob)
			digest := hex.EncodeToString(sum[:])
			if err := q.IngestInsertSanitizedBlob(w.Context, dbgen.IngestInsertSanitizedBlobParams{
				Sha256:    digest,
				SizeBytes: int64(len(m.SanitizedBlob)),
				Data:      m.SanitizedBlob,
			}); err != nil {
				return err
			}
			sanitizedBlobSHA = digest
		}

		prov := ProvenanceInput{
			Channel:             "eml",
			SenderKind:          "unknown",
			IngressPrincipalID:  "maildir",
			Integrity:           "untrusted",
			Confidentiality:     "private",
			SanitizedBlobSHA256: sanitizedBlobSHA,
			OriginalSHA256:      m.RawSHA256,
			AuditFindings:       m.AuditFindings,
		}

		_, id, _, err := w.ReceiveWithProvenance(cmd, mailAccount, ext, prov, true)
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
