import { withWindow } from "./with-window";
import { afterEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { parseDeepLinkOpenParam, parseHashDeepLink } from "@/app/deep-links";
import { DeskCommands } from "@/app/desk-commands";
import { filterValidTrailSheets, pruneStaleTrails } from "@/app/trail-storage";
import { postCoordinatorDispatchesSkip, postCoordinatorMode, postCoordinatorRefresh, postCoordinatorRunnerDryRun, postCoordinatorStopAll, putCoordinatorRunners } from "@/api/generated/desk";
import type { DeskEventSourceLike } from "@/api/desk/sse";
import { TooltipProvider } from "@/components/ui/tooltip";
import { AgentChatOverlayView } from "@/features/coordinator/agent-chat-overlay";
import { ChatActionCardList } from "@/features/coordinator/chat-action-card-message";
import { ChatLiveAgentsDock } from "@/features/coordinator/chat-live-agents-dock";
import { ChatSettingsDrawer } from "@/features/coordinator/chat-settings-drawer";
import {
  CoordinatorHeaderPillView, fetchCoordinatorAutonomy, undoCoordinatorAutoMerge, updateCoordinatorAutonomy, vetoCoordinatorAutoMerge,
  type AutonomyAuditEntry, type CoordinatorAutonomyStatus,
} from "@/features/coordinator/coordinator-header-pill";
import { CoordinatorLogViewerView } from "@/features/coordinator/coordinator-log-viewer";
import { createCoordinatorNotificationTracker, extractCoordinatorNotificationEvents } from "@/features/coordinator/coordinator-notifications";
import {
  AutonomyModeSelector, buildAutonomyParamsRequest, buildLimitsModeRequest, buildRunnersConfigForSave,
  CoordinatorLimitsEditor, CoordinatorRunnersPanel, validateAutonomyDraft, validateLimitsDraft,
} from "@/features/coordinator/coordinator-runners-panel";
import { GateDecisionActionBar } from "@/features/coordinator/gate-decision-card";
import { formatIdleDuration, parseCoordinatorLogLines, type CoordinatorActionCardView, type CoordinatorStatusResponse, type DetectedRunner, type Dispatch, type DryRunResult } from "@/features/coordinator/types";
import { appendLiveLogChunk, approveDispatchesByProfile, attachCoordinatorSSE, buildCoordinatorLimitsRequest, validateCoordinatorLimits, type CoordinatorLogStreamEvent } from "@/features/coordinator/use-coordinator";
import { DeskOverlayStage, type DeskOverlayMode } from "@/features/desk/desk-overlay-stage";
import type { DeskSheet } from "@/features/desk/sliding-desk";
import type { BrowserNotificationConstructor, BrowserNotificationInstance } from "@/lib/browser-notifications";
import { buildRealityGraph } from "@/lib/reality-graph";

const originalFetch = globalThis.fetch;
afterEach(() => { globalThis.fetch = originalFetch; });

function makeRunners(): DetectedRunner[] {
  return [
    { id: "codex", label: "Codex CLI (codex)", binary: "codex", resolved_path: "/usr/local/bin/codex", available: true, hook_supported: true, hook_status: "ready", default: true, builtin: true, profile: { label: "Codex CLI (codex)", binary: "codex", args: ["exec", "--full-auto", "--json", "-"], parser: "codex_jsonl", prompt_mode: "stdin", enabled: true } },
    { id: "claude", label: "Claude Code (claude)", binary: "claude", resolved_path: "/usr/local/bin/claude", available: true, hook_supported: true, hook_status: "not_configured", default: false, builtin: true, profile: { label: "Claude Code (claude)", binary: "claude", args: ["-p", "--output-format", "stream-json"], parser: "claude_jsonl", prompt_mode: "stdin", enabled: true } },
    { id: "agy", label: "Antigravity (agy)", binary: "agy", resolved_path: "/usr/local/bin/agy", available: true, hook_supported: true, hook_status: "ready", default: false, builtin: true, profile: { label: "Antigravity (agy)", binary: "agy", args: ["-p"], parser: "text", prompt_mode: "stdin", enabled: true } },
    { id: "synthetic-runner", label: "synthetic-runner", binary: "synthetic-runner", available: false, hook_supported: false, hook_status: "unsupported", default: false, builtin: false, profile: { label: "synthetic-runner", binary: "synthetic-runner", args: ["--non-interactive"], parser: "text", prompt_mode: "stdin", enabled: true } },
  ];
}

function makeDispatch(overrides: Partial<Dispatch> = {}): Dispatch {
  return {
    id: 101, task_key: "VRN-346", task_title: "UI встроенного координатора", part_key: "R1", plan_version: 1, priority: 1,
    profile_id: "codex", status: "pending_confirm", paths: ["web/src/features/coordinator/", "web/test/"],
    created_at: "2026-12-16T12:00:00Z", updated_at: "2026-12-16T12:00:00Z", ...overrides,
  };
}

function makeStatus(overrides: Partial<CoordinatorStatusResponse> = {}): CoordinatorStatusResponse {
  return {
    mode: "suggest", max_parallel: 2, wave_budget: 6, wave_used: 1, default_profile: "codex", paused_by_breaker: false,
    rev: 42, active_count: 1, ready_count: 1, stalled_count: 0,
    dispatches: [
      makeDispatch({ id: 101, status: "pending_confirm" }),
      makeDispatch({ id: 102, task_key: "VRN-347", task_title: "Супервизор CLI-процессов", status: "running", branch: "feat/vrn-347-r1", work_run_id: 370, pid: 4412 }),
    ],
    waiting: [{ task: "VRN-349", part: "R1", plan: 1, state: "missing", title: "Docs", reason: "пересекаются пути", reasons: [] }],
    runners: makeRunners(), ...overrides,
  };
}

function makeAutonomyEntry(overrides: Partial<AutonomyAuditEntry> = {}): AutonomyAuditEntry {
  return {
    id: 301, task_key: "VRN-403", part_key: "R2", plan_version: 1, request_id: 840, stage: "L4", action: "auto_merge",
    actor_id: "autonomy", autonomy_mode: "green_autopilot", risk_tier: "low", audit_sampled: false, commit_sha: "abc1234",
    source_branch: "feat/vrn-403-r2", target_branch: "main", pre_merge_sha: "111aaaa", merged_sha: "", reverted_sha: "",
    status: "veto_pending", veto_until: "2026-12-17T10:00:15Z", reason: "Зелёные гейты",
    created_at: "2026-12-17T10:00:00Z", updated_at: "2026-12-17T10:00:00Z",
    card_id: 0, task_id: null, followed_recommendation: null, gate_snapshot: null,
    overridden_at: null, override_actor: "", override_reason: "", ...overrides,
  };
}

function makeAutonomyStatus(overrides: Partial<CoordinatorAutonomyStatus> = {}): CoordinatorAutonomyStatus {
  return {
    autonomy_mode: "strict", audit_sample_pct: 10, merge_veto_seconds: 15, updated_at: "2026-12-17T10:00:00Z",
    pending_merges: [], recent_merges: [], audit_log: [], rev: 7, ...overrides,
  };
}

function findElementProps(node: React.ReactNode, match: (props: Record<string, unknown>) => boolean): Record<string, unknown> | null {
  if (!node || typeof node !== "object") return null;
  if (Array.isArray(node)) {
    for (const child of node) { const found = findElementProps(child, match); if (found) return found; }
    return null;
  }
  const el = node as React.ReactElement<Record<string, unknown>>;
  if (el.props && match(el.props)) return el.props;
  return el.props?.children ? findElementProps(el.props.children as React.ReactNode, match) : null;
}

function createFakeEventSource() {
  const listeners = new Map<string, Set<(ev: Event) => void>>();
  let closed = false;
  const source: DeskEventSourceLike = {
    onopen: null, onerror: null, onmessage: null,
    addEventListener(type, fn) { const set = listeners.get(type) ?? new Set(); set.add(fn as (ev: Event) => void); listeners.set(type, set); },
    removeEventListener(type, fn) { listeners.get(type)?.delete(fn as (ev: Event) => void); },
    close() { closed = true; },
  };
  return { source, isClosed: () => closed, emit(type: string, data: string) { listeners.get(type)?.forEach((fn) => fn({ data } as unknown as Event)); } };
}

function createFakeNotificationClass(permission: NotificationPermission = "granted") {
  const created: Array<{ title: string; options?: NotificationOptions; instance: BrowserNotificationInstance & { closed: boolean } }> = [];
  class FakeNotification implements BrowserNotificationInstance {
    static permission: NotificationPermission = permission;
    onclick: ((ev?: unknown) => unknown) | null = null;
    closed = false;
    constructor(title: string, options?: NotificationOptions) { created.push({ title, options, instance: this }); }
    close() { this.closed = true; }
  }
  return { Api: FakeNotification as unknown as BrowserNotificationConstructor, created };
}

describe("Coordinator deep links and header pill", () => {
  it("parses #coordinator hash and serializes coordinator sheet", () => {
    expect(parseHashDeepLink("#coordinator")).toEqual({ kind: "coordinator" });
    expect(parseHashDeepLink("#COORDINATOR")).toEqual({ kind: "coordinator" });
    expect(parseHashDeepLink("#coordinator/runners")).toEqual({ kind: "coordinator", tab: "runners" });
    expect(parseHashDeepLink("#coordinator/dispatches")).toEqual({ kind: "coordinator", tab: "dispatches" });
    const overlayMode: DeskOverlayMode = { kind: "coordinator", tab: "runners" };
    expect(overlayMode.kind).toBe("coordinator");
    withWindow({ location: { search: "?open=coordinator" } }, () => {
      expect(parseDeepLinkOpenParam([])).toBeNull();
    });
    const legacySheet = { id: "coordinator:root", kind: "coordinator" } as unknown as DeskSheet;
    const entitySheet: DeskSheet = { id: "entity:VRN-361", kind: "entity", code: "VRN-361" };
    const now = Date.now();
    const { data, prunedCount } = pruneStaleTrails({
      activeRoot: "VRN-361",
      trails: {
        "VRN-361": { sheets: [entitySheet, legacySheet], focusedId: "coordinator:root", updatedAt: now, lastSeenRev: 10 },
        legacyOnly: { sheets: [legacySheet], focusedId: "coordinator:root", updatedAt: now, lastSeenRev: 10 },
      },
    }, now);
    expect(prunedCount).toBeGreaterThanOrEqual(2);
    expect(data.trails.legacyOnly).toBeUndefined();
    expect(data.trails["VRN-361"].sheets).toEqual([entitySheet]);
    expect(data.trails["VRN-361"].focusedId).toBe("entity:VRN-361");
    expect(filterValidTrailSheets([entitySheet, legacySheet], [{ code: "VRN-361" }])).toEqual([entitySheet]);
  });

  it("renders status modes (Выкл / Совет / Авто / Пауза) and stalled/suggested badges", () => {
    const noop = () => {};
    const renderPill = (status: CoordinatorStatusResponse | null, enabled = true, active = false) =>
      renderToStaticMarkup(React.createElement(TooltipProvider, null, React.createElement(CoordinatorHeaderPillView, {
        status, enabled, active, busyAction: null, onSelectMode: noop, onRefreshPlan: noop, onStopAll: noop, onToggleOverlay: noop, onOpenCoordinator: noop,
      })));
    const offHtml = renderPill(null, false);
    expect(offHtml).toContain('data-coordinator-mode="off"');
    expect(offHtml).toContain('data-coordinator-trigger="true"');
    expect(offHtml).toContain('data-coordinator-menu-trigger="true"');
    expect(offHtml).toContain("Выкл");
    const suggestHtml = renderPill(makeStatus({ mode: "suggest", ready_count: 2 }), true, true);
    expect(suggestHtml).toContain('data-coordinator-mode="suggest"');
    expect(suggestHtml).toContain('data-coordinator-active="true"');
    expect(suggestHtml).toContain('aria-pressed="true"');
    expect(suggestHtml).toContain("Совет");
    expect(suggestHtml).toContain('data-coordinator-badge="suggested"');
    const armedStalledHtml = renderPill(makeStatus({ mode: "armed", active_count: 1, stalled_count: 1, ready_count: 0 }));
    expect(armedStalledHtml).toContain('data-coordinator-mode="armed"');
    expect(armedStalledHtml).toContain("Авто");
    expect(armedStalledHtml).toContain('data-coordinator-badge="stalled"');
    expect(armedStalledHtml).toContain("!1");
    const pausedHtml = renderPill(makeStatus({ mode: "paused", active_count: 0, ready_count: 0 }));
    expect(pausedHtml).toContain('data-coordinator-mode="paused"');
    expect(pausedHtml).toContain("Пауза");
    const armedLimitHtml = renderPill(makeStatus({ mode: "armed", active_count: 0, ready_count: 0, stalled_count: 0, wave_budget: 6, wave_used: 6, paused_by_breaker: false }));
    expect(armedLimitHtml).toContain('data-coordinator-wave-limit="true"');
    expect(armedLimitHtml).toContain("Авто · лимит 6/6");
    expect(armedLimitHtml).toContain("border-warning-border/80 text-warning-fg");
    expect(armedLimitHtml).toContain("bg-warning-fg");
    const armedBreakerHtml = renderPill(makeStatus({ mode: "armed", active_count: 0, ready_count: 0, wave_budget: 6, wave_used: 6, paused_by_breaker: true }));
    expect(armedBreakerHtml).toContain('data-coordinator-wave-limit="false"');
    const armedUnlimitedHtml = renderPill(makeStatus({ mode: "armed", active_count: 0, ready_count: 0, wave_budget: 0, wave_used: 12 }));
    expect(armedUnlimitedHtml).toContain('data-coordinator-wave-limit="false"');
    expect(armedUnlimitedHtml).not.toContain("Авто · лимит");
  });
});

describe("Launch confirmation panel and /api/coordinator/* contracts", () => {
  it("renders suggested dispatches with per-task profile select, approve/skip, and breaker banner", () => {
    const noop = () => {};
    const status = makeStatus({ paused_by_breaker: true, pause_reason: "2 сбоя подряд за 2m" });
    const html = renderToStaticMarkup(React.createElement(React.Fragment, null,
      React.createElement(ChatLiveAgentsDock, { status, runners: makeRunners(), defaultProfile: "codex", enabled: true, busyAction: null, initialExpanded: true, onApprove: noop, onSkip: noop, onSetMode: noop }),
      React.createElement(ChatSettingsDrawer, { section: "settings", onSectionChange: noop, status, runners: makeRunners(), defaultProfile: "codex", enabled: true, busyAction: null, onSetMode: noop, onClose: noop }),
    ));
    expect(html).toContain('data-chat-live-dock="true"'); expect(html).toContain('data-chat-settings-breaker="true"'); expect(html).toContain("2 сбоя подряд за 2m");
    expect(html).toContain('data-dock-pending-dispatch="101"'); expect(html).not.toContain('data-chat-dock-start-wave="true"'); expect(html).toContain("VRN-346");
    expect(html).toContain("codex"); expect(html).toContain("Запустить"); expect(html).toContain("Пропустить"); expect(html).toContain('data-chat-dock-status="breaker"');
  });

  it("groups approveDispatchesByProfile by runner profile and calls /api/coordinator/* with X-VRN-Desk", async () => {
    const calls: Array<{ url: string; method: string; header: string | null; body?: string }> = [];
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      calls.push({ url: String(input), method: init?.method || "GET", header: new Headers(init?.headers).get("X-VRN-Desk"), body: typeof init?.body === "string" ? init.body : undefined });
      return new Response(JSON.stringify({ dispatches: [], runners: [] }), { status: 200 });
    }) as typeof fetch;
    const approved = await approveDispatchesByProfile([{ id: 101, profileId: "codex" }, { id: 102, profileId: "claude" }, { id: 103, profileId: "codex" }]);
    await postCoordinatorDispatchesSkip({ ids: [104] });
    await postCoordinatorMode({ mode: "armed" });
    await postCoordinatorRefresh();
    await postCoordinatorStopAll();
    await putCoordinatorRunners(buildRunnersConfigForSave(makeRunners(), "agy"));
    await postCoordinatorRunnerDryRun("codex");
    expect(approved).toEqual({ started: 0, queued: 0, failed: 0 });
    expect(calls.map((c) => `${c.method} ${c.url}`)).toEqual([
      "POST /api/coordinator/dispatches/approve", "POST /api/coordinator/dispatches/approve",
      "POST /api/coordinator/dispatches/skip", "POST /api/coordinator/mode", "POST /api/coordinator/refresh",
      "POST /api/coordinator/stop-all", "PUT /api/coordinator/runners", "POST /api/coordinator/runners/codex/dry-run",
    ]);
    expect(calls.every((c) => c.header === "1")).toBe(true);
    expect(calls[0].body).toBe('{"ids":[101,103],"profile_id":"codex"}');
    expect(calls[1].body).toBe('{"ids":[102],"profile_id":"claude"}');
    expect(calls[2].body).toBe('{"ids":[104]}');
    expect(calls[3].body).toBe('{"mode":"armed"}');
  });
});

describe("#coordinator sheet: stalled state, live logs, and runner settings", () => {
  it("renders stalled dispatch with idle duration, Stop/Retry actions, and styled live logs", () => {
    const nowMs = Date.parse("2026-12-16T12:10:00Z");
    const noop = () => {};
    const stalledDispatch = makeDispatch({
      id: 205, task_key: "VRN-350", task_title: "Длительная генерация", status: "stalled", profile_id: "agy",
      branch: "feat/vrn-350-r1", worktree_path: "/tmp/wt/vrn-350", last_activity_at: "2026-12-16T12:00:00Z",
    });
    const status = makeStatus({ active_count: 1, stalled_count: 1, ready_count: 1, dispatches: [makeDispatch({ id: 101, status: "pending_confirm" }), stalledDispatch] });
    const html = renderToStaticMarkup(React.createElement(React.Fragment, null,
      React.createElement(AgentChatOverlayView, {
        chiefStatus: null, sessions: [], selectedSessionId: null, onSelectSession: noop, coordStatus: status,
        runners: makeRunners(), defaultProfile: "codex", chiefProfile: "codex", onChangeChiefProfile: noop, enabled: true, busyAction: null,
        chatEntries: [], cards: [], onWake: noop, onResetSession: noop, onDecideCard: noop, onClose: noop, onOpenTask: noop,
        onSetMode: noop, onRefreshPlan: noop, onStopAll: noop, onApproveDispatches: noop, onSkipDispatches: noop,
        onStopDispatch: noop, onRetryDispatch: noop, onSaveRunners: noop, onDryRun: async () => null,
      }),
      React.createElement(ChatLiveAgentsDock, {
        status, runners: makeRunners(), defaultProfile: "codex", enabled: true, busyAction: null,
        initialExpanded: true, initialLogDispatchId: 205, nowMs,
        initialLogs: { dispatch_id: 205, status: "stalled", log_path: "/tmp/coord-205.log", lines: "$ vrn agent test-guard\nwarning: no output for 5m\n[stderr] error: exit status 1" },
        onOpenTask: noop, onApprove: noop, onSkip: noop, onStopDispatch: noop, onRetryDispatch: noop,
      }),
    ));
    expect(html).toContain('data-agent-chat-overlay="true"'); expect(html).toContain('role="dialog"'); expect(html).toContain("max-w-[1040px]");
    expect(html).toContain('data-slot="overlay-header"'); expect(html).toContain('data-chat-live-dock="true"'); expect(html).toContain("Вернуться");
    expect(html).toContain("Esc"); expect(html).not.toContain('data-chat-dock-start-wave="true"'); expect(html).toContain('data-dock-pending-dispatch="101"');
    expect(html).toContain('data-dock-dispatch-row="205"'); expect(html).toContain("Завис"); expect(html).toContain('data-dock-dispatch-log-toggle="205"');
    expect(html).toContain("10м"); expect(html).toContain('data-dock-dispatch-stop="205"'); expect(html).toContain('data-dock-dispatch-retry="205"');
    expect(html).toContain('data-coordinator-log-viewer="205"'); expect(html).toContain('data-log-open-task="VRN-350"'); expect(html).toContain("feat/vrn-350-r1");
    expect(html).toContain("Worktree"); expect(html).toContain('data-log-copy="true"'); expect(html).toContain('data-log-stop="205"');
    expect(html).toContain('data-log-retry="205"'); expect(html).toContain('data-log-tone="info"'); expect(html).toContain('data-log-tone="warn"');
    expect(html).toContain('data-log-tone="error"'); expect(html).toContain("Автопрокрутка"); expect(html).toContain("VRN-350");
  });

  it("renders runner settings panel with hook statuses and dry-run diagnostics", () => {
    const dryRuns: Record<string, DryRunResult> = {
      codex: { profile_id: "codex", binary: "codex", resolved_path: "/usr/local/bin/codex", args: ["exec", "--full-auto"], available: true, version: "codex-cli 0.28.0" },
      "synthetic-runner": { profile_id: "synthetic-runner", binary: "synthetic-runner", args: ["--non-interactive"], available: false, error: 'бинарный файл "synthetic-runner" не найден в PATH' },
    };
    const html = renderToStaticMarkup(React.createElement(CoordinatorRunnersPanel, {
      runners: makeRunners(), defaultProfile: "codex", enabled: true, busyAction: null,
      initialDryRuns: dryRuns, onSaveRunners: () => {}, onDryRun: async () => null,
    }));
    expect(html).toContain('data-runner-profile-card="codex"');
    expect(html).toContain('data-runner-profile-card="claude"');
    expect(html).toContain('data-runner-profile-card="agy"');
    expect(html).toContain('data-runner-profile-card="synthetic-runner"');
    expect(html).toContain("Хуки готовы");
    expect(html).toContain("Хуки не настроены");
    expect(html).toContain("Без хуков");
    expect(html).toContain('data-runner-dryrun-result="codex"');
    expect(html).toContain("codex-cli 0.28.0");
    expect(html).toContain('data-runner-dryrun-result="synthetic-runner"');
    expect(html).toContain("не найден в PATH");
  });

  it("renders empty log viewer state and parses idle durations/log tones", () => {
    const emptyHtml = renderToStaticMarkup(React.createElement(CoordinatorLogViewerView, {
      dispatch: null, logData: null, loading: false, error: null, onReload: () => {},
    }));
    expect(emptyHtml).toContain('data-coordinator-log-empty="true"');
    expect(formatIdleDuration("2026-12-16T12:00:00Z", Date.parse("2026-12-16T13:15:00Z"))).toBe("1ч 15м");
    const parsed = parseCoordinatorLogLines("ok\n[stderr] fatal: boom\nwarn: slow");
    expect(parsed.map((l) => l.tone)).toEqual(["default", "error", "warn"]);
  });
});

describe("Coordinator SSE and Web Notifications deduplication", () => {
  it("debounces status invalidations and streams coordinator_log chunks via SSE", async () => {
    const fake = createFakeEventSource();
    let invalidations = 0;
    const chunks: CoordinatorLogStreamEvent[] = [];
    const detach = attachCoordinatorSSE(fake.source, { onStatusInvalidate: () => { invalidations += 1; }, onLogChunk: (ev) => chunks.push(ev) }, 20);
    fake.emit("update", JSON.stringify({ kind: "coordinator", rev: 10 }));
    fake.emit("update", JSON.stringify({ kind: "coordinator", rev: 11 }));
    fake.emit("coordinator_log", JSON.stringify({ dispatch_id: 42, line: "step 1", stream: "stdout" }));
    fake.emit("update", JSON.stringify({ kind: "coordinator_log", dispatch_id: 42, line: "boom", stream: "stderr" }));
    await new Promise((resolve) => setTimeout(resolve, 45));
    expect(invalidations).toBe(1);
    expect(chunks).toEqual([{ dispatchId: 42, lines: "step 1" }, { dispatchId: 42, lines: "[stderr] boom" }]);
    expect(appendLiveLogChunk("line 1", "line 2")).toBe("line 1\nline 2");
    detach();
    expect(fake.isClosed()).toBe(true);
  });

  it("bootstraps silently, notifies once for stalled/breaker/suggested, and re-arms breaker", () => {
    const tracker = createCoordinatorNotificationTracker();
    const { Api, created } = createFakeNotificationClass("granted");
    let clickedEventKey = "";
    const base = makeStatus({ dispatches: [makeDispatch({ id: 101, status: "pending_confirm" })] });
    const boot = tracker.sync({ ready: true, scopeKey: "live:vernier", status: base, enabled: true, notificationApi: Api });
    expect(boot.bootstrapped).toBe(true);
    expect(boot.dispatched.length).toBe(0);
    const next = makeStatus({
      paused_by_breaker: true, pause_reason: "fail-fast limit reached",
      dispatches: [makeDispatch({ id: 101, status: "pending_confirm" }), makeDispatch({ id: 201, task_key: "VRN-351", status: "stalled" }), makeDispatch({ id: 202, task_key: "VRN-352", status: "pending_confirm" })],
    });
    const res1 = tracker.sync({ ready: true, scopeKey: "live:vernier", status: next, enabled: true, notificationApi: Api, focusWindow: () => {}, onSelect: (ev) => { clickedEventKey = ev.key; } });
    expect(res1.dispatched.map((d) => d.event.kind)).toEqual(["breaker_paused", "stalled", "suggested"]);
    const res2 = tracker.sync({ ready: true, scopeKey: "live:vernier", status: next, enabled: true, notificationApi: Api });
    expect(res2.dispatched.length).toBe(0);
    created[0].instance.onclick?.();
    expect(clickedEventKey).toBe("breaker:fail-fast limit reached");
    expect(created[0].instance.closed).toBe(true);
    tracker.sync({ ready: true, scopeKey: "live:vernier", status: { ...next, paused_by_breaker: false, pause_reason: "" }, enabled: true, notificationApi: Api });
    const res3 = tracker.sync({ ready: true, scopeKey: "live:vernier", status: next, enabled: true, notificationApi: Api });
    expect(res3.dispatched.map((d) => d.event.kind)).toEqual(["breaker_paused"]);
    const macPayloads: Array<{ id: string; title: string; body: string; code?: string }> = [];
    const macRes = tracker.sync({
      ready: true, scopeKey: "live:vernier", enabled: true, isNativeMacApp: true,
      status: { ...next, dispatches: [...next.dispatches!, makeDispatch({ id: 203, task_key: "VRN-353", status: "stalled" })] },
      nativePostMessage: (p) => macPayloads.push(p),
    });
    expect(macRes.dispatched.length).toBe(1);
    expect(macRes.dispatched[0].via).toBe("macos");
    expect(macPayloads[0].code).toBe("coordinator");
    expect(extractCoordinatorNotificationEvents(null).length).toBe(0);
  });
});

describe("Coordinator limits editing and validation", () => {
  it("validates max_parallel (1-32) and wave_budget (1-100) and builds mode payload", () => {
    expect(validateCoordinatorLimits(1, 1).valid).toBe(true);
    expect(validateCoordinatorLimits("32", "100")).toEqual({ valid: true, maxParallel: 32, waveBudget: 100, errors: {} });
    expect(validateCoordinatorLimits(0, 6).errors.maxParallel).toContain("1");
    expect(validateCoordinatorLimits("33", "6").errors.maxParallel).toContain("32");
    expect(validateCoordinatorLimits("2", "0").errors.waveBudget).toContain("1");
    expect(validateCoordinatorLimits("2", "101").errors.waveBudget).toContain("100");
    expect(validateCoordinatorLimits("2.5", "abc").valid).toBe(false);
    const base = makeStatus({ max_parallel: 2, wave_budget: 6 });
    expect(buildCoordinatorLimitsRequest(base, "2", "6")).toBeNull();
    expect(buildCoordinatorLimitsRequest(base, "0", "6")).toBeNull();
    expect(buildCoordinatorLimitsRequest(base, "4", "12")).toEqual({ max_parallel: 4, wave_budget: 12 });
  });

  it("sends POST /api/coordinator/mode for limits and renders overlay/settings editors and errors", async () => {
    const calls: Array<{ url: string; method: string; header: string | null; body?: string }> = [];
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      calls.push({ url: String(input), method: init?.method || "GET", header: new Headers(init?.headers).get("X-VRN-Desk"), body: typeof init?.body === "string" ? init.body : undefined });
      return new Response(JSON.stringify(makeStatus({ max_parallel: 5, wave_budget: 20 })), { status: 200 });
    }) as typeof fetch;
    const req = buildCoordinatorLimitsRequest(makeStatus(), "5", "20");
    expect(req).toEqual({ max_parallel: 5, wave_budget: 20 });
    const updated = await postCoordinatorMode(req!);
    expect(updated.max_parallel).toBe(5);
    expect(updated.wave_budget).toBe(20);
    expect(calls[0]).toEqual({ url: "/api/coordinator/mode", method: "POST", header: "1", body: '{"max_parallel":5,"wave_budget":20}' });
    const noop = () => {};
    const overlayHtml = renderToStaticMarkup(React.createElement(ChatSettingsDrawer, {
      section: "settings", onSectionChange: noop,
      status: makeStatus({ max_parallel: 3, wave_budget: 15, wave_used: 2 }), runners: makeRunners(), defaultProfile: "codex",
      enabled: true, busyAction: null,
      onClose: noop, onSetMode: noop, onRefreshPlan: noop, onStopAll: noop,
      onRetryDispatch: noop, onSaveRunners: noop, onDryRun: async () => null,
    }));
    expect(overlayHtml).toContain('data-chat-settings-drawer="true"');
    expect(overlayHtml).toContain('data-coordinator-limits-editor="inline"');
    expect(overlayHtml).toContain('data-coordinator-limit="max_parallel"');
    expect(overlayHtml).toContain('data-coordinator-limit="wave_budget"');
    expect(overlayHtml).toContain('data-coordinator-wave-unlimited="true"');
    expect(overlayHtml).toContain("Без лимита волны (0)");
    expect(overlayHtml).toContain('max="32"');
    expect(overlayHtml).toContain('min="0"');
    expect(overlayHtml).toContain('max="500"');
    const runnersHtml = renderToStaticMarkup(React.createElement(CoordinatorRunnersPanel, {
      runners: makeRunners(), defaultProfile: "codex", enabled: true, busyAction: null,
      status: makeStatus({ max_parallel: 4, wave_budget: 12 }), onSaveRunners: noop, onDryRun: async () => null, onUpdateLimits: noop,
    }));
    expect(runnersHtml).toContain('data-coordinator-limits-editor="card"');
    const errHtml = renderToStaticMarkup(React.createElement(CoordinatorLimitsEditor, {
      status: makeStatus(), enabled: true, busyAction: null, initialDraft: { maxParallel: "33", waveBudget: "501" }, onSaveLimits: noop,
    }));
    expect(errHtml).toContain('data-coordinator-limit-error="max_parallel"');
    expect(errHtml).toContain('data-coordinator-limit-error="wave_budget"');
    expect(errHtml).toContain('aria-invalid="true"');
    expect(errHtml).toContain('data-coordinator-limits-save="true"');
    expect(errHtml).toContain('disabled=""');
  });

  it("supports wave_budget=0 (unlimited), 0..500 range, exhausted KPI reset button, and overlay limit status", async () => {
    expect(validateLimitsDraft(2, 0)).toEqual({ valid: true, maxParallel: 2, waveBudget: 0, errors: {} });
    expect(validateLimitsDraft("32", "500")).toEqual({ valid: true, maxParallel: 32, waveBudget: 500, errors: {} });
    expect(validateLimitsDraft("2", "-1").errors.waveBudget).toContain("0");
    expect(validateLimitsDraft("2", "501").errors.waveBudget).toContain("500");
    expect(buildLimitsModeRequest(makeStatus({ max_parallel: 2, wave_budget: 6 }), "2", "0")).toEqual({ max_parallel: 2, wave_budget: 0 });
    expect(buildLimitsModeRequest(makeStatus({ max_parallel: 2, wave_budget: 0 }), "2", "0")).toBeNull();
    const calls: Array<{ body?: string }> = [];
    globalThis.fetch = (async (_input: RequestInfo | URL, init?: RequestInit) => {
      calls.push({ body: typeof init?.body === "string" ? init.body : undefined });
      return new Response(JSON.stringify(makeStatus({ wave_used: 0 })), { status: 200 });
    }) as typeof fetch;
    await postCoordinatorMode({ reset_wave: true });
    expect(calls[0].body).toBe('{"reset_wave":true}');
    const noop = () => {};
    const renderStatusViews = (status: CoordinatorStatusResponse) => renderToStaticMarkup(React.createElement(React.Fragment, null,
      React.createElement(ChatLiveAgentsDock, { status, runners: makeRunners(), defaultProfile: "codex", enabled: true, busyAction: null, onSetMode: noop }),
      React.createElement(ChatSettingsDrawer, { section: "settings", onSectionChange: noop, status, runners: makeRunners(), defaultProfile: "codex", enabled: true, busyAction: null, onClose: noop, onSetMode: noop, onRefreshPlan: noop, onStopAll: noop, onRetryDispatch: noop, onSaveRunners: noop, onDryRun: async () => null }),
    ));
    const exhaustedHtml = renderStatusViews(makeStatus({ mode: "armed", wave_budget: 6, wave_used: 6, paused_by_breaker: false }));
    expect(exhaustedHtml).toContain('data-chat-dock-status="wave-limit"'); expect(exhaustedHtml).toContain("Авто · лимит 6/6");
    expect(exhaustedHtml).toContain('data-chat-settings-drawer="true"'); expect(exhaustedHtml).toContain('data-coordinator-limits-editor="inline"');
    expect(exhaustedHtml).toContain("Сбросить волну");
    const unlimitedHtml = renderStatusViews(makeStatus({ mode: "armed", wave_budget: 0, wave_used: 4 }));
    expect(unlimitedHtml).toContain('data-chat-dock-status="active"'); expect(unlimitedHtml).toContain('data-chat-settings-drawer="true"');
    expect(unlimitedHtml).toContain("Без лимита"); expect(unlimitedHtml).toContain('data-coordinator-limits-editor="inline"');
    expect(unlimitedHtml).not.toContain("Сбросить волну"); expect(unlimitedHtml).toContain('data-coordinator-wave-unlimited="true"');
    expect(unlimitedHtml).toContain('checked=""');
  });
});

describe("Unified App Shell (4 spaces) and HQ overlay (#day + #coordinator)", () => {
  it("renders 4 spaces in DeskCommands (Штаб, Знания, Граф, Поиск) without Обзор or Сегодня duplicates", () => {
    const qc = new QueryClient();
    const html = renderToStaticMarkup(
      React.createElement(QueryClientProvider, { client: qc }, React.createElement(TooltipProvider, null, React.createElement(DeskCommands, {
        activeOverlay: { kind: "today" }, toggleOverlay: () => {}, openOverlay: () => {},
        activeRunsCount: 1, dark: false, setDark: () => {}, notifyEnabled: false,
        toggleNotifications: async () => {}, setNewTaskOpen: () => {}, setShortcutsOpen: () => {},
      }))),
    );
    expect(html).toContain('data-desk-commands="true"');
    expect(html).not.toContain('data-coordinator-header-pill="true"');
    expect(html).not.toContain("Штаб");
    expect(html).toContain('data-desk-chat-trigger="true"');
    expect(html).toContain('data-desk-chat-active="true"');
    expect(html).toContain('data-desk-chat-live-runs="1"');
    expect(html).toContain("Чат");
    expect(html).toContain("Знания");
    expect(html).toContain("Граф");
    expect(html).toContain("Поиск");
    expect(html).not.toContain("Обзор всех открытых листов");
    expect(html).not.toContain('aria-label="Сводка «Сегодня»"');
  });

  it("renders unified 2-column Штаб for both #day (today) and #coordinator with shift summary, collisions, chronology, and fleet controls", () => {
    const qc = new QueryClient();
    const graph = buildRealityGraph({ entities: [], docs: [] });
    const renderStage = (mode: DeskOverlayMode) => renderToStaticMarkup(
      React.createElement(QueryClientProvider, { client: qc }, React.createElement(DeskOverlayStage, {
        mode, onClose: () => {}, onSwitchMode: () => {}, sheets: [{ id: "stream:root", kind: "stream" }],
        focusedSheetId: "stream:root", entities: [], docs: [], isLive: false, isInboxZero: true,
        daySummary: { date: "2026-12-17", rev: 42, priorities: [], telemetry: { cost_usd: 0, duration_ms: 0, records: 0, tokens_in: 0, tokens_out: 0 }, zones: { confirmed: 0, derived: 0, private: 0, total_blobs: 0 }, active_runs: [], merges: { completed_count: 3, recent: [] }, return_codes: { l4_check_failed: 0, l4_dirty_eval: 0, l4_missing_cmd: 0, review_return: 0, total: 0 }, stage_latencies: { approved_to_submitted: { p50_ms: 0, p90_ms: 0, samples: 0 }, created_to_approved: { p50_ms: 0, p90_ms: 0, samples: 0 }, decided_to_merged: { p50_ms: 0, p90_ms: 0, samples: 0 }, submitted_to_decided: { p50_ms: 0, p90_ms: 0, samples: 0 } } },
        realityGraph: graph, paletteActions: [], onFocusSheet: () => {}, onCloseSheet: () => {},
        onReorderSheet: () => {}, onSelectGraphNode: () => {}, onOpenEntityFromOverlay: () => {},
        onOpenDocFromOverlay: () => {}, onSwitchToThreads: () => {}, onRefresh: () => {},
      })),
    );
    for (const mode of [{ kind: "today" }, { kind: "coordinator" }] as DeskOverlayMode[]) {
      const html = renderStage(mode);
      expect(html).toContain('data-agent-chat-overlay="true"'); expect(html).toContain('aria-label="Чат с агентом"');
      expect(html).toContain("max-w-[1040px]"); expect(html).toContain('data-slot="overlay-header"');
      expect(html).toContain('data-chat-live-dock="true"'); expect(html).toContain('data-chat-dock-open-settings="true"');
      expect(html).not.toContain('data-agent-chat-toggle-settings="true"');
      expect(html).toContain('data-agent-chat-toggle-sessions="true"'); expect(html).toContain('data-agent-chat-cards-filter="true"');
      expect(html).toContain('data-slot="agent-chat-composer"'); expect(html).not.toContain('data-coordinator-overlay="true"');
    }
    const runnersHtml = renderStage({ kind: "coordinator", tab: "runners" });
    expect(runnersHtml).toContain('data-agent-chat-overlay="true"');
    expect(runnersHtml).toContain('data-chat-dock-open-settings="true"');
    expect(runnersHtml).not.toContain('data-chat-settings-drawer="true"');
    expect(parseHashDeepLink("#chat")).toEqual({ kind: "chat" });
    const chatHtml = renderStage({ kind: "chat" });
    expect(chatHtml).toContain('data-desk-overlay="chat"');
    expect(chatHtml).toContain('data-agent-chat-overlay="true"');
    expect(chatHtml).toContain("Чат с агентом");
  });
});

describe("Autonomy Dial UI, probabilistic audit badge, and L4 veto/undo (VRN-403 R2)", () => {
  it("renders Строгий / Полу-автопилот / Зелёный автопилот and calls PUT /api/coordinator/autonomy on mode switch and param save", async () => {
    const calls: Array<{ url: string; method: string; header: string | null; body?: string }> = [];
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      calls.push({ url: String(input), method: init?.method || "GET", header: new Headers(init?.headers).get("X-VRN-Desk"), body: typeof init?.body === "string" ? init.body : undefined });
      return new Response(JSON.stringify(makeAutonomyStatus({ autonomy_mode: "green_autopilot", audit_sample_pct: 15, merge_veto_seconds: 20 })), { status: 200 });
    }) as typeof fetch;
    const autonomy = makeAutonomyStatus({ autonomy_mode: "strict", audit_sample_pct: 10, merge_veto_seconds: 15 });
    const runnersHtml = renderToStaticMarkup(React.createElement(TooltipProvider, null, React.createElement(CoordinatorRunnersPanel, {
      runners: makeRunners(), defaultProfile: "codex", enabled: true, busyAction: null,
      status: makeStatus(), autonomy, onSaveRunners: () => {}, onDryRun: async () => null, onUpdateAutonomy: () => {},
    })));
    for (const token of [
      'data-autonomy-dial="full"', 'data-control-level="a0"', 'data-control-level="a1"', 'data-control-level="a2"', 'data-control-level="a3"', 'data-control-level="a4"',
      'data-control-level-a0-mandatory="true"', "A0", "A1", "A2", "A3", "A4", 'data-autonomy-field="audit_sample_pct"', 'data-autonomy-field="merge_veto_seconds"',
    ]) expect(runnersHtml).toContain(token);
    expect(runnersHtml).toContain('data-control-level="a3"');
    expect(validateAutonomyDraft("15", "20")).toEqual({ valid: true, auditSamplePct: 15, mergeVetoSeconds: 20, errors: {} });
    expect(validateAutonomyDraft("51", "61").valid).toBe(false);
    const paramReq = buildAutonomyParamsRequest(autonomy, "15", "20");
    expect(paramReq).toEqual({ audit_sample_pct: 15, merge_veto_seconds: 20 });
    const tree = AutonomyModeSelector({ currentMode: "strict", disabled: false, onSelectMode: (mode) => { void updateCoordinatorAutonomy({ autonomy_mode: mode }); } });
    const semiBtn = findElementProps(tree, (p) => p["data-autonomy-mode"] === "semi_auto");
    const greenBtn = findElementProps(tree, (p) => p["data-autonomy-mode"] === "green_autopilot");
    (semiBtn!.onClick as () => void)();
    (greenBtn!.onClick as () => void)();
    await updateCoordinatorAutonomy(paramReq!);
    await Promise.resolve();
    expect(calls).toEqual([
      { url: "/api/coordinator/autonomy", method: "PUT", header: "1", body: '{"autonomy_mode":"semi_auto"}' },
      { url: "/api/coordinator/autonomy", method: "PUT", header: "1", body: '{"autonomy_mode":"green_autopilot"}' },
      { url: "/api/coordinator/autonomy", method: "PUT", header: "1", body: '{"audit_sample_pct":15,"merge_veto_seconds":20}' },
    ]);
  });

  it("renders probabilistic audit badge, 15s veto bar, and recent L4 undo bar, invoking veto/undo endpoints on click", async () => {
    const calls: Array<{ url: string; method: string; header: string | null; body?: string }> = [];
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      calls.push({ url: String(input), method: init?.method || "GET", header: new Headers(init?.headers).get("X-VRN-Desk"), body: typeof init?.body === "string" ? init.body : undefined });
      return new Response(JSON.stringify(makeAutonomyEntry({ status: "vetoed" })), { status: 200 });
    }) as typeof fetch;
    const nowMs = Date.parse("2026-12-17T10:00:03Z");
    const autonomy = makeAutonomyStatus({
      autonomy_mode: "green_autopilot",
      pending_merges: [makeAutonomyEntry({ id: 301, card_id: 701, task_key: "VRN-403", part_key: "R2", status: "veto_pending", veto_until: "2026-12-17T10:00:15Z" })],
      recent_merges: [makeAutonomyEntry({ id: 302, card_id: 702, task_key: "VRN-402", part_key: "R1", status: "merged", merged_sha: "95c7af27f5d4", veto_until: null })],
      audit_log: [makeAutonomyEntry({ id: 303, task_key: "VRN-401", part_key: "R1", stage: "L3", audit_sampled: true, status: "escalated", reason: "Выборочный аудит (анти-дрейф)" })],
    });
    const makeGate = (id: number, task: string, part: string, status: CoordinatorActionCardView["status"]): CoordinatorActionCardView => ({
      id, turn_id: 1, kind: "gate_decision", priority: 0, risk_level: "low", confidentiality: "public",
      dedupe_key: `gate:${task}:${part}`, state_digest: `d${id}`, task_key: task, part_key: part,
      title: `A4 ${task} ${part}`, summary: "A4", rationale: ["OK"],
      proposed_action: { gate: "A4", action: "merge", task_key: task, part_key: part, reason: "A4" },
      status, created_at: "2026-12-17T10:00:00Z", updated_at: "2026-12-17T10:00:00Z",
    });
    const vetoCard = makeGate(701, "VRN-403", "R2", "veto_pending");
    const mergedCard = makeGate(702, "VRN-402", "R1", "auto_executed");
    const noop = () => {};
    const html = renderToStaticMarkup(React.createElement(TooltipProvider, null,
      React.createElement(ChatActionCardList, { cards: [vetoCard, mergedCard], enabled: true, busyAction: null, autonomy, onDecide: noop, onVetoMerge: noop, onUndoMerge: noop }),
      React.createElement(CoordinatorHeaderPillView, { status: makeStatus(), enabled: true, autonomy, busyAction: null, onSelectMode: noop, onRefreshPlan: noop, onStopAll: noop, onOpenCoordinator: noop }),
    ));
    for (const token of [
      'data-coordinator-autonomy="green_autopilot"', 'data-action-card="701"', 'data-gate-decision-veto="701"',
      'data-action-card="702"', 'data-gate-decision-undo="702"', "VRN-403", "VRN-402",
      'data-gate-decision-gate="A4"', 'data-action-card-status="veto_pending"', 'data-action-card-status="auto_executed"',
    ]) expect(html).toContain(token);
    const vetoBarTree = GateDecisionActionBar({ card: vetoCard, enabled: true, busyAction: null, autonomy, onVetoMerge: (id) => vetoCoordinatorAutoMerge(id) });
    const undoBarTree = GateDecisionActionBar({ card: mergedCard, enabled: true, busyAction: null, autonomy, onUndoMerge: (id) => undoCoordinatorAutoMerge(id) });
    (findElementProps(vetoBarTree, (p) => p["data-gate-decision-veto"] === 701)!.onClick as () => void)();
    (findElementProps(undoBarTree, (p) => p["data-gate-decision-undo"] === 702)!.onClick as () => void)();
    await Promise.resolve();
    expect(calls).toEqual([
      { url: "/api/coordinator/autonomy/veto", method: "POST", header: "1", body: '{"id":301}' },
      { url: "/api/coordinator/autonomy/undo", method: "POST", header: "1", body: '{"id":302}' },
    ]);
  });

  it("shows header pill autonomy badges for semi_auto/green_autopilot + pending veto count and degrades gracefully on 404", async () => {
    const noop = () => {};
    const renderPill = (autonomy: CoordinatorAutonomyStatus | null) => renderToStaticMarkup(
      React.createElement(TooltipProvider, null, React.createElement(CoordinatorHeaderPillView, {
        status: makeStatus(), enabled: true, autonomy, busyAction: null,
        onSelectMode: noop, onRefreshPlan: noop, onStopAll: noop, onToggleOverlay: noop, onOpenCoordinator: noop,
      })),
    );
    const strictHtml = renderPill(makeAutonomyStatus({ autonomy_mode: "strict" }));
    expect(strictHtml).toContain('data-coordinator-autonomy="strict"');
    expect(strictHtml).not.toContain("data-coordinator-autonomy-badge");
    const semiHtml = renderPill(makeAutonomyStatus({ autonomy_mode: "semi_auto" }));
    for (const t of ['data-coordinator-autonomy="semi_auto"', 'data-coordinator-autonomy-badge="semi_auto"', "Полу-авто"]) expect(semiHtml).toContain(t);
    const greenHtml = renderPill(makeAutonomyStatus({ autonomy_mode: "green_autopilot", pending_merges: [makeAutonomyEntry({ id: 301 })] }));
    for (const t of ['data-coordinator-autonomy="green_autopilot"', 'data-coordinator-autonomy-badge="green_autopilot"', "Автопилот", 'data-coordinator-veto-count="1"', "A4:1"]) expect(greenHtml).toContain(t);
    globalThis.fetch = (async () => new Response("not found", { status: 404 })) as typeof fetch;
    expect(await fetchCoordinatorAutonomy()).toBeNull();
  });
});
