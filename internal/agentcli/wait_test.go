package agentcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestWaitRevision(t *testing.T) {
	t.Cleanup(SetWaitInterval(time.Millisecond))
	for _, tc := range []struct {
		name           string
		streams, polls int32
	}{
		{"update", 1, 0},
		{"event ID", 1, 0},
		{"disconnect", 2, 1},
		{"no SSE", 1, 2},
		{"state only", 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads, streams, polls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.Header.Get("X-VRN-Actor") != "agent" || r.Header.Get("Authorization") != "" {
					t.Error("expected read-only agent request")
				}
				switch r.URL.Path {
				case "/api/state":
					s := watchReconnectState(10, 1)
					if reads.Add(1) > 1 {
						s.Data.Rev = 11
						s.Data.Letters[0].Status = "accepted"
					}
					_ = json.NewEncoder(w).Encode(s)
				case "/api/events":
					n := streams.Add(1)
					if r.Header.Get("Last-Event-ID") != "10" {
						t.Error("wrong resume cursor")
					}
					if tc.name == "no SSE" || tc.name == "state only" {
						http.NotFound(w, r)
						return
					}
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "event: update\ndata: {\"rev\":10}\n\n")
					if tc.name == "event ID" {
						fmt.Fprint(w, "id: 11\nevent: update\ndata: {}\n\n")
						return
					}
					if tc.name == "disconnect" && n == 1 {
						return
					}
					fmt.Fprint(w, "event: update\ndata: {\"rev\":11,\"status\":\"dismissed\",\"body\":\"secret\"}\n\n")
				case "/api/revision":
					n := polls.Add(1)
					if tc.name == "state only" {
						http.NotFound(w, r)
						return
					}
					fmt.Fprint(w, 9+n)
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
				}
			}))
			defer srv.Close()
			c := local(testServerPort(t, srv))
			out, err := c.wait(t.Context(), []string{"-letter", "1", "-timeout", "2s"})
			if err != nil || out["status"] != "accepted" || out["rev"] != int64(11) || out["body"] != nil {
				t.Fatal(out, err)
			}
			if reads.Load() != 2 || streams.Load() != tc.streams || polls.Load() != tc.polls {
				t.Fatalf("state=%d events=%d revision=%d", reads.Load(), streams.Load(), polls.Load())
			}
		})
	}
}

func TestWaitQuietStreamDeadline(t *testing.T) {
	t.Cleanup(SetWaitInterval(time.Millisecond))
	var reads, streams atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/state":
			reads.Add(1)
			_ = json.NewEncoder(w).Encode(watchReconnectState(10, 1))
		case "/api/events":
			streams.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "event: ping\ndata: {\"rev\":12}\n\nevent: update\ndata: {\"rev\":10}\n\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	c := local(testServerPort(t, srv))
	out, err := c.wait(t.Context(), []string{"-letter", "1", "-timeout", "150ms"})
	if !errors.Is(err, context.DeadlineExceeded) || out != nil || reads.Load() != 1 || streams.Load() != 1 {
		t.Fatalf("wait=%v err=%v state=%d events=%d", out, err, reads.Load(), streams.Load())
	}

	// watch shares the quiet stream path after its initial inbox has been acknowledged.
	t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())
	inbox, err := c.delivery(t.Context(), "inbox", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.delivery(t.Context(), "ack", []string{"-cursor", inbox["cursor"].(string)}); err != nil {
		t.Fatal(err)
	}
	if reads.Load() != 3 || streams.Load() != 1 {
		t.Fatalf("inbox/ack state=%d events=%d", reads.Load(), streams.Load())
	}
	out, err = c.delivery(t.Context(), "watch", []string{"-timeout", "150ms"})
	if !errors.Is(err, context.DeadlineExceeded) || out != nil || reads.Load() != 4 || streams.Load() != 2 {
		t.Fatalf("watch=%v err=%v state=%d events=%d", out, err, reads.Load(), streams.Load())
	}
}
