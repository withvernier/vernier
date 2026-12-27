package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

type telegramQuestionLetterDetail struct {
	Private bool     `json:"private"`
	Options []string `json:"options"`
}

// GetQuestionOptions loads public answer options for a persisted Desk question
// so Telegram inline buttons keep resolving after a Desk or plugin restart.
// Private questions fail closed and return nil, nil.
func (b *TelegramDeskBridge) GetQuestionOptions(ctx context.Context, questionID string) ([]string, error) {
	letterID, err := strconv.ParseInt(strings.TrimSpace(questionID), 10, 64)
	if err != nil || letterID <= 0 {
		return nil, nil
	}
	q, err := b.queries()
	if err != nil {
		return nil, err
	}
	row, err := q.MailGetLetterDetailJSON(ctx, letterID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(row.Letter) == 0 {
		return nil, nil
	}
	var detail telegramQuestionLetterDetail
	if err := json.Unmarshal(row.Letter, &detail); err != nil {
		return nil, err
	}
	if detail.Private || len(detail.Options) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(detail.Options))
	for _, opt := range detail.Options {
		if clean := strings.TrimSpace(opt); clean != "" {
			out = append(out, clean)
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}
