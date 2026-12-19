package desk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/mail"
	"vernier/internal/security"
)

type ingestRequest struct {
	Channel           string `json:"channel"`
	ExternalID        string `json:"external_id"`
	ExternalRevision  string `json:"external_revision,omitempty"`
	ParentExternalID  string `json:"parent_external_id,omitempty"`
	ParentLetterID    int64  `json:"parent_letter_id,omitempty"`
	Sender            string `json:"sender"`
	SenderKind        string `json:"sender_kind,omitempty"`
	AuthorPrincipalID string `json:"author_principal_id,omitempty"`
	Title             string `json:"title"`
	Body              string `json:"body"`
	Private           *bool  `json:"private,omitempty"`
}

type ingestInput struct {
	Body ingestRequest
}

type ingestResponse struct {
	LetterID            int64  `json:"letter_id"`
	Status              string `json:"status"`
	Integrity           string `json:"integrity"`
	Confidentiality     string `json:"confidentiality"`
	Deduplicated        bool   `json:"deduplicated"`
	SuggestedTaskID     string `json:"suggested_task_id,omitempty"`
	SanitizedBlobSHA256 string `json:"sanitized_blob_sha256,omitempty"`
	OriginalSHA256      string `json:"original_sha256"`
}

type ingestOutput struct {
	Body ingestResponse
}

func (a *App) registerIngestAPI(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID:  "post-ingest",
		Method:       http.MethodPost,
		Path:         "/api/ingest",
		Summary:      "Ingest an external untrusted message (Jira, messenger, EML) into quarantine",
		MaxBodyBytes: maxAPIBodyBytes,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *ingestInput) (*ingestOutput, error) {
		p := principalFromContext(ctx)
		if !p.IsOperator() && !p.IsConnector() {
			return nil, huma.Error403Forbidden("Приём внешних сообщений доступен только коннектору или оператору.")
		}
		resp, err := a.ingestExternalMessage(ctx, p, in.Body)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &ingestOutput{Body: resp}, nil
	})
}

func (a *App) ingestExternalMessage(ctx context.Context, p Principal, req ingestRequest) (ingestResponse, error) {
	message, err := prepareExternalMessage(ctx, p, req)
	if err != nil {
		return ingestResponse{}, err
	}
	channel := message.provenance.Channel
	isPrivate := message.letter.Private

	txCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()

	var resp ingestResponse
	var nextRev int64
	err = pgx.BeginFunc(txCtx, a.db, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		if _, err := q.LockDeskRevForUpdate(txCtx); err != nil {
			return err
		}
		// Deduplicate by (account=channel, external_id) BEFORE writing to desk_blobs.
		existing, err := q.IngestFindExistingMessage(txCtx, dbgen.IngestFindExistingMessageParams{
			Account:    channel,
			ExternalID: message.dedupExternal,
		})
		if err == nil {
			resp = existingIngestResponse(existing)
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		// Resolve optional parent by parent_letter_id or parent_external_id.
		parentID := req.ParentLetterID
		if parentID == 0 && strings.TrimSpace(req.ParentExternalID) != "" {
			parentExt := strings.TrimSpace(req.ParentExternalID)
			foundParent, pErr := q.IngestFindParentMessageByExternalID(txCtx, dbgen.IngestFindParentMessageByExternalIDParams{
				Account:      channel,
				ExternalID:   parentExt,
				ExternalID_2: parentExt + "@rev:%",
			})
			if pErr == nil {
				parentID = foundParent
			} else if !errors.Is(pErr, pgx.ErrNoRows) {
				return pErr
			}
		}

		sanitizedBlobSHA := ""
		if len(message.sanitizedPayload) > 0 && len(message.sanitizedPayload) <= maxBlobBytes {
			bSum := sha256.Sum256(message.sanitizedPayload)
			digest := hex.EncodeToString(bSum[:])
			if err := q.IngestInsertSanitizedBlob(txCtx, dbgen.IngestInsertSanitizedBlobParams{
				Sha256:    digest,
				SizeBytes: int64(len(message.sanitizedPayload)),
				Data:      message.sanitizedPayload,
			}); err != nil {
				return err
			}
			sanitizedBlobSHA = digest
		}

		prov := message.provenance
		prov.SanitizedBlobSHA256 = sanitizedBlobSHA
		letter := message.letter
		letter.ID = parentID
		w := work{txCtx, tx, a}
		_, letterID, finalPriv, err := w.receiveWithProvenance(letter, channel, message.dedupExternal, prov, true)
		if err != nil {
			return err
		}
		isPrivate = finalPriv

		suggested, _ := q.IngestGetMessageSuggestedTaskID(txCtx, letterID)

		nextRev, err = q.BumpDeskRev(txCtx)
		if err != nil {
			return err
		}

		finalConf := "public"
		if finalPriv {
			finalConf = "private"
		}
		resp = ingestResponse{
			LetterID:            letterID,
			Status:              "pending",
			Integrity:           "untrusted",
			Confidentiality:     finalConf,
			Deduplicated:        false,
			SanitizedBlobSHA256: sanitizedBlobSHA,
			OriginalSHA256:      message.provenance.OriginalSHA256,
		}
		if suggested != nil {
			resp.SuggestedTaskID = *suggested
		}
		return nil
	})
	if err != nil {
		return ingestResponse{}, err
	}
	if !resp.Deduplicated && nextRev > 0 {
		a.publishEvent(StreamEvent{
			Rev:     nextRev,
			Kind:    "mail",
			Letter:  resp.LetterID,
			Private: isPrivate,
		})
	}
	return resp, nil
}

type preparedExternalMessage struct {
	letter           Command
	provenance       provenanceInput
	dedupExternal    string
	sanitizedPayload []byte
}

func prepareExternalMessage(ctx context.Context, p Principal, req ingestRequest) (preparedExternalMessage, error) {
	channel := strings.ToLower(strings.TrimSpace(req.Channel))
	switch channel {
	case "eml", "jira", "messenger":
	default:
		return preparedExternalMessage{}, problem("Укажите внешний канал: eml, jira или messenger")
	}

	extID := strings.TrimSpace(req.ExternalID)
	if extID == "" || len(extID) > 512 {
		return preparedExternalMessage{}, problem("Укажите корректный external_id")
	}
	extRev := strings.TrimSpace(req.ExternalRevision)
	if len(extRev) > 128 {
		return preparedExternalMessage{}, problem("Слишком длинный external_revision")
	}
	dedupExternal := extID
	if extRev != "" {
		dedupExternal = extID + "@rev:" + extRev
	}

	senderKind := strings.ToLower(strings.TrimSpace(req.SenderKind))
	switch senderKind {
	case "":
		senderKind = "unknown"
	case "human", "external_ai", "unknown":
	default:
		return preparedExternalMessage{}, problem("Укажите sender_kind: human, external_ai или unknown")
	}

	sender := strings.TrimSpace(req.Sender)
	if sender == "" {
		sender = "Внешний отправитель"
	}
	rawTitle := strings.TrimSpace(req.Title)
	rawBody := strings.TrimSpace(req.Body)
	if rawTitle == "" || rawBody == "" || strings.ContainsRune(rawTitle, 0) || strings.ContainsRune(rawBody, 0) {
		return preparedExternalMessage{}, problem("Заполните тему и текст внешнего сообщения")
	}

	isPrivate := true
	if channel != "eml" && req.Private != nil {
		isPrivate = *req.Private
	}

	// Compute original checksum BEFORE redaction/sanitization.
	origRaw := fmt.Sprintf("Channel: %s\nExternal-ID: %s\nFrom: %s\nSubject: %s\n\n%s\n", channel, dedupExternal, sender, rawTitle, rawBody)
	origSum := sha256.Sum256([]byte(origRaw))
	originalSHA := hex.EncodeToString(origSum[:])

	// Fail-closed security audit before any DB write.
	rep, err := security.AuditText(ctx, "ingest:"+channel, rawTitle+"\n"+rawBody)
	if err != nil {
		return preparedExternalMessage{}, problem("Проверка безопасности входящего сообщения завершилась ошибкой; сообщение отклонено")
	}

	// Unconditionally strip BiDi, Unicode Tag, and Zero-Width runes.
	title, _ := security.StripIngressUnicode(rawTitle)
	body, _ := security.StripIngressUnicode(rawBody)

	// Redact secrets BEFORE writing desk_blobs or letter.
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
			return preparedExternalMessage{}, problem("Не удалось отредактировать секреты во входящем сообщении")
		}
		redactedBody, _, rErr := security.Redact(ctx, body)
		if rErr != nil {
			return preparedExternalMessage{}, problem("Не удалось отредактировать секреты во входящем сообщении")
		}
		title = redactedTitle
		body = redactedBody
	}
	title = normalizeImportedTitle(title)
	body = strings.TrimSpace(body)
	if body == "" {
		body = "(пустое сообщение)"
	}

	sanitizedPayload := []byte(fmt.Sprintf("Channel: %s\nExternal-ID: %s\nFrom: %s\nSubject: %s\n\n%s\n", channel, dedupExternal, sender, title, body))

	conf := "public"
	if isPrivate {
		conf = "private"
	}
	return preparedExternalMessage{
		letter:        Command{Sender: sender, Title: title, Body: body, Private: isPrivate},
		dedupExternal: dedupExternal,
		provenance: provenanceInput{
			Channel:            channel,
			SenderKind:         senderKind,
			IngressPrincipalID: p.ID,
			AuthorPrincipalID:  strings.TrimSpace(req.AuthorPrincipalID),
			Integrity:          "untrusted",
			Confidentiality:    conf,
			OriginalSHA256:     originalSHA,
			AuditFindings:      rep.Findings,
		},
		sanitizedPayload: sanitizedPayload,
	}, nil
}

func existingIngestResponse(existing dbgen.IngestFindExistingMessageRow) ingestResponse {
	resp := ingestResponse{
		LetterID:        existing.ID,
		Status:          existing.Status,
		Integrity:       existing.Integrity,
		Confidentiality: existing.Confidentiality,
		Deduplicated:    true,
	}
	if existing.SuggestedTaskID != nil {
		resp.SuggestedTaskID = *existing.SuggestedTaskID
	}
	if existing.SanitizedBlobSha256 != nil {
		resp.SanitizedBlobSHA256 = *existing.SanitizedBlobSha256
	}
	if existing.OriginalSha256 != nil {
		resp.OriginalSHA256 = *existing.OriginalSha256
	}
	return resp
}

const mailAccount = "maildir"

// ImportMail commits one batch of valid messages. A positive count with an
// error means that some files were skipped without blocking other threads.
func (a *App) ImportMail(ctx context.Context, dir string) (int, error) {
	batch, err := mail.Load(ctx, dir, maxBlobBytes)
	if err != nil {
		return 0, err
	}
	skipped := batch.Skipped
	count := 0
	var nextRev int64
	if len(batch.Order) > 0 {
		ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		err = pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
			q := dbgen.New(tx)
			if _, e := q.LockDeskRevForUpdate(ctx); e != nil {
				return e
			}
			w := work{ctx, tx, a}
			added, bad, e := w.importBatch(batch.Order, batch.Messages)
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
func (w work) importBatch(order []string, batch map[string]mail.Message) (int, int, error) {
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
		if len(m.SanitizedBlob) > 0 && len(m.SanitizedBlob) <= maxBlobBytes {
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

		prov := provenanceInput{
			Channel:             "eml",
			SenderKind:          "unknown",
			IngressPrincipalID:  "maildir",
			Integrity:           "untrusted",
			Confidentiality:     "private",
			SanitizedBlobSHA256: sanitizedBlobSHA,
			OriginalSHA256:      m.RawSHA256,
			AuditFindings:       m.AuditFindings,
		}

		_, id, _, err := w.receiveWithProvenance(cmd, mailAccount, ext, prov, true)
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

func normalizeImportedTitle(title string) string { return mail.NormalizeTitle(title) }
