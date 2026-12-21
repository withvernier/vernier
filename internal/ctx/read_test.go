package ctx

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestHTTPReadOnly(t *testing.T) {
	for _, mode := range []string{"ok", "redirect", "forbidden", "changed", "invalid"} {
		t.Run(mode, func(t *testing.T) {
			s := sample(t, "pending")
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				if n > 4 {
					t.Error("unexpected request")
					http.Error(w, "error", 500)
					return
				}
				kind := []string{"workflow", "continuity", "traceability", "workflow"}[n-1]
				if r.Method != "GET" || r.URL.Path != "/prefix/api/v1/tasks/"+s.TaskID+"/"+kind || r.Header.Get("Authorization") != "Bearer test-only" {
					t.Error("unexpected HTTP request")
					http.Error(w, "error", 500)
					return
				}
				switch mode {
				case "redirect":
					http.Redirect(w, r, "/other", 302)
					return
				case "forbidden":
					http.Error(w, "private message", 403)
					return
				case "invalid":
					fmt.Fprint(w, "private message")
					return
				case "changed":
					if n == 4 {
						s.Workflow.Revision++
					}
				}
				_ = json.NewEncoder(w).Encode([]any{s.Workflow, s.Continuity, s.Trace, s.Workflow}[n-1])
			}))
			defer server.Close()
			snapshot, err := Fetch(t.Context(), server.URL+"/prefix/", s.TaskID, "test-only")
			if mode == "ok" {
				if err != nil {
					t.Fatal(err)
				}
				result, err := Compare(snapshot)
				if err != nil || len(result.Card.Inbox) != 1 || calls.Load() != 4 {
					t.Fatal(err, result)
				}
			} else {
				if err == nil || strings.Contains(err.Error(), "test-only") || strings.Contains(err.Error(), "private message") {
					t.Fatal(err)
				}
				if mode != "changed" && calls.Load() != 1 {
					t.Fatal(calls.Load())
				}
			}
		})
	}
}

func TestRejectInvalidEndpoint(t *testing.T) {
	id := sample(t, "pending").TaskID
	for _, url := range []string{"http://example.invalid", "https://secret@host.test", "https://host.test?secret=1", "https://host.test#secret", "file:///tmp/"} {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := Fetch(ctx, url, id, "test-only"); err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "GET") {
			t.Fatal(err)
		}
	}
}

func TestRejectInvalidSnapshot(t *testing.T) {
	for _, data := range []string{"{}", "null", "[]", "{} {}", "{\"task_id\":\"1\",\"workflow\":{}}"} {
		s, err := Read(strings.NewReader(data))
		if err == nil {
			_, err = Compare(s)
		}
		if err == nil {
			t.Fatal("invalid snapshot accepted")
		}
	}
}

func TestRejectMissingTokenMentionsVRNCompareToken(t *testing.T) {
	id := sample(t, "pending").TaskID
	for _, token := range []string{"", "   ", "bad\ntoken"} {
		_, err := Fetch(t.Context(), "https://host.test", id, token)
		if err == nil || !strings.Contains(err.Error(), "VRN_COMPARE_TOKEN") {
			t.Fatalf("token %q: got err=%v, want VRN_COMPARE_TOKEN", token, err)
		}
	}
}
