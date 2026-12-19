package agentcli

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPairFinishRequiresExplicitCheckResult(t *testing.T) {
	t.Chdir(t.TempDir())
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/api/pair/finish" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		_, _ = io.Copy(w, r.Body)
	}))
	defer srv.Close()
	c := client{origin: srv.URL, http: srv.Client()}
	args := []string{"--run", "1", "--sha", strings.Repeat("a", 40), "--auto-merge"}
	for _, bad := range []string{"", "--checks-passed", "--checks-passed=maybe"} {
		in := args
		if bad != "" {
			in = append(in, bad)
		}
		if _, err := c.pairFinishCmd(t.Context(), "", in); err == nil || !strings.Contains(err.Error(), "checks-passed") {
			t.Errorf("finish %q: expected explicit check result error, got %v", bad, err)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("invalid finish issued %d requests", calls.Load())
	}
	// Only this request may extend the default client's short timeout.
	c.http.Timeout = time.Nanosecond
	for value, want := range map[string]bool{"true": true, "false": false} {
		got, err := c.pairFinishCmd(t.Context(), "", append(args, "--checks-passed="+value))
		if err != nil || got["checks_passed"] != want || got["auto_merge"] != true {
			t.Fatalf("finish %s: got %v, %v", value, got, err)
		}
	}
	if c.http.Timeout != time.Nanosecond {
		t.Fatal("auto-merge changed the shared HTTP client")
	}
}
