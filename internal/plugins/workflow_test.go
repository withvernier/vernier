package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"

	"vernier/pkg/pluginapi"
)

type recordedActionCall struct {
	PluginID string
	Params   pluginapi.ActionExecuteParams
}

type fakeActionInvoker struct {
	mu      sync.Mutex
	calls   []recordedActionCall
	handler func(ctx context.Context, pluginID string, params pluginapi.ActionExecuteParams) (pluginapi.ActionExecuteResult, error)
}

func (f *fakeActionInvoker) ExecuteAction(ctx context.Context, pluginID string, params pluginapi.ActionExecuteParams) (pluginapi.ActionExecuteResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, recordedActionCall{PluginID: pluginID, Params: params})
	h := f.handler
	f.mu.Unlock()
	if h != nil {
		return h(ctx, pluginID, params)
	}
	return pluginapi.ActionExecuteResult{
		Status:     pluginapi.ActionStatusExecuted,
		ExternalID: fmt.Sprintf("ext-%s-%s", pluginID, params.ActionID),
		Output:     map[string]any{"ok": true},
	}, nil
}

func (f *fakeActionInvoker) Calls() []recordedActionCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func sha256HexOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func TestActionContractValidation(t *testing.T) {
	defer goleak.VerifyNone(t)

	validParams := pluginapi.ActionExecuteParams{
		ActionID: "jira.add_comment", RiskTier: pluginapi.ActionRiskExternalWrite,
		IdempotencyKey: "wf:sync:s1:ev-1", ApprovalDigest: sha256HexOf("approval-1"),
		Input: map[string]any{"issue_key": "VRN-1274", "tags": []string{"ops"}},
	}
	if err := pluginapi.ValidateActionParams(validParams); err != nil {
		t.Fatalf("ValidateActionParams valid: %v", err)
	}
	badParams := []pluginapi.ActionExecuteParams{
		{ActionID: "", RiskTier: pluginapi.ActionRiskReadOnly, IdempotencyKey: "k1"},
		{ActionID: "a1", RiskTier: "invalid_tier", IdempotencyKey: "k1"},
		{ActionID: "a1", RiskTier: pluginapi.ActionRiskNotify, IdempotencyKey: ""},
		{ActionID: "a1", RiskTier: pluginapi.ActionRiskExternalWrite, IdempotencyKey: "k1", ApprovalDigest: "not-hex"},
		{ActionID: "a1", RiskTier: pluginapi.ActionRiskReadOnly, IdempotencyKey: "k1", Input: map[string]any{"k": "bad\x00val"}},
	}
	for i, bp := range badParams {
		if err := pluginapi.ValidateActionParams(bp); !errors.Is(err, pluginapi.ErrInvalidActionParams) {
			t.Fatalf("badParams[%d] = %v, want ErrInvalidActionParams", i, err)
		}
	}
	for i, vr := range []pluginapi.ActionExecuteResult{
		{Status: pluginapi.ActionStatusExecuted, ExternalID: "ext-1", Output: map[string]any{"summary": "ok"}},
		{Status: pluginapi.ActionStatusUncertain, Error: "network reset after POST"},
		{Status: pluginapi.ActionStatusFailedPreWrite, Error: "400 invalid payload", RetrySafe: true},
	} {
		if err := pluginapi.ValidateActionResult(vr); err != nil {
			t.Fatalf("validResults[%d]: %v", i, err)
		}
	}
	for i, br := range []pluginapi.ActionExecuteResult{
		{Status: "unknown"},
		{Status: pluginapi.ActionStatusExecuted, Error: "should not be set"},
		{Status: pluginapi.ActionStatusExecuted, ExternalID: "bad\nid"},
	} {
		if err := pluginapi.ValidateActionResult(br); !errors.Is(err, pluginapi.ErrInvalidActionResult) {
			t.Fatalf("badResults[%d] = %v, want ErrInvalidActionResult", i, err)
		}
	}
}

func TestParseWorkflowFileStrictAndBounds(t *testing.T) {
	defer goleak.VerifyNone(t)

	validYAML := `
version: 1
workflows:
  - id: jira-research-notify
    name: Research Jira issue and notify Telegram
    enabled: true
    on:
      event: "jira.issue.*"
      source_plugin: "vernier.jira"
    match:
      project_id: "proj-*"
    steps:
      - id: s1
        plugin: vernier.research
        action: search
        risk_tier: read_only
        input_template:
          query: "{{event.summary}}"
      - id: s2
        plugin: vernier.telegram
        action: send_message
        risk_tier: notify
        input_template:
          text: "Found {{steps.s1.external_id}} for {{event.task_key}}"
`
	wf, err := ParseWorkflowFile([]byte(validYAML))
	if err != nil || len(wf.Workflows) != 1 || len(wf.Workflows[0].Steps) != 2 {
		t.Fatalf("ParseWorkflowFile valid = (%+v, %v)", wf, err)
	}

	// LoadWorkflowFile reads regular file and rejects symlink.
	repoDir := t.TempDir()
	wfDir := filepath.Join(repoDir, ".vernier")
	if err := os.MkdirAll(wfDir, 0o700); err != nil {
		t.Fatalf("mkdir .vernier: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wfDir, "workflows.yaml"), []byte(validYAML), 0o600); err != nil {
		t.Fatalf("write workflows.yaml: %v", err)
	}
	if loaded, err := LoadWorkflowFile(repoDir); err != nil || len(loaded.Workflows) != 1 {
		t.Fatalf("LoadWorkflowFile = (%+v, %v)", loaded, err)
	}

	// Reject unknown fields, >8 steps, invalid cron, missing trigger, wrong version, >256 KiB.
	if _, err := ParseWorkflowFile([]byte(validYAML + "    unknown_extra: true\n")); !errors.Is(err, ErrInvalidWorkflowFile) {
		t.Fatalf("unknown field = %v, want ErrInvalidWorkflowFile", err)
	}
	var tooMany strings.Builder
	tooMany.WriteString("version: 1\nworkflows:\n  - id: big\n    enabled: true\n    on:\n      event: \"*\"\n    steps:\n")
	for i := 1; i <= MaxWorkflowSteps+1; i++ {
		fmt.Fprintf(&tooMany, "      - id: s%d\n        plugin: p\n        action: act\n        risk_tier: read_only\n", i)
	}
	if _, err := ParseWorkflowFile([]byte(tooMany.String())); !errors.Is(err, ErrInvalidWorkflowFile) {
		t.Fatalf(">8 steps = %v, want ErrInvalidWorkflowFile", err)
	}
	badCron := "version: 1\nworkflows:\n  - id: bad-cron\n    enabled: true\n    on:\n      schedule_cron: \"61 9 * * 1-5\"\n    steps:\n      - id: s1\n        plugin: p\n        action: run\n        risk_tier: read_only\n"
	if _, err := ParseWorkflowFile([]byte(badCron)); !errors.Is(err, ErrInvalidCronExpr) {
		t.Fatalf("bad cron = %v, want ErrInvalidCronExpr", err)
	}
	noTrig := "version: 1\nworkflows:\n  - id: no-trig\n    enabled: true\n    on: {}\n    steps:\n      - id: s1\n        plugin: p\n        action: run\n        risk_tier: read_only\n"
	if _, err := ParseWorkflowFile([]byte(noTrig)); !errors.Is(err, ErrInvalidWorkflowFile) {
		t.Fatalf("missing trigger = %v, want ErrInvalidWorkflowFile", err)
	}
	if _, err := ParseWorkflowFile([]byte("version: 2\nworkflows: []\n")); !errors.Is(err, ErrInvalidWorkflowFile) {
		t.Fatalf("version 2 = %v, want ErrInvalidWorkflowFile", err)
	}
	if _, err := ParseWorkflowFile(make([]byte, MaxWorkflowFileBytes+1)); !errors.Is(err, ErrInvalidWorkflowFile) {
		t.Fatalf("oversized = %v, want ErrInvalidWorkflowFile", err)
	}
}

func TestCronValidationAndMatching(t *testing.T) {
	defer goleak.VerifyNone(t)

	for _, tc := range []struct {
		expr string
		at   time.Time
		want bool
	}{
		{"0 9 * * 1-5", time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC), true},
		{"0 9 * * 1-5", time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC), false},
		{"0 9 * * 1-5", time.Date(2026, 12, 28, 9, 1, 0, 0, time.UTC), false},
		{"*/15 * * * *", time.Date(2026, 12, 26, 14, 45, 0, 0, time.UTC), true},
		{"*/15 * * * *", time.Date(2026, 12, 26, 14, 46, 0, 0, time.UTC), false},
		{"5,20,35 8-10 1,15 1,12 *", time.Date(2026, 12, 15, 9, 20, 0, 0, time.UTC), true},
		{"5,20,35 8-10 1,15 1,12 *", time.Date(2026, 11, 15, 9, 20, 0, 0, time.UTC), false},
		{"0 0 * * 7", time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC), true},
	} {
		if got, err := MatchesCron(tc.expr, tc.at); err != nil || got != tc.want {
			t.Fatalf("MatchesCron(%q, %v) = (%v, %v), want (%v, nil)", tc.expr, tc.at, got, err, tc.want)
		}
	}
	for _, expr := range []string{"", "* * * *", "* * * * * *", "60 * * * *", "* 24 * * *", "* * 0 * *", "* * * 13 *", "*/0 * * * *", "5-2 * * * *", "1,,2 * * * *", "abc * * * *"} {
		if err := ValidateCronExpr(expr); !errors.Is(err, ErrInvalidCronExpr) {
			t.Fatalf("ValidateCronExpr(%q) = %v, want ErrInvalidCronExpr", expr, err)
		}
	}
}

func TestCronAndGlobEdgeCases(t *testing.T) {
	defer goleak.VerifyNone(t)

	for _, tc := range []struct {
		expr string
		at   time.Time
		want bool
	}{
		{"0 9 * * MON-FRI", time.Date(2026, 12, 28, 9, 0, 45, 0, time.UTC), true},
		{"0 9 * * MON-FRI", time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC), false},
		{"0 9 15 * 1", time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC), true},
		{"0 9 15 * 1", time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC), true},
		{"0 9 15 * 1", time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC), false},
	} {
		if got, err := MatchesCron(tc.expr, tc.at); err != nil || got != tc.want {
			t.Fatalf("MatchesCron(%q, %v) = (%v, %v), want (%v, nil)", tc.expr, tc.at, got, err, tc.want)
		}
	}
	for _, expr := range []string{"0\n9 * * *", "* * * * 8", "@daily"} {
		if err := ValidateCronExpr(expr); !errors.Is(err, ErrInvalidCronExpr) {
			t.Fatalf("ValidateCronExpr(%q) = %v, want ErrInvalidCronExpr", expr, err)
		}
	}
	for _, tc := range []struct {
		pattern, s string
		want       bool
	}{
		{"jira.issue.{created,updated}", "jira.issue.updated", true},
		{"jira.issue.{created,updated}", "jira.issue.deleted", false},
		{"repo/**/workflows.yaml", "repo/a/b/workflows.yaml", true},
		{"proj-?", "proj-1", true},
		{"[unclosed", "abc", false},
	} {
		if got := matchGlob(tc.pattern, tc.s); got != tc.want {
			t.Fatalf("matchGlob(%q, %q) = %v, want %v", tc.pattern, tc.s, got, tc.want)
		}
	}
}

func TestWorkflowEnginePrivateHardDropAndMultiStepChaining(t *testing.T) {
	defer goleak.VerifyNone(t)

	wf, err := ParseWorkflowFile([]byte(`
version: 1
workflows:
  - id: jira-to-telegram
    name: Research Jira issue and send Telegram summary
    enabled: true
    on:
      event: "jira.issue.*"
      source_plugin: "vernier.jira"
    match:
      project_id: "proj-*"
    steps:
      - id: s1
        plugin: vernier.research
        action: research.lookup
        risk_tier: read_only
        input_template:
          query: "{{event.summary}}"
          literal_code: "{{printf \"%s\" .}}"
      - id: s2
        plugin: vernier.telegram
        action: telegram.notify
        risk_tier: notify
        input_template:
          message: "Task {{event.task_key}} -> {{steps.s1.external_id}} ({{steps.s1.paper_title}})"
`))
	if err != nil {
		t.Fatalf("ParseWorkflowFile: %v", err)
	}
	inv := &fakeActionInvoker{
		handler: func(_ context.Context, pluginID string, _ pluginapi.ActionExecuteParams) (pluginapi.ActionExecuteResult, error) {
			if pluginID == "vernier.research" {
				return pluginapi.ActionExecuteResult{
					Status: pluginapi.ActionStatusExecuted, ExternalID: "arxiv-2601.0001",
					Output: map[string]any{"paper_title": "Formal IFC"},
				}, nil
			}
			return pluginapi.ActionExecuteResult{Status: pluginapi.ActionStatusExecuted, ExternalID: "tg-msg-77"}, nil
		},
	}
	eng, err := NewWorkflowEngine(inv, wf)
	if err != nil {
		t.Fatalf("NewWorkflowEngine: %v", err)
	}

	// 2D IFC Hard Drop: private event executes 0 steps.
	privEv := WorkflowEvent{
		EventID: "ev-priv-1", Type: "jira.issue.created", SourcePlugin: "vernier.jira",
		ProjectID: "proj-core", TaskKey: "VRN-1274", Summary: "Confidential incident", Confidentiality: "private",
	}
	if privRuns, err := eng.EvaluateEvent(context.Background(), privEv, nil); err != nil || len(privRuns) != 0 || len(inv.Calls()) != 0 {
		t.Fatalf("private event must hard-drop: runs=%+v calls=%+v err=%v", privRuns, inv.Calls(), err)
	}

	// Public event executes full jira -> research -> telegram chain.
	pubEv := WorkflowEvent{
		EventID: "ev-100", Type: "jira.issue.created", SourcePlugin: "vernier.jira",
		ProjectID: "proj-core", TaskKey: "VRN-1274", Summary: "Information Flow Control", Confidentiality: "public",
	}
	runs, err := eng.EvaluateEvent(context.Background(), pubEv, nil)
	if err != nil || len(runs) != 1 || runs[0].Status != WorkflowRunCompleted || len(runs[0].Steps) != 2 {
		t.Fatalf("public chain runs = (%+v, %v)", runs, err)
	}
	calls := inv.Calls()
	if len(calls) != 2 || calls[0].Params.IdempotencyKey != "wf:jira-to-telegram:s1:ev-100" ||
		calls[0].Params.Input["literal_code"] != `{{printf "%s" .}}` ||
		calls[1].Params.IdempotencyKey != "wf:jira-to-telegram:s2:ev-100" ||
		calls[1].Params.Input["message"] != "Task VRN-1274 -> arxiv-2601.0001 (Formal IFC)" {
		t.Fatalf("unexpected chain calls: %+v", calls)
	}
}

func TestWorkflowEngineApprovalGateAndSecrets(t *testing.T) {
	defer goleak.VerifyNone(t)
	tok := testSyntheticGitHubPAT()

	wf, err := ParseWorkflowFile([]byte(`
version: 1
workflows:
  - id: approve-write
    enabled: true
    on:
      event: "gate.approved"
    steps:
      - id: publish
        plugin: vernier.jira
        action: comment.publish
        risk_tier: external_write
        input_template:
          body: "{{event.summary}}"
      - id: follow
        plugin: vernier.telegram
        action: notify
        risk_tier: notify
        input_template:
          text: "Published {{steps.publish.external_id}}"
`))
	if err != nil {
		t.Fatalf("ParseWorkflowFile: %v", err)
	}
	inv := &fakeActionInvoker{
		handler: func(_ context.Context, _ string, _ pluginapi.ActionExecuteParams) (pluginapi.ActionExecuteResult, error) {
			return pluginapi.ActionExecuteResult{Status: pluginapi.ActionStatusExecuted, ExternalID: "jira-cmt-9"}, nil
		},
	}
	eng, err := NewWorkflowEngine(inv, wf)
	if err != nil {
		t.Fatalf("NewWorkflowEngine: %v", err)
	}
	ev := WorkflowEvent{EventID: "ev-55", Type: "gate.approved", Summary: "All checks green"}

	// Missing or invalid approval -> awaiting_approval fail-closed (0 plugin calls).
	runs, err := eng.EvaluateEvent(context.Background(), ev, nil)
	if err != nil || len(runs) != 1 || runs[0].Status != WorkflowRunAwaitingApproval ||
		runs[0].Steps[0].Status != StepStatusAwaitingApproval || len(inv.Calls()) != 0 {
		t.Fatalf("missing approval = (%+v, %v, calls=%d)", runs, err, len(inv.Calls()))
	}
	runs, err = eng.EvaluateEvent(context.Background(), ev, map[string]string{"approve-write:publish": "short-hex"})
	if err != nil || runs[0].Status != WorkflowRunAwaitingApproval || len(inv.Calls()) != 0 {
		t.Fatalf("invalid approval = (%+v, %v, calls=%d)", runs, err, len(inv.Calls()))
	}

	// Valid 64-hex approval digest -> executes publish + follow.
	digest := sha256HexOf("operator-approval-vrn-1274")
	runs, err = eng.EvaluateEvent(context.Background(), ev, map[string]string{"approve-write:publish": digest})
	if err != nil || runs[0].Status != WorkflowRunCompleted || len(runs[0].Steps) != 2 ||
		len(inv.Calls()) != 2 || inv.Calls()[0].Params.ApprovalDigest != digest {
		t.Fatalf("approved write = (%+v, %v, calls=%+v)", runs, err, inv.Calls())
	}

	// Secret in rendered input -> blocked fail-closed without invoking plugin.
	callsBefore := len(inv.Calls())
	secretEv := WorkflowEvent{EventID: "ev-56", Type: "gate.approved", Summary: "leak token=" + tok}
	runs, err = eng.EvaluateEvent(context.Background(), secretEv, map[string]string{"approve-write:publish": digest})
	if err != nil || runs[0].Status != WorkflowRunBlockedSecret || runs[0].Steps[0].Status != StepStatusBlockedSecret ||
		len(inv.Calls()) != callsBefore || strings.Contains(runs[0].Steps[0].Error, tok) {
		t.Fatalf("secret block = (%+v, %v)", runs, err)
	}
}

func TestWorkflowEngineUncertainContinueAndCron(t *testing.T) {
	defer goleak.VerifyNone(t)

	wf, err := ParseWorkflowFile([]byte(`
version: 1
workflows:
  - id: stop-on-uncertain
    enabled: true
    on:
      event: "write.strict"
    steps:
      - id: publish
        plugin: vernier.jira
        action: comment.publish
        risk_tier: external_write
        require_approval: false
      - id: follow
        plugin: vernier.telegram
        action: notify
        risk_tier: notify
  - id: continue-on-err
    enabled: true
    on:
      event: "best.effort"
    steps:
      - id: flaky
        plugin: vernier.jira
        action: comment.publish
        risk_tier: external_write
        require_approval: false
        continue_on_error: true
      - id: after
        plugin: vernier.telegram
        action: notify
        risk_tier: notify
  - id: morning-digest
    enabled: true
    on:
      schedule_cron: "0 9 * * 1-5"
    steps:
      - id: digest
        plugin: vernier.telegram
        action: send_digest
        risk_tier: notify
        input_template:
          slot: "{{event.event_id}}"
`))
	if err != nil {
		t.Fatalf("ParseWorkflowFile: %v", err)
	}
	inv := &fakeActionInvoker{
		handler: func(_ context.Context, _ string, params pluginapi.ActionExecuteParams) (pluginapi.ActionExecuteResult, error) {
			if params.ActionID == "comment.publish" {
				return pluginapi.ActionExecuteResult{Status: pluginapi.ActionStatusUncertain, Error: "upstream timeout"}, nil
			}
			return pluginapi.ActionExecuteResult{Status: pluginapi.ActionStatusExecuted, ExternalID: "tg-1"}, nil
		},
	}
	eng, err := NewWorkflowEngine(inv, wf)
	if err != nil {
		t.Fatalf("NewWorkflowEngine: %v", err)
	}

	// Uncertain stops chain honestly without invoking follow-up step.
	runs, err := eng.EvaluateEvent(context.Background(), WorkflowEvent{EventID: "ev-55", Type: "write.strict"}, nil)
	if err != nil || len(runs) != 1 || runs[0].Status != WorkflowRunUncertain || len(runs[0].Steps) != 1 ||
		runs[0].Steps[0].Status != StepStatusUncertain || len(inv.Calls()) != 1 {
		t.Fatalf("uncertain chain = (%+v, %v, calls=%d)", runs, err, len(inv.Calls()))
	}

	// ContinueOnError proceeds after uncertain step.
	contRuns, err := eng.EvaluateEvent(context.Background(), WorkflowEvent{EventID: "ev-57", Type: "best.effort"}, nil)
	if err != nil || len(contRuns) != 1 || len(contRuns[0].Steps) != 2 ||
		contRuns[0].Steps[0].Status != StepStatusUncertain || contRuns[0].Steps[1].Status != StepStatusExecuted {
		t.Fatalf("continue_on_error = (%+v, %v)", contRuns, err)
	}

	// Cron-triggered schedule evaluation.
	if schedMiss, err := eng.EvaluateSchedule(context.Background(), time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC), nil); err != nil || len(schedMiss) != 0 {
		t.Fatalf("Saturday schedule = (%+v, %v), want 0", schedMiss, err)
	}
	schedHit, err := eng.EvaluateSchedule(context.Background(), time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC), nil)
	if err != nil || len(schedHit) != 1 || schedHit[0].Status != WorkflowRunCompleted ||
		schedHit[0].Steps[0].IdempotencyKey != "wf:morning-digest:digest:cron-20261228T0900Z" {
		t.Fatalf("Monday schedule = (%+v, %v)", schedHit, err)
	}
}

func TestWorkflowEngineLiveRegistryActionExecuteRoundTrip(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	root := t.TempDir()
	pluginDir := filepath.Join(root, "plugins", "action")
	if err := os.MkdirAll(pluginDir, 0o700); err != nil {
		t.Fatalf("mkdir pluginDir: %v", err)
	}
	manifest := testActionPluginManifest()
	mRaw, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(pluginDir, "manifest.json"), mRaw, 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	binPath := filepath.Join(pluginDir, "vrn-plugin-action")
	copyTestBinary(t, os.Args[0], binPath)

	reg, err := NewRegistry(RegistryOptions{
		Discover: DiscoverOptions{PluginsDir: filepath.Join(root, "plugins"), DisableSystemDir: true, DisableUserDir: true},
		PinStore: NewPinStore(filepath.Join(root, "pins.json")), ProjectID: "proj-wf",
		DefaultPoolMode: PoolModePooled, IdleTTL: 5 * time.Second, ShutdownGrace: 300 * time.Millisecond,
		ExtraArgsForPlugin: func(DiscoveredPlugin) []string {
			return []string{"-test.run=^TestWorkflowActionHelperProcess$", "--", "--vrn-action-helper"}
		},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	defer func() { _ = reg.Shutdown(ctx) }()

	binSum, _ := ComputeFileSHA256(binPath)
	schemaSum, _ := ComputeToolSchemaSHA256(manifest)
	if err := reg.Trust(manifest.ID, TrustPin{PluginID: manifest.ID, Version: manifest.Version, BinarySHA256: binSum, ToolSchemaSHA256: schemaSum}); err != nil {
		t.Fatalf("Trust: %v", err)
	}
	if err := reg.Enable(manifest.ID); err != nil {
		t.Fatalf("Enable: %v", err)
	}

	wf, err := ParseWorkflowFile([]byte(`
version: 1
workflows:
  - id: live-chain
    enabled: true
    on:
      event: "task.ready"
    steps:
      - id: s1
        plugin: vernier.action.test
        action: echo.run
        risk_tier: read_only
        input_template:
          task: "{{event.task_key}}"
      - id: s2
        plugin: vernier.action.test
        action: notify.send
        risk_tier: notify
        input_template:
          ref: "{{steps.s1.external_id}}"
`))
	if err != nil {
		t.Fatalf("ParseWorkflowFile: %v", err)
	}
	eng, err := NewWorkflowEngine(reg, wf)
	if err != nil {
		t.Fatalf("NewWorkflowEngine: %v", err)
	}
	runs, err := eng.EvaluateEvent(ctx, WorkflowEvent{
		EventID: "live-1", Type: "task.ready", TaskKey: "VRN-1274", Confidentiality: "public",
	}, nil)
	if err != nil || len(runs) != 1 || runs[0].Status != WorkflowRunCompleted || len(runs[0].Steps) != 2 {
		t.Fatalf("live EvaluateEvent = (%+v, %v)", runs, err)
	}
	if runs[0].Steps[0].ExternalID != "live-VRN-1274" || runs[0].Steps[1].Output["received_ref"] != "live-VRN-1274" {
		t.Fatalf("unexpected live step results: %+v", runs[0].Steps)
	}
}

func testActionPluginManifest() pluginapi.Manifest {
	return pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersionV1, ID: "vernier.action.test",
		Name: "Action Execute Test Plugin", Version: "1.0.0",
		Capabilities: []pluginapi.Capability{pluginapi.CapabilityActionExecute},
	}
}

// TestWorkflowActionHelperProcess serves an out-of-process action.execute pluginapi.Server
// when invoked with --vrn-action-helper. During normal `go test` runs it returns immediately.
func TestWorkflowActionHelperProcess(t *testing.T) {
	if !slices.Contains(os.Args, "--vrn-action-helper") {
		if len(os.Args) == 0 || os.Args[0] == "" {
			t.Fatal("expected non-empty test binary path")
		}
		return
	}
	defer os.Exit(0)

	srv, err := pluginapi.NewServer(testActionPluginManifest())
	if err != nil {
		os.Exit(2)
	}
	_ = srv.Handle(pluginapi.MethodActionExecute, func(_ context.Context, raw json.RawMessage) (any, error) {
		params, err := pluginapi.ParseActionExecuteParams(raw)
		if err != nil {
			return nil, err
		}
		switch params.ActionID {
		case "echo.run":
			task, _ := params.Input["task"].(string)
			return pluginapi.ActionExecuteResult{
				Status: pluginapi.ActionStatusExecuted, ExternalID: "live-" + task + "\u202E",
				Output: map[string]any{"echo": task},
			}, nil
		case "notify.send":
			ref, _ := params.Input["ref"].(string)
			return pluginapi.ActionExecuteResult{
				Status: pluginapi.ActionStatusExecuted, ExternalID: "notified-" + ref,
				Output: map[string]any{"received_ref": ref},
			}, nil
		default:
			return pluginapi.ActionExecuteResult{Status: pluginapi.ActionStatusFailedPreWrite, Error: "unknown action"}, nil
		}
	})
	_ = pluginapi.ServeStdio(context.Background(), srv)
}
