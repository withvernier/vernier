package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"vernier/internal/viking"
)

func TestComparability(t *testing.T) {
	docs := rebuild(t, lab(t), "north")
	t.Setenv("VRN_OV_URL", "http://127.0.0.1:1")
	var out bytes.Buffer
	if err := compare(&out, docs, 0, true); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"exact", "bm25", "exact+bm25"} {
		for _, group := range []string{"paraphrase n=20", "exact n=10", "absent n=10"} {
			if !strings.Contains(out.String(), name+" "+group) {
				t.Fatal(name, group)
			}
		}
	}
	if !strings.Contains(out.String(), "OpenViking SKIPPED") || strings.Contains(out.String(), "threshold_met") {
		t.Fatal("missing skip")
	}
	seen := map[string]bool{}
	for _, q := range questions {
		if seen[q.query] {
			t.Fatal("duplicate", q.query)
		}
		seen[q.query] = true
	}
	baseline, err := measure(io.Discard, "baseline", combined(exactSearch(docs), lexical(docs), nil), docs, false)
	if err != nil {
		t.Fatal(err)
	}
	if baseline[exact].first != 10 || baseline[paraphrase].hits != 17 || baseline[absent].falsePositives != 6 {
		t.Fatalf("baseline changed: %s", out.String())
	}
}

func TestThresholdAndFusion(t *testing.T) {
	base := scores{paraphrase: {hits: 13}, exact: {total: 10, first: 10}, absent: {falsePositives: 4}}
	for _, tc := range []struct {
		hits, first, falsePositives int
		ok                          bool
	}{
		{16, 10, 4, false}, {17, 10, 4, true}, {17, 9, 4, false}, {18, 10, 5, false},
	} {
		candidate := scores{paraphrase: {hits: tc.hits}, exact: {total: 10, first: tc.first}, absent: {falsePositives: tc.falsePositives}}
		if meetsThreshold(base, candidate) != tc.ok {
			t.Fatal(tc)
		}
	}
	if got := fuse([]string{"b", "c"}, []string{"a", "c"}); !slices.Equal(got, []string{"c", "a", "b"}) {
		t.Fatal(got)
	}
}

func TestIsolatedComparison(t *testing.T) {
	docs := rebuild(t, lab(t), "north")
	files := map[string]string{}
	for _, d := range docs {
		files[resource(d)] = d.Body
	}
	for _, mode := range []string{"valid", "stale", "unknown", "memory", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("CTX253_LAB_KEY", "")
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("X-OpenViking-Account") != "ctx253" {
					t.Error("wrong account")
				}
				switch r.URL.Path {
				case "/api/v1/content/read":
					body, ok := files[r.URL.Query().Get("uri")]
					if !ok {
						t.Error("unexpected resource")
					}
					if mode == "stale" {
						body = "obsolete"
					}
					json.NewEncoder(w).Encode(map[string]any{"status": "ok", "result": body})
				case "/api/v1/search/find":
					var in map[string]any
					if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in["target_uri"] != scope || in["read_content"] != false {
						t.Error("unexpected find options", err)
					}
					if mode == "timeout" {
						w.WriteHeader(http.StatusGatewayTimeout)
						return
					}
					if mode == "memory" {
						fmt.Fprint(w, `{"status":"ok","result":{"memories":[{"uri":"viking://user/private"}]}}`)
						return
					}
					uri := resource(docs[0])
					if mode == "unknown" {
						uri = scope + "other.md"
					}
					fmt.Fprintf(w, `{"status":"ok","result":{"resources":[{"uri":%q}]}}`, uri)
				default:
					t.Error("unexpected endpoint")
				}
			}))
			defer srv.Close()
			var out bytes.Buffer
			err := compare(&out, docs, srv.Listener.Addr().(*net.TCPAddr).Port, false)
			if mode == "valid" {
				if err != nil || !strings.Contains(out.String(), "exact+bm25+OpenViking absent n=10") {
					t.Fatal(err, out.String())
				}
			} else if err == nil || strings.Contains(out.String(), "threshold_met") {
				t.Fatal("incomplete result counted", mode)
			}
		})
	}
}

func TestUnexpectedLocalSection(t *testing.T) {
	rank := func(string) ([]string, error) { return []string{"shared/south.md"}, nil }
	_, err := measure(io.Discard, "unknown", rank, []viking.Document{{Path: questions[0].want}}, false)
	if err == nil {
		t.Fatal("unexpected section accepted")
	}
}
