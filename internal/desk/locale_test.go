package desk

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"vernier/internal/desk/locale"
	"vernier/internal/desk/transaction"
	"vernier/internal/i18n"
)

func TestLocaleResolveAcceptLanguageAndEnvFallback(t *testing.T) {
	t.Parallel()
	envWith := func(vals map[string]string) func(string) (string, bool) {
		return func(key string) (string, bool) {
			v, ok := vals[key]
			return v, ok
		}
	}
	reqWithHeader := func(hdr string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/api/state", nil)
		if hdr != "" {
			r.Header.Set("Accept-Language", hdr)
		}
		return r
	}

	cases := []struct {
		name   string
		req    *http.Request
		env    map[string]string
		expect i18n.Locale
	}{
		{
			name:   "Accept-Language overrides VRN_LANG",
			req:    reqWithHeader("ja;q=0.8, de-DE;q=0.9"),
			env:    map[string]string{"VRN_LANG": "ru"},
			expect: i18n.LocaleDE,
		},
		{
			name:   "Explicit Accept-Language en overrides VRN_LANG ru",
			req:    reqWithHeader("en-US,en;q=0.9"),
			env:    map[string]string{"VRN_LANG": "ru"},
			expect: i18n.LocaleEN,
		},
		{
			name:   "Missing Accept-Language falls back to VRN_LANG",
			req:    reqWithHeader(""),
			env:    map[string]string{"VRN_LANG": "ru", "LANG": "fr_FR.UTF-8"},
			expect: i18n.LocaleRU,
		},
		{
			name:   "Wildcard Accept-Language falls back to VRN_LANG",
			req:    reqWithHeader("*"),
			env:    map[string]string{"VRN_LANG": "ko"},
			expect: i18n.LocaleKO,
		},
		{
			name:   "Unsupported Accept-Language falls back to LANG",
			req:    reqWithHeader("tlh, xx-YY;q=0.5"),
			env:    map[string]string{"LANG": "es_ES.UTF-8"},
			expect: i18n.LocaleES,
		},
		{
			name:   "Zero quality tag is ignored and falls back to env",
			req:    reqWithHeader("ru;q=0"),
			env:    map[string]string{"VRN_LANG": "ja"},
			expect: i18n.LocaleJA,
		},
		{
			name:   "Nil request falls back to default en when env empty",
			req:    nil,
			env:    map[string]string{},
			expect: i18n.LocaleEN,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := locale.ResolveWithLookup(tc.req, envWith(tc.env))
			if got != tc.expect {
				t.Fatalf("locale.ResolveWithLookup() = %q, want %q", got, tc.expect)
			}
		})
	}
}

func TestLocaleMiddlewareAndContextPropagation(t *testing.T) {
	t.Setenv("VRN_LANG", "en")
	var captured i18n.Locale
	h := locale.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured = locale.FromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodPost, "/api/action", nil)
	req.Header.Set("Accept-Language", "ru-RU,ru;q=0.9,en;q=0.8")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if captured != i18n.LocaleRU {
		t.Fatalf("captured locale = %q, want %q", captured, i18n.LocaleRU)
	}

	// Without context value, falls back to VRN_LANG.
	t.Setenv("VRN_LANG", "ja")
	if got := locale.FromContext(context.Background()); got != i18n.LocaleJA {
		t.Fatalf("locale.FromContext(Background) = %q, want %q", got, i18n.LocaleJA)
	}
}

func TestLocaleDeskMessagesAndNotifyEvents(t *testing.T) {
	if got := locale.StatusMessage(i18n.LocaleEN, "desk.status.ready"); got != "Vernier Desk is ready." {
		t.Fatalf("en ready = %q", got)
	}
	if got := locale.StatusMessage(i18n.LocaleRU, "desk.status.merge_required", "branch", "main"); got != "Требуется актуализировать ветку перед слиянием в main." {
		t.Fatalf("ru merge_required = %q", got)
	}
	if got := locale.ErrorMessage(i18n.LocaleEN, "desk.error.taint_blocked"); got != "Action blocked by information-flow taint policy." {
		t.Fatalf("en taint_blocked = %q", got)
	}

	// Verify localized notification events preserve machine fields (Level, Key, Rev) across locales.
	enCtx := locale.WithLocale(context.Background(), i18n.LocaleEN)
	ruCtx := locale.WithLocale(context.Background(), i18n.LocaleRU)

	cases := []struct {
		name      string
		cmd       Command
		res       transaction.Result
		wantLevel string
		wantKey   string
		wantEN    string
		wantRU    string
	}{
		{
			name:      "ask",
			cmd:       Command{Action: "ask", Title: "Choose format"},
			res:       transaction.Result{Letter: 10},
			wantLevel: NotifyLevelA1,
			wantKey:   "msg-10",
			wantEN:    "Vernier · A1 Clarification",
			wantRU:    "Vernier · A1 Уточнение",
		},
		{
			name:      "critical with part",
			cmd:       Command{Action: "critical", Part: "R2", Change: "Schema change"},
			res:       transaction.Result{Letter: 11},
			wantLevel: NotifyLevelA3,
			wantKey:   "msg-11",
			wantEN:    "Vernier · A3 Change R2",
			wantRU:    "Vernier · A3 Изменение R2",
		},
		{
			name:      "plan",
			cmd:       Command{Action: "plan", Rows: []Criteria{{Text: "Implement R1"}}},
			res:       transaction.Result{Request: 20},
			wantLevel: NotifyLevelA2,
			wantKey:   "review-20",
			wantEN:    "Vernier · A2 New plan",
			wantRU:    "Vernier · A2 Новый план",
		},
		{
			name:      "submit with part",
			cmd:       Command{Action: "submit", Part: "R2", Body: "Done"},
			res:       transaction.Result{Request: 21},
			wantLevel: NotifyLevelA2,
			wantKey:   "review-21",
			wantEN:    "Vernier · L2 Result R2",
			wantRU:    "Vernier · A2 Результат R2",
		},
		{
			name:      "receive proposal",
			cmd:       Command{Action: "receive", Title: "Proposal"},
			res:       transaction.Result{Letter: 12},
			wantLevel: NotifyLevelA2,
			wantKey:   "msg-12",
			wantEN:    "Vernier · A2 New proposal",
			wantRU:    "Vernier · A2 Новое предложение",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			enEv := buildNotifyEvent(enCtx, nil, tc.cmd, tc.res, 42)
			ruEv := buildNotifyEvent(ruCtx, nil, tc.cmd, tc.res, 42)
			if enEv == nil || ruEv == nil {
				t.Fatalf("expected non-nil notify events, got en=%v ru=%v", enEv, ruEv)
			}
			if enEv.Level != tc.wantLevel || ruEv.Level != tc.wantLevel {
				t.Fatalf("machine Level mutated: en=%q ru=%q want=%q", enEv.Level, ruEv.Level, tc.wantLevel)
			}
			if enEv.Key != tc.wantKey || ruEv.Key != tc.wantKey {
				t.Fatalf("machine Key mutated: en=%q ru=%q want=%q", enEv.Key, ruEv.Key, tc.wantKey)
			}
			if enEv.Title != tc.wantEN {
				t.Fatalf("EN title = %q, want %q", enEv.Title, tc.wantEN)
			}
			if ruEv.Title != tc.wantRU {
				t.Fatalf("RU title = %q, want %q", ruEv.Title, tc.wantRU)
			}
		})
	}

	// Verify VRN_LANG env fallback when context has no explicit locale.
	t.Setenv("VRN_LANG", "ru")
	envEv := buildNotifyEvent(context.Background(), nil, Command{Action: "receive", Title: "Prop"}, transaction.Result{Letter: 99}, 7)
	if envEv == nil || envEv.Title != "Vernier · A2 Новое предложение" {
		t.Fatalf("VRN_LANG=ru notify event = %+v", envEv)
	}
}
