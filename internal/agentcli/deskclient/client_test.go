package deskclient

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestConflictWithAndWithoutPart(t *testing.T) {
	send := Request(func(context.Context, string, string, []byte, string) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusConflict, Header: http.Header{"Content-Type": {"application/problem+json; charset=utf-8"}}, Body: io.NopCloser(strings.NewReader(`{"detail":"already assigned."}`))}, nil
	})
	if err := send.RequestForPart(t.Context(), http.MethodPost, "/api/action", nil, nil, ""); !errors.Is(err, ErrStale) {
		t.Fatalf("unscoped conflict: %v", err)
	}
	if err := send.RequestForPart(t.Context(), http.MethodPost, "/api/action", nil, nil, "R1"); err == nil || err.Error() != "R1: already assigned." {
		t.Fatalf("part conflict: %v", err)
	}
}
