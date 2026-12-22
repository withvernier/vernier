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

func TestRequestAuthErrorMapping401AndRemote403(t *testing.T) {
	t.Run("401 maps to ErrUnauthorized with vrn login hint", func(t *testing.T) {
		send := Request(func(context.Context, string, string, []byte, string) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusUnauthorized,
				Header:     http.Header{"Content-Type": {"application/problem+json"}},
				Body:       io.NopCloser(strings.NewReader(`{"detail":"Требуется аутентификация."}`)),
			}, nil
		})
		for _, err := range []error{
			send.RequestForPart(t.Context(), http.MethodGet, "/api/state", nil, nil, ""),
			send.RequestWithProblem(t.Context(), http.MethodPost, "/api/action", nil, nil),
		} {
			if !errors.Is(err, ErrUnauthorized) || !strings.Contains(err.Error(), "vrn login") {
				t.Fatalf("401 err = %v, want ErrUnauthorized with vrn login hint", err)
			}
		}
	})

	t.Run("remote 403 with WWW-Authenticate maps to ErrUnauthorized", func(t *testing.T) {
		send := Request(func(context.Context, string, string, []byte, string) (*http.Response, error) {
			hdr := make(http.Header)
			hdr.Set("WWW-Authenticate", "Bearer")
			hdr.Set("Content-Type", "application/problem+json")
			return &http.Response{
				StatusCode: http.StatusForbidden,
				Header:     hdr,
				Body:       io.NopCloser(strings.NewReader(`{"detail":"forbidden"}`)),
			}, nil
		})
		if err := send.requestForPart(t.Context(), http.MethodGet, "/api/state", nil, nil, "", true); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("remote 403 WWW-Authenticate RequestForPart err = %v, want ErrUnauthorized", err)
		}
		if err := send.requestWithProblem(t.Context(), http.MethodPost, "/api/action", nil, nil, true); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("remote 403 WWW-Authenticate RequestWithProblem err = %v, want ErrUnauthorized", err)
		}
	})

	t.Run("remote 403 with JSON auth error maps to ErrUnauthorized", func(t *testing.T) {
		send := Request(func(context.Context, string, string, []byte, string) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusForbidden,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"error":"invalid_token","detail":"Токен отозван."}`)),
			}, nil
		})
		if err := send.requestForPart(t.Context(), http.MethodPost, "/api/action", nil, nil, "R1", true); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("remote 403 JSON auth err = %v, want ErrUnauthorized", err)
		}
	})

	t.Run("remote 403 business refusal is preserved", func(t *testing.T) {
		send := Request(func(context.Context, string, string, []byte, string) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusForbidden,
				Header:     http.Header{"Content-Type": {"application/problem+json"}},
				Body:       io.NopCloser(strings.NewReader(`{"detail":"путь вне утверждённой области изменений."}`)),
			}, nil
		})
		err := send.requestForPart(t.Context(), http.MethodPost, "/api/check-write", nil, nil, "R1", true)
		if err == nil || errors.Is(err, ErrUnauthorized) || !strings.Contains(err.Error(), "вне утверждённой области") {
			t.Fatalf("remote 403 business refusal err = %v, want preserved refusal", err)
		}
	})
}
