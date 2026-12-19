package mail

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadKeepsFirstAcceptedMessageBeforeStorage(t *testing.T) {
	dir := t.TempDir()
	const header = "Message-ID: <a@example.org>\r\nFrom: a@example.org\r\nSubject: status\r\n\r\n"
	for name, body := range map[string]string{
		"01.eml": "invalid", "02.eml": header + "first", "03.EML": header + "second", "04.txt": "ignored",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	batch, err := Load(t.Context(), dir, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(batch.Order) != 1 || batch.Order[0] != "<a@example.org>" || batch.Skipped != 1 {
		t.Fatalf("batch=%+v", batch)
	}
	msg := batch.Messages[batch.Order[0]]
	if msg.Body != "first" || !msg.Private || msg.SanitizedBlob != nil || len(msg.RawSHA256) != 64 {
		t.Fatalf("message=%+v", msg)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Load(ctx, dir, 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled batch returned %v", err)
	}
}
