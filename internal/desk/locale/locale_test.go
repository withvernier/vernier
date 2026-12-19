package locale

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"vernier/internal/i18n"
)

func TestLocaleIsScopedToRequest(t *testing.T) {
	t.Setenv("VRN_LANG", "ru")
	handler := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Language", FromContext(r.Context()))
	}))
	for _, tc := range []struct{ header, want string }{
		{"en", i18n.LocaleEN}, {"en;q=0, *", i18n.LocaleRU}, {"ja", i18n.LocaleJA}, {"", i18n.LocaleRU},
	} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("Accept-Language", tc.header)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if got := rec.Header().Get("Content-Language"); got != tc.want {
			t.Errorf("%q resolved as %q, want %q", tc.header, got, tc.want)
		}
		if got := FromContext(req.Context()); got != i18n.LocaleRU {
			t.Errorf("original context changed to %q", got)
		}
	}
}
