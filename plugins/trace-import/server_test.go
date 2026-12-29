package traceimport

import (
	"bufio"
	"encoding/json"
	"io"
	"path/filepath"
	"slices"
	"testing"

	"vernier/pkg/pluginapi"
)

func TestTraceImportPluginManifestAndRPCCollect(t *testing.T) {
	m, err := LoadManifest()
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	if m.ID != "vernier.trace-import" {
		t.Fatalf("manifest id = %q, want vernier.trace-import", m.ID)
	}
	if !slices.Contains(m.Capabilities, CapabilityTraceImport) {
		t.Fatalf("manifest capabilities = %v, missing %q", m.Capabilities, CapabilityTraceImport)
	}

	_, checkout, home := traceImportFixtureScope(t)
	codexDir := filepath.Join(home, ".codex", "sessions", "2026", "04", "02")
	writeTraceJSONLFixture(t, codexDir, "rollout-rpc.jsonl",
		codexTraceFixtureHeader(t, "rpc-session", checkout, "")+
			codexTraceFixtureCall(t, "rpc-call", "pytest private_case.py", checkout)+
			codexTraceFixtureOutput(t, "rpc-call", codexTraceFixtureExit(1)))

	srv, err := NewServer()
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() {
		defer outW.Close()
		done <- srv.Serve(t.Context(), inR, outW)
	}()

	reader := bufio.NewReader(outR)
	sendAndRead := func(id int, method string, params any) []byte {
		t.Helper()
		line := mustMarshalRPCRequest(t, id, method, params) + "\n"
		if _, err := io.WriteString(inW, line); err != nil {
			t.Fatalf("write %s: %v", method, err)
		}
		respLine, err := reader.ReadBytes('\n')
		if err != nil {
			t.Fatalf("read %s: %v", method, err)
		}
		return respLine
	}

	_ = sendAndRead(1, pluginapi.MethodInitialize, pluginapi.InitializeParams{
		ProtocolVersion: pluginapi.ProtocolVersion,
		PluginID:        "vernier.trace-import",
	})
	rawResp := sendAndRead(2, MethodTraceImport, ImportParams{
		Checkout: checkout,
		Home:     home,
		Source:   "codex",
	})
	_ = sendAndRead(3, pluginapi.MethodShutdown, nil)
	_ = inW.Close()
	if err := <-done; err != nil {
		t.Fatalf("Serve: %v", err)
	}

	var resp struct {
		Result ImportResult        `json:"result"`
		Error  *pluginapi.RPCError `json:"error"`
	}
	if err := json.Unmarshal(rawResp, &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Error != nil {
		t.Fatalf("rpc error: %+v", resp.Error)
	}
	if len(resp.Result.Sources) != 1 || resp.Result.Sources[0].Source != "codex" || len(resp.Result.Sources[0].Episodes) != 1 {
		t.Fatalf("unexpected rpc result: %+v", resp.Result)
	}
}

func mustMarshalRPCRequest(t *testing.T, id int, method string, params any) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
