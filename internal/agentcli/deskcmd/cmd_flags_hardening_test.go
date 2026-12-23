package deskcmd_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/alecthomas/kong"

	"vernier/internal/agentcli/contextpack"
	"vernier/internal/agentcli/deskcmd"
)

func TestJournalExportPreservesDashPrefixedQueryValues(t *testing.T) {
	var lastQuery string
	var lastPinned string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastQuery = r.URL.Query().Get("q")
		lastPinned = r.URL.Query().Get("pinned")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"entries": []map[string]any{},
			"total":   0,
		})
	}))
	defer srv.Close()

	_, portStr, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatalf("split host port: %v", err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatalf("parse port: %v", err)
	}

	cases := []struct {
		name       string
		args       []string
		wantQuery  string
		wantPinned string
	}{
		{
			name:      "double dash flag with separate double dash query",
			args:      []string{"--q", "--lang"},
			wantQuery: "--lang",
		},
		{
			name:      "double dash flag with equals double dash query",
			args:      []string{"--q=--lang"},
			wantQuery: "--lang",
		},
		{
			name:       "single dash flag with separate double dash query and bool flag",
			args:       []string{"-pinned", "-q", "--lang"},
			wantQuery:  "--lang",
			wantPinned: "true",
		},
		{
			name:       "double dash bool flag before query",
			args:       []string{"--pinned", "--q", "--rev"},
			wantQuery:  "--rev",
			wantPinned: "true",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lastQuery = ""
			lastPinned = ""
			var out bytes.Buffer
			if err := contextpack.RunOperatorJournalExport(t.Context(), port, tc.args, &out); err != nil {
				t.Fatalf("RunOperatorJournalExport(%v) failed: %v", tc.args, err)
			}
			if lastQuery != tc.wantQuery {
				t.Errorf("query q = %q, want %q", lastQuery, tc.wantQuery)
			}
			if lastPinned != tc.wantPinned {
				t.Errorf("pinned = %q, want %q", lastPinned, tc.wantPinned)
			}
		})
	}
}

func TestSubmitCmdParsesNoPushBoolFlagInAnyPosition(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{
			name: "no-push before rev",
			args: []string{"VRN-7", "--no-push", "--rev", "2", "--part", "R1", "--body", "text"},
		},
		{
			name: "no-push after body",
			args: []string{"VRN-7", "--rev", "2", "--part", "R1", "--body", "text", "--no-push"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var cmd deskcmd.SubmitCmd
			parser, err := kong.New(
				&cmd,
				kong.Writers(io.Discard, io.Discard),
				kong.WithHyphenPrefixedParameters(true),
				kong.Exit(func(int) {}),
			)
			if err != nil {
				t.Fatalf("kong.New: %v", err)
			}
			if _, err := parser.Parse(tc.args); err != nil {
				t.Fatalf("Parse(%v) failed: %v", tc.args, err)
			}
			if !cmd.NoPush {
				t.Errorf("NoPush = false, want true")
			}
			if cmd.Rev != 2 {
				t.Errorf("Rev = %d, want 2", cmd.Rev)
			}
			if cmd.Part != "R1" {
				t.Errorf("Part = %q, want R1", cmd.Part)
			}
			if cmd.Body != "text" {
				t.Errorf("Body = %q, want text", cmd.Body)
			}
		})
	}
}
