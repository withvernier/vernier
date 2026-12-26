package pluginapi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
)

const (
	testTreeSHA1 = "0123456789abcdef0123456789abcdef01234567"
	testBaseSHA1 = "fedcba9876543210fedcba9876543210fedcba98"
	testTreeSHA2 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

func TestSensorCheckParamsValidationAndStrictJSON(t *testing.T) {
	snapDir := filepath.Join(t.TempDir(), "snap")

	validCases := []SensorCheckParams{
		{Mode: SensorModeFull, TreeSHA: testTreeSHA1, SnapshotDir: snapDir},
		{Mode: SensorModeFull, TreeSHA: testTreeSHA2, BaseSHA: testBaseSHA1, SnapshotDir: snapDir, ChangedFiles: []string{"internal/plugins/sensor.go"}},
		{Mode: SensorModeDiff, TreeSHA: testTreeSHA1, BaseSHA: testBaseSHA1, SnapshotDir: snapDir, ChangedFiles: []string{"pkg/pluginapi/sensor.go", "docs/readme.md"}},
	}
	for i, p := range validCases {
		if err := p.Validate(); err != nil {
			t.Fatalf("valid case[%d] failed: %v", i, err)
		}
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatalf("marshal[%d]: %v", i, err)
		}
		parsed, err := ParseSensorCheckParams(raw)
		if err != nil || parsed.TreeSHA != p.TreeSHA || parsed.Mode != p.Mode {
			t.Fatalf("ParseSensorCheckParams[%d] = (%+v, %v)", i, parsed, err)
		}
	}

	// Reject unknown JSON fields and trailing payloads.
	rawValid, _ := json.Marshal(validCases[2])
	withExtra := strings.Replace(string(rawValid), `"mode":"diff"`, `"mode":"diff","extra":1`, 1)
	if _, err := ParseSensorCheckParams([]byte(withExtra)); !errors.Is(err, ErrInvalidSensorParams) {
		t.Fatalf("unknown field = %v, want ErrInvalidSensorParams", err)
	}
	if _, err := ParseSensorCheckParams(append(rawValid, []byte(" {}")...)); !errors.Is(err, ErrInvalidSensorParams) {
		t.Fatalf("trailing json = %v, want ErrInvalidSensorParams", err)
	}

	badCases := []struct {
		name string
		p    SensorCheckParams
	}{
		{"empty mode", SensorCheckParams{TreeSHA: testTreeSHA1, SnapshotDir: snapDir}},
		{"unknown mode", SensorCheckParams{Mode: "incremental", TreeSHA: testTreeSHA1, SnapshotDir: snapDir}},
		{"short tree_sha", SensorCheckParams{Mode: SensorModeFull, TreeSHA: "abc123", SnapshotDir: snapDir}},
		{"uppercase tree_sha", SensorCheckParams{Mode: SensorModeFull, TreeSHA: strings.ToUpper(testTreeSHA1), SnapshotDir: snapDir}},
		{"diff missing base_sha", SensorCheckParams{Mode: SensorModeDiff, TreeSHA: testTreeSHA1, SnapshotDir: snapDir}},
		{"full bad base_sha", SensorCheckParams{Mode: SensorModeFull, TreeSHA: testTreeSHA1, BaseSHA: "not-a-sha", SnapshotDir: snapDir}},
		{"relative snapshot_dir", SensorCheckParams{Mode: SensorModeFull, TreeSHA: testTreeSHA1, SnapshotDir: "rel/snap"}},
		{"unclean snapshot_dir", SensorCheckParams{Mode: SensorModeFull, TreeSHA: testTreeSHA1, SnapshotDir: snapDir + "/../snap"}},
		{"nul snapshot_dir", SensorCheckParams{Mode: SensorModeFull, TreeSHA: testTreeSHA1, SnapshotDir: snapDir + "\x00"}},
		{"traversal changed_files", SensorCheckParams{Mode: SensorModeDiff, TreeSHA: testTreeSHA1, BaseSHA: testBaseSHA1, SnapshotDir: snapDir, ChangedFiles: []string{"../etc/passwd"}}},
		{"abs changed_files", SensorCheckParams{Mode: SensorModeDiff, TreeSHA: testTreeSHA1, BaseSHA: testBaseSHA1, SnapshotDir: snapDir, ChangedFiles: []string{"/etc/passwd"}}},
	}
	for _, tc := range badCases {
		if err := tc.p.Validate(); !errors.Is(err, ErrInvalidSensorParams) {
			t.Fatalf("%s: got %v, want ErrInvalidSensorParams", tc.name, err)
		}
	}
}

func TestSensorDiagnosticPathTraversalAndValidation(t *testing.T) {
	valid := SensorDiagnostic{
		Path:      "internal/plugins/sensor.go",
		Line:      10,
		EndLine:   12,
		Column:    4,
		EndColumn: 2, // Allowed because EndLine > Line.
		Severity:  SensorSeverityError,
		RuleID:    "sec.sql/no-drop-column:v1",
		Message:   "destructive migration detected",
		Snippet:   "ALTER TABLE tasks DROP COLUMN status;",
		DocsURL:   "https://docs.example.com/rules/no-drop-column",
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid diagnostic failed: %v", err)
	}

	traversalPaths := []string{
		"",
		".",
		"..",
		"../secret.txt",
		"a/../../etc/passwd",
		"a/../b.go",
		"./main.go",
		"a/./b.go",
		"/etc/passwd",
		"dir/",
		"dir//file.go",
		`dir\file.go`,
		"C:file.go",
		"C:/file.go",
		"dir/file\x00.go",
		"dir/file\n.go",
		"dir/file\u202E.go",
		"dir/file\u200B.go",
		strings.Repeat("a", MaxSensorPathBytes+1),
	}
	for _, p := range traversalPaths {
		if err := ValidateSensorPath(p); !errors.Is(err, ErrInvalidSensorDiagnostic) {
			t.Fatalf("ValidateSensorPath(%q) = %v, want ErrInvalidSensorDiagnostic", p, err)
		}
	}

	badDiags := []struct {
		name   string
		mutate func(*SensorDiagnostic)
	}{
		{"negative line", func(d *SensorDiagnostic) { d.Line = -1 }},
		{"end_line without line", func(d *SensorDiagnostic) { d.Line, d.EndLine, d.Column, d.EndColumn = 0, 5, 0, 0 }},
		{"end_line < line", func(d *SensorDiagnostic) { d.Line, d.EndLine = 10, 9 }},
		{"column without line", func(d *SensorDiagnostic) { d.Line, d.EndLine, d.Column, d.EndColumn = 0, 0, 3, 0 }},
		{"end_column without column", func(d *SensorDiagnostic) { d.Column, d.EndColumn = 0, 5 }},
		{"end_column < column same line", func(d *SensorDiagnostic) { d.Line, d.EndLine, d.Column, d.EndColumn = 10, 10, 8, 4 }},
		{"bad severity", func(d *SensorDiagnostic) { d.Severity = "critical" }},
		{"empty rule_id", func(d *SensorDiagnostic) { d.RuleID = "" }},
		{"rule_id with space", func(d *SensorDiagnostic) { d.RuleID = "bad rule" }},
		{"empty message", func(d *SensorDiagnostic) { d.Message = "   " }},
		{"nul message", func(d *SensorDiagnostic) { d.Message = "bad\x00msg" }},
		{"oversized message", func(d *SensorDiagnostic) { d.Message = strings.Repeat("x", MaxSensorDiagnosticMessageBytes+1) }},
		{"oversized snippet", func(d *SensorDiagnostic) { d.Snippet = strings.Repeat("y", MaxSensorDiagnosticMessageBytes+1) }},
		{"javascript docs_url", func(d *SensorDiagnostic) { d.DocsURL = "javascript:alert(1)" }},
		{"creds in docs_url", func(d *SensorDiagnostic) { d.DocsURL = "https://user:pass@example.com/r" }},
	}
	for _, tc := range badDiags {
		d := valid
		tc.mutate(&d)
		if err := d.Validate(); !errors.Is(err, ErrInvalidSensorDiagnostic) {
			t.Fatalf("%s: got %v, want ErrInvalidSensorDiagnostic", tc.name, err)
		}
	}
}

func TestSensorCheckResultValidationAnd500Limit(t *testing.T) {
	makeDiags := func(n int, sev SensorSeverity) []SensorDiagnostic {
		out := make([]SensorDiagnostic, n)
		for i := range n {
			out[i] = SensorDiagnostic{
				Path:     fmt.Sprintf("pkg/file_%03d.go", i),
				Line:     i + 1,
				Severity: sev,
				RuleID:   "rule.limit",
				Message:  "finding",
			}
		}
		return out
	}

	// Exactly 500 diagnostics is allowed (with or without truncation metadata).
	exact500 := SensorCheckResult{
		Passed:      false,
		Summary:     "500 findings",
		Diagnostics: makeDiags(MaxSensorDiagnostics, SensorSeverityError),
		Truncated:   true,
		TotalCount:  MaxSensorDiagnostics + 25,
		DurationMS:  12,
	}
	if err := exact500.Validate(); err != nil {
		t.Fatalf("500 diagnostics failed validation: %v", err)
	}
	raw, err := json.Marshal(exact500)
	if err != nil {
		t.Fatalf("marshal exact500: %v", err)
	}
	if _, err := ParseSensorCheckResult(raw); err != nil {
		t.Fatalf("ParseSensorCheckResult exact500: %v", err)
	}

	// Passed=true with warning/info diagnostics is valid.
	passWarn := SensorCheckResult{
		Passed:      true,
		Summary:     "warnings only",
		Diagnostics: makeDiags(2, SensorSeverityWarning),
		TotalCount:  2,
	}
	if err := passWarn.Validate(); err != nil {
		t.Fatalf("passed=true with warnings failed: %v", err)
	}

	// 501 diagnostics must be rejected.
	over500 := SensorCheckResult{
		Passed:      false,
		Diagnostics: makeDiags(MaxSensorDiagnostics+1, SensorSeverityWarning),
	}
	if err := over500.Validate(); !errors.Is(err, ErrInvalidSensorResult) {
		t.Fatalf("501 diagnostics = %v, want ErrInvalidSensorResult", err)
	}

	// Fail-closed: passed=true with error diagnostic must be rejected.
	contradictory := SensorCheckResult{
		Passed:      true,
		Diagnostics: makeDiags(1, SensorSeverityError),
	}
	if err := contradictory.Validate(); !errors.Is(err, ErrInvalidSensorResult) {
		t.Fatalf("passed=true with error diag = %v, want ErrInvalidSensorResult", err)
	}

	// Path traversal nested in diagnostics must be rejected.
	traversalRes := SensorCheckResult{
		Passed: false,
		Diagnostics: []SensorDiagnostic{{
			Path: "../outside.go", Severity: SensorSeverityError, RuleID: "r1", Message: "bad",
		}},
	}
	if err := traversalRes.Validate(); !errors.Is(err, ErrInvalidSensorResult) || !errors.Is(err, ErrInvalidSensorDiagnostic) {
		t.Fatalf("traversal result = %v, want ErrInvalidSensorResult+ErrInvalidSensorDiagnostic", err)
	}

	// Inconsistent truncation / total_count / negative duration / unknown JSON field.
	badResults := []SensorCheckResult{
		{Passed: true, DurationMS: -1},
		{Passed: true, TotalCount: -1},
		{Passed: true, Diagnostics: makeDiags(2, SensorSeverityInfo), TotalCount: 1},
		{Passed: true, Diagnostics: makeDiags(2, SensorSeverityInfo), Truncated: true, TotalCount: 2},
		{Passed: true, Diagnostics: makeDiags(2, SensorSeverityInfo), Truncated: false, TotalCount: 5},
		{Passed: true, Summary: strings.Repeat("s", MaxSensorSummaryBytes+1)},
	}
	for i, res := range badResults {
		if err := res.Validate(); !errors.Is(err, ErrInvalidSensorResult) {
			t.Fatalf("badResults[%d] = %v, want ErrInvalidSensorResult", i, err)
		}
	}
	if _, err := ParseSensorCheckResult([]byte(`{"passed":true,"unexpected":1}`)); !errors.Is(err, ErrInvalidSensorResult) {
		t.Fatalf("unknown field result = %v, want ErrInvalidSensorResult", err)
	}
}

func TestSensorCapabilityManifestAndServerRoundTrip(t *testing.T) {
	if err := ValidateCapability(CapabilitySensorV1); err != nil {
		t.Fatalf("ValidateCapability(sensor.v1): %v", err)
	}
	if err := ValidateSensorEnforcement(SensorEnforcementBlocking); err != nil {
		t.Fatalf("ValidateSensorEnforcement(blocking): %v", err)
	}
	if err := ValidateSensorEnforcement(SensorEnforcementAdvisory); err != nil {
		t.Fatalf("ValidateSensorEnforcement(advisory): %v", err)
	}
	if err := ValidateSensorEnforcement("warn_only"); !errors.Is(err, ErrInvalidSensorParams) {
		t.Fatalf("bad enforcement = %v, want ErrInvalidSensorParams", err)
	}

	manifest := Manifest{
		ManifestVersion: ManifestVersionV1,
		ID:              "vrn-plugin-sensor-demo",
		Name:            "Demo Sensor",
		Version:         "1.0.0",
		Capabilities:    []Capability{CapabilitySensorV1},
	}
	srv, err := NewServer(manifest)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if err := srv.Handle(MethodSensorCheck, func(_ context.Context, raw json.RawMessage) (any, error) {
		params, err := ParseSensorCheckParams(raw)
		if err != nil {
			return nil, err
		}
		return SensorCheckResult{
			Passed:  true,
			Summary: "checked " + params.TreeSHA[:8],
		}, nil
	}); err != nil {
		t.Fatalf("Handle(sensor/check): %v", err)
	}

	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- srv.Serve(context.Background(), c2sR, s2cW)
		_ = s2cW.Close()
	}()

	reader := bufio.NewReader(s2cR)
	send := func(id int, method string, params any) Response {
		t.Helper()
		rawP, _ := json.Marshal(params)
		if err := WriteFrame(c2sW, Request{
			JSONRPC: JSONRPCVersion,
			ID:      json.RawMessage(fmt.Sprintf("%d", id)),
			Method:  method,
			Params:  rawP,
		}, DefaultMaxFrameBytes); err != nil {
			t.Fatalf("WriteFrame(%s): %v", method, err)
		}
		line, err := ReadFrame(reader, DefaultMaxFrameBytes)
		if err != nil {
			t.Fatalf("ReadFrame(%s): %v", method, err)
		}
		var resp Response
		if err := json.Unmarshal(line, &resp); err != nil {
			t.Fatalf("Unmarshal(%s): %v", method, err)
		}
		return resp
	}

	initResp := send(1, MethodInitialize, InitializeParams{ProtocolVersion: ProtocolVersion, PluginID: manifest.ID})
	if initResp.Error != nil {
		t.Fatalf("initialize error: %+v", initResp.Error)
	}

	snapDir := t.TempDir()
	checkResp := send(2, MethodSensorCheck, SensorCheckParams{
		Mode: SensorModeDiff, TreeSHA: testTreeSHA1, BaseSHA: testBaseSHA1, SnapshotDir: snapDir,
	})
	if checkResp.Error != nil {
		t.Fatalf("sensor/check error: %+v", checkResp.Error)
	}
	got, err := ParseSensorCheckResult(checkResp.Result)
	if err != nil || !got.Passed || got.Summary != "checked 01234567" {
		t.Fatalf("sensor/check result = (%+v, %v)", got, err)
	}

	_ = send(3, MethodShutdown, nil)
	_ = c2sW.Close()
	if err := <-done; err != nil {
		t.Fatalf("Serve error: %v", err)
	}
}
