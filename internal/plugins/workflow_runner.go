package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"vernier/internal/security"
	"vernier/pkg/pluginapi"
)

// StepExecutionStatus classifies the outcome of a single workflow step.
type StepExecutionStatus string

const (
	StepStatusExecuted         StepExecutionStatus = "executed"
	StepStatusAwaitingApproval StepExecutionStatus = "awaiting_approval"
	StepStatusBlockedSecret    StepExecutionStatus = "blocked_secret"
	StepStatusUncertain        StepExecutionStatus = "uncertain"
	StepStatusFailed           StepExecutionStatus = "failed"
)

// WorkflowRunStatus classifies the overall outcome of executing a workflow rule.
type WorkflowRunStatus string

const (
	WorkflowRunCompleted        WorkflowRunStatus = "completed"
	WorkflowRunAwaitingApproval WorkflowRunStatus = "awaiting_approval"
	WorkflowRunBlockedSecret    WorkflowRunStatus = "blocked_secret"
	WorkflowRunUncertain        WorkflowRunStatus = "uncertain"
	WorkflowRunFailed           WorkflowRunStatus = "failed"
)

// WorkflowEvent represents an internal or plugin-originated event evaluated against workflows.
type WorkflowEvent struct {
	EventID         string            `json:"event_id"`
	Type            string            `json:"type"`
	SourcePlugin    string            `json:"source_plugin,omitempty"`
	ProjectID       string            `json:"project_id,omitempty"`
	TaskKey         string            `json:"task_key,omitempty"`
	Part            string            `json:"part,omitempty"`
	GateLevel       string            `json:"gate_level,omitempty"`
	Summary         string            `json:"summary,omitempty"`
	DeepLinkURI     string            `json:"deep_link_uri,omitempty"`
	Confidentiality string            `json:"confidentiality,omitempty"`
	Attributes      map[string]string `json:"attributes,omitempty"`
}

// WorkflowStepResult records the execution result for one step in a workflow chain.
type WorkflowStepResult struct {
	StepID         string              `json:"step_id"`
	Plugin         string              `json:"plugin"`
	Action         string              `json:"action"`
	RiskTier       string              `json:"risk_tier"`
	IdempotencyKey string              `json:"idempotency_key"`
	Status         StepExecutionStatus `json:"status"`
	ExternalID     string              `json:"external_id,omitempty"`
	Output         map[string]any      `json:"output,omitempty"`
	RetrySafe      bool                `json:"retry_safe,omitempty"`
	Error          string              `json:"error,omitempty"`
}

// WorkflowRunResult records the outcome of running one matched WorkflowRule.
type WorkflowRunResult struct {
	WorkflowID   string               `json:"workflow_id"`
	WorkflowName string               `json:"workflow_name,omitempty"`
	EventID      string               `json:"event_id"`
	Status       WorkflowRunStatus    `json:"status"`
	Steps        []WorkflowStepResult `json:"steps"`
}

// ActionInvoker dispatches validated action/execute calls to a named plugin (*Registry implements it).
type ActionInvoker interface {
	ExecuteAction(ctx context.Context, pluginID string, params pluginapi.ActionExecuteParams) (pluginapi.ActionExecuteResult, error)
}

// ExecuteAction validates params, blocks outbound secrets, verifies action.execute capability,
// invokes action/execute over IPC, validates the result, and sanitizes untrusted egress text.
func (r *Registry) ExecuteAction(ctx context.Context, pluginID string, params pluginapi.ActionExecuteParams) (pluginapi.ActionExecuteResult, error) {
	if err := pluginapi.ValidateActionParams(params); err != nil {
		return pluginapi.ActionExecuteResult{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := checkWorkflowValueNoSecrets(ctx, params.Input); err != nil {
		return pluginapi.ActionExecuteResult{}, err
	}
	id := strings.TrimSpace(pluginID)
	r.mu.Lock()
	entry, capErr := r.entryLocked(id)
	if capErr == nil && (entry.discovered.Manifest == nil || !slices.Contains(entry.discovered.Manifest.Capabilities, pluginapi.CapabilityActionExecute)) {
		capErr = fmt.Errorf("%w: plugin %s does not declare %s", ErrCapabilityUnavailable, id, pluginapi.CapabilityActionExecute)
	}
	r.mu.Unlock()
	if capErr != nil {
		return pluginapi.ActionExecuteResult{}, capErr
	}

	var res pluginapi.ActionExecuteResult
	err := r.withPluginWorker(ctx, id, func(callCtx context.Context, w *managedWorker) error {
		return w.client.Call(callCtx, pluginapi.MethodActionExecute, params, &res)
	})
	if err != nil {
		return pluginapi.ActionExecuteResult{}, err
	}
	if err := pluginapi.ValidateActionResult(res); err != nil {
		return pluginapi.ActionExecuteResult{}, err
	}
	sanitizeActionResult(&res)
	return res, nil
}

// WorkflowEngine evaluates declarative workflows against events and cron schedules,
// enforcing 2D IFC private hard-drop, outbound secret blocking, and external_write approval gates.
type WorkflowEngine struct {
	invoker ActionInvoker
	file    WorkflowFile
}

// NewWorkflowEngine constructs a WorkflowEngine wrapping an ActionInvoker (such as *Registry).
func NewWorkflowEngine(invoker ActionInvoker, file WorkflowFile) (*WorkflowEngine, error) {
	if invoker == nil {
		return nil, errors.New("plugins workflow: invoker is required")
	}
	if file.Version != 0 || len(file.Workflows) > 0 {
		if err := file.Validate(); err != nil {
			return nil, err
		}
	}
	return &WorkflowEngine{invoker: invoker, file: file}, nil
}

// EvaluateEvent evaluates all enabled event-triggered workflows matching ev.
// Private events (ev.Confidentiality == "private") are hard-dropped immediately (zero steps executed).
// Approvals may be keyed by idempotency key ("wf:<wf>:<step>:<event>"), "<wf>:<step>", or "<step>".
func (e *WorkflowEngine) EvaluateEvent(ctx context.Context, ev WorkflowEvent, approvals map[string]string) ([]WorkflowRunResult, error) {
	if isPrivateWorkflowEvent(ev) {
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var results []WorkflowRunResult
	for _, rule := range e.file.Workflows {
		if rule.Enabled && strings.TrimSpace(rule.On.Event) != "" && matchesWorkflowEvent(rule, ev) {
			results = append(results, e.executeRule(ctx, rule, ev, approvals))
		}
	}
	return results, nil
}

// EvaluateSchedule evaluates all enabled cron-triggered workflows whose schedule_cron matches now.
func (e *WorkflowEngine) EvaluateSchedule(ctx context.Context, now time.Time, approvals map[string]string) ([]WorkflowRunResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	slot := now.UTC().Truncate(time.Minute)
	slotID := "cron-" + slot.Format("20060102T1504Z")

	var results []WorkflowRunResult
	for _, rule := range e.file.Workflows {
		if !rule.Enabled || strings.TrimSpace(rule.On.ScheduleCron) == "" {
			continue
		}
		matched, err := MatchesCron(rule.On.ScheduleCron, now)
		if err != nil {
			return nil, err
		}
		if !matched {
			continue
		}
		ev := WorkflowEvent{
			EventID: slotID, Type: "schedule.cron", SourcePlugin: "vernier.scheduler", Confidentiality: "public",
			Attributes: map[string]string{"schedule_cron": rule.On.ScheduleCron, "scheduled_at": slot.Format(time.RFC3339)},
		}
		results = append(results, e.executeRule(ctx, rule, ev, approvals))
	}
	return results, nil
}

func (e *WorkflowEngine) executeRule(ctx context.Context, rule WorkflowRule, ev WorkflowEvent, approvals map[string]string) WorkflowRunResult {
	eventID := resolveWorkflowEventID(ev)
	vars := buildWorkflowEventVars(ev, eventID)
	run := WorkflowRunResult{
		WorkflowID: rule.ID, WorkflowName: rule.Name, EventID: eventID,
		Status: WorkflowRunCompleted, Steps: make([]WorkflowStepResult, 0, len(rule.Steps)),
	}
	for _, step := range rule.Steps {
		stepRes, stop := e.executeStep(ctx, rule.ID, eventID, step, vars, approvals)
		run.Steps = append(run.Steps, stepRes)
		if stepRes.Status == StepStatusExecuted {
			recordStepOutputVars(vars, step.ID, stepRes)
			continue
		}
		if stop {
			run.Status = mapStepToRunStatus(stepRes.Status)
			break
		}
	}
	return run
}

func (e *WorkflowEngine) executeStep(ctx context.Context, workflowID, eventID string, step WorkflowStep, vars, approvals map[string]string) (WorkflowStepResult, bool) {
	idempKey := fmt.Sprintf("wf:%s:%s:%s", workflowID, step.ID, eventID)
	base := WorkflowStepResult{
		StepID: step.ID, Plugin: step.Plugin, Action: step.Action, RiskTier: step.RiskTier, IdempotencyKey: idempKey,
	}
	fail := func(st StepExecutionStatus, msg string, stop bool) (WorkflowStepResult, bool) {
		base.Status, base.Error = st, msg
		return base, stop
	}

	rendered := RenderWorkflowInput(step.InputTemplate, vars)
	if err := checkWorkflowValueNoSecrets(ctx, rendered); err != nil {
		return fail(StepStatusBlockedSecret, err.Error(), true)
	}
	approvalDigest := lookupApprovalDigest(approvals, idempKey, workflowID, step.ID)
	needApproval := step.RiskTier == pluginapi.ActionRiskExternalWrite && (step.RequireApproval == nil || *step.RequireApproval)
	if needApproval && !pluginapi.IsValidApprovalDigest(approvalDigest) {
		return fail(StepStatusAwaitingApproval, "external_write action requires valid 64-hex operator approval digest", true)
	}

	params := pluginapi.ActionExecuteParams{
		ActionID: step.Action, RiskTier: step.RiskTier, IdempotencyKey: idempKey,
		ApprovalDigest: approvalDigest, Input: rendered,
	}
	if err := pluginapi.ValidateActionParams(params); err != nil {
		return fail(StepStatusFailed, err.Error(), !step.ContinueOnError)
	}
	res, err := e.invoker.ExecuteAction(ctx, step.Plugin, params)
	if err != nil {
		return fail(StepStatusFailed, err.Error(), !step.ContinueOnError)
	}
	if err := pluginapi.ValidateActionResult(res); err != nil {
		return fail(StepStatusFailed, err.Error(), !step.ContinueOnError)
	}
	sanitizeActionResult(&res)

	base.ExternalID, base.Output, base.RetrySafe, base.Error = res.ExternalID, res.Output, res.RetrySafe, res.Error
	switch res.Status {
	case pluginapi.ActionStatusExecuted:
		base.Status = StepStatusExecuted
		return base, false
	case pluginapi.ActionStatusUncertain:
		return fail(StepStatusUncertain, res.Error, !step.ContinueOnError)
	default:
		return fail(StepStatusFailed, res.Error, !step.ContinueOnError)
	}
}

func lookupApprovalDigest(approvals map[string]string, idempKey, workflowID, stepID string) string {
	for _, key := range []string{idempKey, workflowID + ":" + stepID, stepID} {
		if norm := strings.ToLower(strings.TrimSpace(approvals[key])); pluginapi.IsValidApprovalDigest(norm) {
			return norm
		}
	}
	return ""
}

func isPrivateWorkflowEvent(ev WorkflowEvent) bool {
	if c, _ := security.StripIngressUnicode(ev.Confidentiality); strings.EqualFold(strings.TrimSpace(c), "private") {
		return true
	}
	for k, v := range ev.Attributes {
		ck, _ := security.StripIngressUnicode(k)
		cv, _ := security.StripIngressUnicode(v)
		lk, lv := strings.ToLower(strings.TrimSpace(ck)), strings.TrimSpace(cv)
		if ((lk == "confidentiality" || lk == "visibility") && strings.EqualFold(lv, "private")) ||
			((lk == "private" || lk == "is_private") && strings.EqualFold(lv, "true")) {
			return true
		}
	}
	return false
}

func matchesWorkflowEvent(rule WorkflowRule, ev WorkflowEvent) bool {
	if !matchGlob(strings.TrimSpace(rule.On.Event), ev.Type) {
		return false
	}
	if src := strings.TrimSpace(rule.On.SourcePlugin); src != "" && !matchGlob(src, ev.SourcePlugin) {
		return false
	}
	if len(rule.Match) == 0 {
		return true
	}
	fields := eventCoreFields(ev, ev.EventID)
	for k, pattern := range rule.Match {
		val, ok := fields[k]
		if !ok || val == "" {
			val, ok = ev.Attributes[strings.TrimPrefix(k, "attributes.")]
		}
		if !ok || !matchGlob(pattern, val) {
			return false
		}
	}
	return true
}

func eventCoreFields(ev WorkflowEvent, eventID string) map[string]string {
	return map[string]string{
		"event_id": eventID, "id": eventID, "type": ev.Type, "source_plugin": ev.SourcePlugin,
		"project_id": ev.ProjectID, "task_key": ev.TaskKey, "part": ev.Part, "gate_level": ev.GateLevel,
		"summary": ev.Summary, "deep_link_uri": ev.DeepLinkURI, "confidentiality": ev.Confidentiality,
	}
}

func buildWorkflowEventVars(ev WorkflowEvent, eventID string) map[string]string {
	core := eventCoreFields(ev, eventID)
	vars := make(map[string]string, len(core)+len(ev.Attributes)*2)
	for k, v := range core {
		vars["event."+k] = v
	}
	for k, v := range ev.Attributes {
		vars["event.attributes."+k] = v
		if _, exists := vars["event."+k]; !exists {
			vars["event."+k] = v
		}
	}
	return vars
}

func recordStepOutputVars(vars map[string]string, stepID string, res WorkflowStepResult) {
	prefix := "steps." + stepID + "."
	vars[prefix+"status"], vars[prefix+"external_id"] = string(res.Status), res.ExternalID
	for k, v := range res.Output {
		formatted := formatWorkflowScalar(v)
		vars[prefix+k], vars[prefix+"output."+k] = formatted, formatted
	}
}

func formatWorkflowScalar(v any) string {
	switch typed := v.(type) {
	case nil:
		return ""
	case string:
		return typed
	case bool, int, int32, int64, uint, uint32, uint64, float32, float64:
		return fmt.Sprint(typed)
	default:
		if raw, err := json.Marshal(typed); err == nil {
			return string(raw)
		}
		return fmt.Sprint(typed)
	}
}

func resolveWorkflowEventID(ev WorkflowEvent) string {
	if id := strings.TrimSpace(ev.EventID); id != "" {
		return id
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{ev.Type, ev.SourcePlugin, ev.ProjectID, ev.TaskKey, ev.Summary}, "|")))
	return "ev-" + hex.EncodeToString(sum[:8])
}

func checkWorkflowValueNoSecrets(ctx context.Context, v any) error {
	_, err := walkWorkflowStrings(v, func(s string) (string, error) {
		if s == "" {
			return s, nil
		}
		stripped, _ := security.StripIngressUnicode(s)
		for _, cand := range []string{stripped, s} {
			hasSecrets, findings, err := security.HasSecrets(ctx, cand)
			if err != nil {
				return "", fmt.Errorf("%w: secret detector unavailable: %w", ErrOutboundSecretBlocked, err)
			}
			if hasSecrets {
				return "", fmt.Errorf("%w: detected %s", ErrOutboundSecretBlocked, security.FormatRuleIDs(findings))
			}
			if stripped == s {
				break
			}
		}
		return s, nil
	})
	return err
}

func sanitizeActionResult(res *pluginapi.ActionExecuteResult) {
	if res == nil {
		return
	}
	res.ExternalID, _ = SanitizeEgressText(res.ExternalID)
	res.Error, _ = SanitizeEgressText(res.Error)
	if len(res.Output) > 0 {
		out, _ := walkWorkflowStrings(res.Output, func(s string) (string, error) {
			clean, _ := SanitizeEgressText(s)
			return clean, nil
		})
		res.Output, _ = out.(map[string]any)
	}
}

func walkWorkflowStrings(v any, fn func(string) (string, error)) (any, error) {
	switch typed := v.(type) {
	case string:
		return fn(typed)
	case map[string]any:
		out := maps.Clone(typed)
		for k, val := range typed {
			if _, err := fn(k); err != nil {
				return nil, err
			}
			var err error
			if out[k], err = walkWorkflowStrings(val, fn); err != nil {
				return nil, err
			}
		}
		return out, nil
	case []any:
		out := make([]any, len(typed))
		for i, elem := range typed {
			var err error
			if out[i], err = walkWorkflowStrings(elem, fn); err != nil {
				return nil, err
			}
		}
		return out, nil
	case []string:
		out := make([]string, len(typed))
		for i, elem := range typed {
			var err error
			if out[i], err = fn(elem); err != nil {
				return nil, err
			}
		}
		return out, nil
	default:
		return typed, nil
	}
}

func mapStepToRunStatus(s StepExecutionStatus) WorkflowRunStatus {
	if st := map[StepExecutionStatus]WorkflowRunStatus{
		StepStatusAwaitingApproval: WorkflowRunAwaitingApproval, StepStatusBlockedSecret: WorkflowRunBlockedSecret,
		StepStatusUncertain: WorkflowRunUncertain, StepStatusExecuted: WorkflowRunCompleted,
	}[s]; st != "" {
		return st
	}
	return WorkflowRunFailed
}
