package secretscan

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	"vernier/pkg/pluginapi"
)

func syntheticGitHubPAT() string {
	return "ghp_" + "9xK2mPqR7vN4wL8sT3bF6hJ1cD5zA0yE2uW4"
}

func syntheticAWSKey() string {
	return "AKIA" + "4T7R6Q2M3N5P7K6L"
}

func TestManifestAndServerLifecycle(t *testing.T) {
	m, err := LoadManifest()
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	if m.ID != "vernier.secret-scan" {
		t.Fatalf("manifest id = %q, want vernier.secret-scan", m.ID)
	}
	if len(m.Capabilities) != 1 || m.Capabilities[0] != CapabilitySecretScan {
		t.Fatalf("manifest capabilities = %+v", m.Capabilities)
	}

	srv, err := NewServer(NewScanner())
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	ghp := syntheticGitHubPAT()
	reqs := []string{
		`{"jsonrpc":"2.0","id":1,"method":"plugin/initialize","params":{"protocol_version":1,"config":{}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"plugin/health","params":{}}`,
		`{"jsonrpc":"2.0","id":3,"method":"secret/scan","params":{"text":"token=` + ghp + `"}}`,
		`{"jsonrpc":"2.0","id":4,"method":"secret/redact","params":{"text":"token=` + ghp + ` ok=1"}}`,
		`{"jsonrpc":"2.0","id":5,"method":"plugin/shutdown","params":{}}`,
	}

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	serveErr := make(chan error, 1)
	go func() {
		err := srv.Serve(context.Background(), inR, outW)
		_ = outW.Close()
		serveErr <- err
	}()

	reader := bufio.NewReader(outR)
	lines := make([]string, 0, len(reqs))
	for _, req := range reqs {
		if _, err := io.WriteString(inW, req+"\n"); err != nil {
			t.Fatalf("write request: %v", err)
		}
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read response: %v", err)
		}
		lines = append(lines, strings.TrimSpace(line))
	}
	_ = inW.Close()
	if err := <-serveErr; err != nil {
		t.Fatalf("Serve: %v", err)
	}
	if len(lines) != len(reqs) {
		t.Fatalf("got %d responses, want %d", len(lines), len(reqs))
	}

	// Verify scan response never leaks the raw secret.
	if strings.Contains(lines[2], ghp) {
		t.Fatalf("scan response leaked raw secret: %s", lines[2])
	}
	var scanResp struct {
		Result ScanResult         `json:"result"`
		Error  *pluginapi.RPCError `json:"error"`
	}
	if err := json.Unmarshal([]byte(lines[2]), &scanResp); err != nil {
		t.Fatalf("unmarshal scan response: %v", err)
	}
	if scanResp.Error != nil || len(scanResp.Result.Findings) == 0 {
		t.Fatalf("unexpected scan response: %+v", scanResp)
	}

	// Verify redact response replaces the secret cleanly.
	var redactResp struct {
		Result RedactResult        `json:"result"`
		Error  *pluginapi.RPCError `json:"error"`
	}
	if err := json.Unmarshal([]byte(lines[3]), &redactResp); err != nil {
		t.Fatalf("unmarshal redact response: %v", err)
	}
	if redactResp.Error != nil || len(redactResp.Result.Findings) == 0 {
		t.Fatalf("unexpected redact response: %+v", redactResp)
	}
	if strings.Contains(redactResp.Result.Text, ghp) || !strings.Contains(redactResp.Result.Text, "[REDACTED:") {
		t.Fatalf("unexpected redacted text: %q", redactResp.Result.Text)
	}
}

func TestScannerConcurrentAndCancelledContext(t *testing.T) {
	sc := NewScanner()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := sc.Scan(ctx, "token="+syntheticGitHubPAT()); !errors.Is(err, context.Canceled) {
		t.Fatalf("Scan cancelled ctx = %v, want context.Canceled", err)
	}

	ghp := syntheticGitHubPAT()
	aws := syntheticAWSKey()
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if idx%2 == 0 {
				redacted, findings, err := sc.Redact(context.Background(), "a="+ghp+" b="+aws)
				if err != nil || len(findings) < 2 || strings.Contains(redacted, ghp) || strings.Contains(redacted, aws) {
					t.Errorf("worker %d unexpected redact: text=%q findings=%+v err=%v", idx, redacted, findings, err)
				}
			} else {
				findings, err := sc.Scan(context.Background(), "Обычный текст без секретов и токенов.")
				if err != nil || len(findings) != 0 {
					t.Errorf("worker %d false positive: findings=%+v err=%v", idx, findings, err)
				}
			}
		}(i)
	}
	wg.Wait()
}
