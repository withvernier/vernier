import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { getGetCoordinatorStatusQueryKey } from "@/api/generated/desk";
import { DeskCommands } from "@/app/desk-commands";
import { TooltipProvider } from "@/components/ui/tooltip";
import { AgentChatOverlayView } from "@/features/coordinator/agent-chat-overlay";
import type { CoordinatorAutonomyStatus } from "@/features/coordinator/autonomy-api";
import { ChatLiveAgentsDock } from "@/features/coordinator/chat-live-agents-dock";
import {
  SettingsJournalSection,
  SettingsModeBlock,
  SettingsRunnersSection,
} from "@/features/coordinator/chat-settings-drawer";
import { ControlLevelSelector } from "@/features/coordinator/control-level-switcher";
import { CoordinatorLimitsEditor } from "@/features/coordinator/coordinator-runners-panel";
import {
  type CoordinatorManualRun,
  type CoordinatorStatusResponse,
  type Dispatch,
  getTotalActiveRuns,
  normalizeManualRuns,
} from "@/features/coordinator/types";
import { DeskOverlayStage, type DeskOverlayMode } from "@/features/desk/desk-overlay-stage";
import { getLocale, setLocale } from "@/lib/i18n";
import { buildRealityGraph } from "@/lib/reality-graph";
import { makeChiefStatus, makeRunners } from "./coordinator-ui-fixtures";

const INITIAL_LOCALE = getLocale();

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

function makeDispatch(overrides: Partial<Dispatch> = {}): Dispatch {
  return {
    id: 101,
    task_key: "VRN-574",
    part_key: "R1",
    task_title: "Backend status manual_runs",
    plan_version: 1,
    profile_id: "codex",
    status: "running",
    priority: 1,
    work_run_id: 759,
    pid: 4321,
    branch: "feat/vrn-574-r1",
    created_at: "2026-12-19T02:00:00Z",
    started_at: "2026-12-19T02:01:00Z",
    updated_at: "2026-12-19T02:05:00Z",
    paths: ["internal/desk/coordinator.go"],
    ...overrides,
  };
}

function makeManualRun(overrides: Partial<CoordinatorManualRun> = {}): CoordinatorManualRun {
  return {
    run_id: 772,
    task_key: "VRN-574",
    part_key: "R2",
    title: "Chat-First live agents dock",
    holder: "vrn-574-r2",
    branch: "feat/vrn-574-r2",
    started_at: "2026-12-19T02:15:00Z",
    ...overrides,
  };
}

function makeStatus(
  overrides: Partial<CoordinatorStatusResponse> = {},
): CoordinatorStatusResponse {
  return {
    mode: "suggest",
    max_parallel: 3,
    wave_budget: 10,
    wave_used: 2,
    default_profile: "codex",
    paused_by_breaker: false,
    rev: 120,
    active_count: 1,
    ready_count: 1,
    stalled_count: 0,
    total_active_runs: 2,
    dispatches: [makeDispatch()],
    manual_runs: [makeManualRun()],
    waiting: [
      {
        task: "VRN-580",
        part: "R1",
        plan: 1,
        state: "missing",
        title: "Follow-up polish",
        reason: "path overlap with VRN-574",
        reasons: [{ code: "path_overlap", message: "path overlap with VRN-574" }],
      },
    ],
    runners: makeRunners(),
    ...overrides,
  };
}

function makeAutonomy(
  overrides: Partial<CoordinatorAutonomyStatus> = {},
): CoordinatorAutonomyStatus {
  return {
    autonomy_mode: "semi_auto",
    control_level: "a2",
    audit_sample_pct: 10,
    merge_veto_seconds: 15,
    pending_merges: [],
    recent_merges: [],
    audit_log: [],
    rev: 120,
    ...overrides,
  };
}

describe("VRN-574 R2: ChatLiveAgentsDock, manual_runs, and inline logs", () => {
  it("tolerates missing manual_runs and total_active_runs safely", () => {
    expect(normalizeManualRuns(null)).toEqual([]);
    expect(getTotalActiveRuns(null)).toBe(0);

    const legacyStatus = makeStatus({
      active_count: 2,
      total_active_runs: undefined,
      manual_runs: undefined,
    });
    expect(normalizeManualRuns(legacyStatus)).toEqual([]);
    expect(getTotalActiveRuns(legacyStatus)).toBe(2);

    const fallbackSum = makeStatus({
      active_count: 1,
      total_active_runs: undefined,
      manual_runs: [makeManualRun(), makeManualRun({ run_id: 773, task_key: "VRN-575" })],
    });
    expect(getTotalActiveRuns(fallbackSum)).toBe(3);
  });

  it("renders coordinator dispatches, external manual_runs, ready wave, and inline log viewer", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const nowMs = Date.parse("2026-12-19T02:20:00Z");
    const status = makeStatus({
      dispatches: [
        makeDispatch({ id: 101, status: "running", task_key: "VRN-574", part_key: "R1" }),
        makeDispatch({
          id: 102,
          status: "stalled",
          task_key: "VRN-570",
          part_key: "R1",
          profile_id: "claude",
        }),
        makeDispatch({
          id: 103,
          status: "pending_confirm",
          task_key: "VRN-579",
          part_key: "R1",
          task_title: "Queued wave task",
        }),
      ],
      active_count: 2,
      stalled_count: 1,
      ready_count: 1,
      total_active_runs: 3,
      manual_runs: [makeManualRun()],
    });

    const html = renderToStaticMarkup(
      React.createElement(
        TooltipProvider,
        null,
        React.createElement(ChatLiveAgentsDock, {
          status,
          runners: makeRunners(),
          defaultProfile: "codex",
          autonomy: makeAutonomy(),
          enabled: true,
          busyAction: null,
          nowMs,
          initialExpanded: true,
          initialLogDispatchId: 101,
          initialLogs: {
            dispatch_id: 101,
            status: "running",
            lines: '{"type":"result","result":"Live dispatch checks passed"}',
          },
          onOpenSettings: () => {},
          onOpenTask: () => {},
          onApprove: () => {},
          onSkip: () => {},
          onStopDispatch: () => {},
          onRetryDispatch: () => {},
        }),
      ),
    );

    expect(html).toContain('data-chat-live-dock="true"');
    expect(html).toContain('data-chat-dock-placement="bottom"');
    expect(html).toContain('data-chat-dock-idle="false"');
    expect(html).toContain('data-chat-dock-active-count="3"');
    expect(html).toContain("В работе · 3");
    // Coordinator dispatches (running + stalled)
    expect(html).toContain('data-dock-dispatch-row="101"');
    expect(html).toContain('data-dock-dispatch-row="102"');
    expect(html).toContain('data-dock-dispatch-stop="101"');
    expect(html).toContain('data-dock-dispatch-retry="102"');
    expect(html).toContain('data-dock-dispatch-log-toggle="101"');
    // Inline log viewer opened for dispatch 101
    expect(html).toContain('data-dock-inline-logs="101"');
    expect(html).toContain('data-coordinator-log-viewer="101"');
    expect(html).toContain("Live dispatch checks passed");
    // Manual run from R1 backend contract
    expect(html).toContain('data-dock-manual-run="772"');
    expect(html).toContain('data-dock-manual-open-task="VRN-574"');
    expect(html).toContain("vrn-574-r2");
    expect(html).toContain("feat/vrn-574-r2");
    expect(html).toContain("вручную");
    // Ready wave + waiting queue (single pending omits duplicate bulk start-wave button)
    expect(html).toContain('data-dock-ready-wave="true"');
    expect(html).not.toContain('data-chat-dock-start-wave="true"');
    expect(html).toContain("VRN-579");
    expect(html).toContain('data-dock-waiting-summary="true"');
    expect(html).toContain("VRN-580");
    // ScrollFade container
    expect(html).toContain('data-chat-dock-scroll="true"');

    // Bulk start-all button appears when 2+ pending dispatches are ready
    const multiPendingHtml = renderToStaticMarkup(
      React.createElement(ChatLiveAgentsDock, {
        status: {
          ...status,
          ready_count: 2,
          dispatches: [
            ...(status.dispatches ?? []),
            makeDispatch({
              id: 104,
              task_key: "VRN-581",
              part_key: "R1",
              task_title: "Вторая задача волны",
              status: "pending_confirm",
              profile_id: "codex",
            }),
          ],
        },
        runners: makeRunners(),
        defaultProfile: "codex",
        enabled: true,
        busyAction: null,
        onApprove: () => {},
      }),
    );
    expect(multiPendingHtml).toContain('data-chat-dock-start-wave="true"');
    expect(multiPendingHtml).toContain("Запустить все (2)");
  });

  it("renders calm collapsed idle state when 0 active runs and honest wave-limit warning", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const idleStatus = makeStatus({
      mode: "paused",
      active_count: 0,
      ready_count: 0,
      stalled_count: 0,
      total_active_runs: 0,
      dispatches: [],
      manual_runs: [],
      waiting: [],
    });

    const idleHtml = renderToStaticMarkup(
      React.createElement(
        TooltipProvider,
        null,
        React.createElement(ChatLiveAgentsDock, {
          status: idleStatus,
          runners: makeRunners(),
          defaultProfile: "codex",
          autonomy: makeAutonomy({ control_level: "a1" }),
          enabled: true,
          busyAction: null,
          onOpenSettings: () => {},
        }),
      ),
    );

    expect(idleHtml).toContain('data-chat-dock-idle="true"');
    expect(idleHtml).toContain('data-chat-dock-active-count="0"');
    expect(idleHtml).toContain("No active agents");
    expect(idleHtml).toContain("A1");
    expect(idleHtml).toContain("codex");
    expect(idleHtml).toContain('data-chat-dock-open-settings="true"');
    expect(idleHtml).not.toContain('data-chat-dock-scroll="true"');
    expect(idleHtml).not.toContain('data-chat-dock-wave-plan-toggle="true"');
    expect(idleHtml).not.toContain('data-wave-plan-preview="true"');

    // Wave budget exhausted in armed mode -> honest warning status, not fake green
    const waveLimitStatus = makeStatus({
      mode: "armed",
      wave_budget: 5,
      wave_used: 5,
      active_count: 0,
      total_active_runs: 0,
      dispatches: [],
      manual_runs: [],
      waiting: [],
    });
    const limitHtml = renderToStaticMarkup(
      React.createElement(
        TooltipProvider,
        null,
        React.createElement(ChatLiveAgentsDock, {
          status: waveLimitStatus,
          runners: makeRunners(),
          defaultProfile: "codex",
          autonomy: makeAutonomy(),
          enabled: true,
          busyAction: null,
          onSetMode: () => {},
        }),
      ),
    );
    expect(limitHtml).toContain('data-chat-dock-status="wave-limit"');
    expect(limitHtml).toContain("5/5");
  });
});

describe("VRN-574 R2: Global settings sections (control, runners, journal)", () => {
  it("renders Control Level A0/A1/A2/A4 (A3 locked), mode switcher, wave limits, runners, and journal", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const status = makeStatus({
      dispatches: [
        makeDispatch({ id: 201, status: "completed", task_key: "VRN-560", part_key: "R1" }),
        makeDispatch({ id: 202, status: "pending_confirm", task_key: "VRN-575", part_key: "R1" }),
      ],
    });
    const baseProps = {
      onSectionChange: () => {},
      status,
      runners: makeRunners(),
      defaultProfile: "codex",
      chiefProfile: "claude",
      intakeProfile: "agy",
      autonomy: makeAutonomy({ control_level: "a2" }),
      enabled: true,
      busyAction: null,
      onSetControlLevel: () => {},
      onUpdateAutonomy: () => {},
      onSetMode: () => {},
      onRefreshPlan: () => {},
      onStopAll: () => {},
      onSaveRunners: () => {},
      onDryRun: async () => null,
      onOpenTask: () => {},
      onClose: () => {},
    };

    const controlHtml = renderToStaticMarkup(
      React.createElement(
        TooltipProvider,
        null,
        React.createElement(ControlLevelSelector, {
          currentLevel: "a2",
          disabled: false,
          compact: true,
          onSelectLevel: () => {},
        }),
        React.createElement(SettingsModeBlock, { ...baseProps, section: "settings" }),
        React.createElement(CoordinatorLimitsEditor, {
          status,
          enabled: true,
          busyAction: null,
          variant: "inline",
          onSaveLimits: () => {},
        }),
      ),
    );
    expect(controlHtml).toContain('data-control-level="a0"');
    expect(controlHtml).toContain('data-control-level="a1"');
    expect(controlHtml).toContain('data-control-level="a2"');
    expect(controlHtml).toContain('data-control-level="a3"');
    expect(controlHtml).toContain('data-control-level="a4"');
    expect(controlHtml).toContain('data-chat-settings-mode-option="paused"');
    expect(controlHtml).toContain('data-chat-settings-mode-option="suggest"');
    expect(controlHtml).toContain('data-chat-settings-mode-option="armed"');
    expect(controlHtml).toContain('data-coordinator-limit="max_parallel"');

    const runnersHtml = renderToStaticMarkup(
      React.createElement(
        TooltipProvider,
        null,
        React.createElement(SettingsRunnersSection, { ...baseProps, section: "runners" }),
      ),
    );
    expect(runnersHtml).toContain('data-chat-settings-panel="runners"');
    expect(runnersHtml).toContain('data-chat-settings-wave-preview="true"');
    expect(runnersHtml).not.toContain('data-autonomy-dial');
    expect(runnersHtml).not.toContain('data-coordinator-limits-editor');
    expect(runnersHtml).toContain("VRN-575");
    expect(runnersHtml).toContain("codex");
    expect(runnersHtml).toContain("claude");
    expect(runnersHtml).toContain("agy");

    const journalHtml = renderToStaticMarkup(
      React.createElement(
        TooltipProvider,
        null,
        React.createElement(SettingsJournalSection, {
          ...baseProps,
          section: "journal",
          journalEntries: [],
        }),
      ),
    );
    expect(journalHtml).toContain('data-chat-settings-panel="journal"');
    expect(journalHtml).toContain('data-chat-settings-recent-dispatches="true"');
    expect(journalHtml).toContain('data-chat-settings-recent-dispatch="201"');
    expect(journalHtml).toContain("VRN-560");
  });
});

describe("VRN-574 R2: Topbar HQ removal, Chat live indicator, and overlay redirection", () => {
  it("removes Штаб pill from DeskCommands and surfaces total_active_runs on Chat button", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const qc = new QueryClient();
    qc.setQueryData(
      getGetCoordinatorStatusQueryKey(),
      makeStatus({ active_count: 1, total_active_runs: 3 }),
    );

    const html = renderToStaticMarkup(
      React.createElement(
        QueryClientProvider,
        { client: qc },
        React.createElement(
          TooltipProvider,
          null,
          React.createElement(DeskCommands, {
            activeOverlay: { kind: "chat" },
            toggleOverlay: () => {},
            openOverlay: () => {},
            activeRunsCount: 0,
            dark: false,
            setDark: () => {},
            notifyEnabled: false,
            toggleNotifications: async () => {},
            setNewTaskOpen: () => {},
            setShortcutsOpen: () => {},
          }),
        ),
      ),
    );

    expect(html).not.toContain('data-coordinator-header-pill="true"');
    expect(html).not.toContain("Штаб");
    expect(html).toContain('data-desk-chat-trigger="true"');
    expect(html).toContain('data-desk-chat-active="true"');
    expect(html).toContain('data-desk-chat-live-runs="3"');
  });

  it("embeds ChatLiveAgentsDock and ChatSettingsDrawer in AgentChatOverlayView and redirects #coordinator/#day", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const viewHtml = renderToStaticMarkup(
      React.createElement(
        TooltipProvider,
        null,
        React.createElement(AgentChatOverlayView, {
          chiefStatus: makeChiefStatus(),
          sessions: [makeChiefStatus().session!],
          selectedSessionId: null,
          onSelectSession: () => {},
          cards: [],
          chatEntries: [],
          coordStatus: makeStatus(),
          runners: makeRunners(),
          defaultProfile: "codex",
          chiefProfile: "claude",
          onChangeChiefProfile: () => {},
          enabled: true,
          busyAction: null,
          initialDockExpanded: true,
          onWake: () => {},
          onResetSession: () => {},
          onDecideCard: () => {},
          onClose: () => {},
        }),
      ),
    );
    expect(viewHtml).toContain('data-agent-chat-overlay="true"');
    expect(viewHtml).not.toContain('data-agent-chat-toggle-settings="true"');
    expect(viewHtml).toContain('data-chat-live-dock="true"');
    expect(viewHtml).toContain('data-chat-dock-placement="bottom"');
    expect(viewHtml).toContain('data-chat-dock-open-settings="true"');
    expect(viewHtml).toContain('data-dock-manual-run="772"');
    expect(viewHtml).not.toContain('data-chat-settings-drawer="true"');

    const qc = new QueryClient();
    const graph = buildRealityGraph({ entities: [], docs: [] });
    const renderStage = (mode: DeskOverlayMode) =>
      renderToStaticMarkup(
        React.createElement(
          QueryClientProvider,
          { client: qc },
          React.createElement(DeskOverlayStage, {
            mode,
            onClose: () => {},
            onSwitchMode: () => {},
            sheets: [{ id: "stream:root", kind: "stream" }],
            focusedSheetId: "stream:root",
            entities: [],
            docs: [],
            isLive: false,
            isInboxZero: true,
            realityGraph: graph,
            onFocusSheet: () => {},
            onCloseSheet: () => {},
            onReorderSheet: () => {},
            onSelectGraphNode: () => {},
            onOpenEntityFromOverlay: () => {},
            onOpenDocFromOverlay: () => {},
            onSwitchToThreads: () => {},
            onRefresh: () => {},
          }),
        ),
      );

    expect(renderStage({ kind: "coordinator" })).toContain('data-agent-chat-overlay="true"');
    expect(renderStage({ kind: "today" })).toContain('data-today-shift-overlay="true"');
    const runnersRedirect = renderStage({ kind: "coordinator", tab: "runners" });
    expect(runnersRedirect).toContain('data-agent-chat-overlay="true"');
    expect(runnersRedirect).toContain('data-chat-dock-open-settings="true"');
    expect(runnersRedirect).not.toContain('data-chat-settings-drawer="true"');
  });
});
