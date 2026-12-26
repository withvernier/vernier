import { describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { ChatActionCardList } from "./chat-action-card-message";
import { ChatLiveAgentsDock } from "./chat-live-agents-dock";
import { SettingsJournalSection } from "./chat-settings-drawer";
import { CoordinatorLogViewerView } from "./coordinator-log-viewer";
import type {
  CoordinatorActionCardView,
  CoordinatorStatusResponse,
  DetectedRunner,
  Dispatch,
} from "./types";

function makeRunners(): DetectedRunner[] {
  return [
    {
      id: "agy",
      label: "Antigravity (agy)",
      binary: "agy",
      available: true,
      hook_supported: true,
      hook_status: "ready",
      default: true,
      builtin: true,
      profile: {
        label: "Antigravity (agy)",
        binary: "agy",
        args: ["-p"],
        parser: "claude_jsonl",
        prompt_mode: "stdin",
        enabled: true,
      },
    },
    {
      id: "codex",
      label: "Codex CLI",
      binary: "codex",
      available: true,
      hook_supported: true,
      hook_status: "ready",
      default: false,
      builtin: true,
      profile: {
        label: "Codex CLI",
        binary: "codex",
        args: ["exec", "--json"],
        parser: "codex_jsonl",
        prompt_mode: "stdin",
        enabled: true,
      },
    },
  ];
}

function makeDispatch(overrides: Partial<Dispatch> = {}): Dispatch {
  return {
    id: 422,
    task_key: "VRN-422",
    task_title: "P0: Стабилизировать state_digest и Git-проверку Pending",
    part_key: "R1",
    plan_version: 1,
    priority: 0,
    profile_id: "agy",
    work_run_id: 532,
    pid: 39338,
    provider_session_id: "conv-agy-session-987654321",
    interrupted_by_restart: true,
    status: "stopped",
    branch: "coord/vrn-422-r1-agy",
    paths: [
      "internal/desk/coordinator_chief_cards.go",
      "internal/desk/coordinator_chief_freshness_test.go",
      "internal/gitcheck/pending.go",
      "internal/gitcheck/pending_test.go",
    ],
    error_message:
      "Аварийная остановка оператором · PID 39338 · подробная диагностика сбоя",
    created_at: "2026-12-16T18:00:00Z",
    updated_at: "2026-12-16T18:05:00Z",
    ...overrides,
  };
}

function makeStatus(dispatches: Dispatch[]): CoordinatorStatusResponse {
  return {
    mode: "suggest",
    active_count: dispatches.filter((d) => d.status === "running" || d.status === "stalled").length,
    ready_count: dispatches.filter((d) => d.status === "pending_confirm").length,
    stalled_count: dispatches.filter((d) => d.status === "stalled").length,
    max_parallel: 2,
    wave_used: 1,
    wave_budget: 6,
    default_profile: "agy",
    dispatches,
    waiting: [],
    runners: makeRunners(),
    paused_by_breaker: false,
    rev: 1,
  };
}

function makeActionCard(
  overrides: Partial<CoordinatorActionCardView> = {},
): CoordinatorActionCardView {
  return {
    id: 71,
    turn_id: 9,
    kind: "escalation_l3",
    priority: 0,
    risk_level: "high",
    confidentiality: "public",
    dedupe_key: "l3:VRN-905",
    state_digest: "digest-v2",
    task_key: "VRN-905",
    part_key: "R1",
    title: "Подтвердить удаление 4 устаревших тестов в legacy_store_test.go",
    summary: "Все 4 проверки относятся к удалённому legacy-адаптеру.",
    rationale: ["Контракты PG-хранилища покрыты тестами"],
    proposed_action: { task_key: "VRN-905" },
    foil: "Убедитесь, что миграционный путь старого формата больше не используется.",
    status: "pending",
    created_at: "2026-12-16T18:10:00Z",
    updated_at: "2026-12-16T18:10:00Z",
    ...overrides,
  };
}

function renderDispatchLive(dispatch: Dispatch, logOpen = false): string {
  const noop = () => {};
  const status = makeStatus([dispatch]);
  return renderToStaticMarkup(
    React.createElement(
      React.Fragment,
      null,
      React.createElement(ChatLiveAgentsDock, {
        status,
        runners: makeRunners(),
        defaultProfile: "agy",
        busyAction: null,
        enabled: true,
        initialExpanded: true,
        initialLogDispatchId: logOpen ? dispatch.id : null,
        nowMs: Date.parse("2026-12-16T18:15:00Z"),
        onOpenTask: noop,
        onApprove: noop,
        onSkip: noop,
        onResumeDispatch: noop,
        onStopDispatch: noop,
        onRetryDispatch: noop,
      }),
      React.createElement(SettingsJournalSection, {
        section: "journal",
        onSectionChange: noop,
        status,
        runners: makeRunners(),
        defaultProfile: "agy",
        busyAction: null,
        enabled: true,
        onOpenTask: noop,
        onResumeDispatch: noop,
        onRetryDispatch: noop,
        onClose: noop,
      }),
    ),
  );
}

describe("Compact DispatchCardRow redesign", () => {
  it("renders header actions inline, P0 title chip, collapsed paths chip, tooltip session, and 1-line error", () => {
    const html = renderDispatchLive(makeDispatch());

    expect(html).toContain('data-chat-live-dock="true"');
    expect(html).toContain('data-chat-settings-recent-dispatch="422"');
    expect(html).toContain("VRN-422");
    expect(html).toContain("R1");
    expect(html).toContain("agy");
    expect(html).toContain('aria-label="Продолжить"');
    expect(html).toContain('aria-label="Повторить"');
    expect(html).toContain("Остановлен");
    expect(html).toContain('data-chat-settings-panel="journal"');
    expect(html).toContain('data-chat-settings-recent-dispatches="true"');
    expect(html).toContain("justify-between");
    expect(html).not.toContain('data-dock-dispatch="422"');
    expect(html).not.toContain('data-dock-dispatch-stop="422"');
    expect(html).not.toContain("border-l-[3px]");
  });

  it("expands full paths list cleanly when paths chip is open and renders Log/Stop for running dispatches", () => {
    const runningHtml = renderDispatchLive(
      makeDispatch({
        id: 538,
        task_key: "VRN-538",
        task_title: "Вынести L4 preflight на подачу плана",
        priority: 0,
        status: "running",
        provider_session_id: "",
        error_message: "",
      }),
      true,
    );

    expect(runningHtml).toContain('data-dock-dispatch-row="538"');
    expect(runningHtml).toContain("Выполняется");
    expect(runningHtml).toContain('data-dock-dispatch-log-toggle="538"');
    expect(runningHtml).toContain('aria-expanded="true"');
    expect(runningHtml).toContain('data-dock-dispatch-stop="538"');
    expect(runningHtml).toContain('data-coordinator-log-viewer="538"');
    expect(runningHtml).toContain("VRN-538");
    expect(runningHtml).toContain("coord/vrn-422-r1-agy");
    expect(runningHtml).not.toContain('data-dock-dispatch-resume="538"');
  });

  it("renders stalled idle badge, pending_confirm approve/skip controls, and singular file count", () => {
    const pendingHtml = renderDispatchLive(
      makeDispatch({
        id: 601,
        status: "pending_confirm",
        priority: 1,
        task_title: "Обычная задача без P0",
        paths: ["web/src/features/coordinator/chat-live-agents-dock.tsx"],
        error_message: "",
      }),
    );

    expect(pendingHtml).toContain('data-dock-pending-dispatch="601"');
    expect(pendingHtml).not.toContain('data-chat-dock-start-wave="true"');
    expect(pendingHtml).toContain("Запустить");
    expect(pendingHtml).toContain("Пропустить");
    expect(pendingHtml).toContain("Обычная задача без P0");
  });
});

describe("CoordinatorActionCards redesign", () => {
  it("uses uniform 1px semantic borders per risk level without border-l-[3px]", () => {
    const highHtml = renderToStaticMarkup(
      React.createElement(ChatActionCardList, {
        cards: [makeActionCard({ id: 71, risk_level: "high" })],
        enabled: true,
        busyAction: null,
        onDecide: () => {},
      }),
    );
    expect(highHtml).toContain('data-action-card-risk="high"');
    expect(highHtml).toContain("border-danger-border/75");
    expect(highHtml).toContain("bg-danger-bg/15");
    expect(highHtml).not.toContain("border-l-[3px]");

    const medHtml = renderToStaticMarkup(
      React.createElement(ChatActionCardList, {
        cards: [makeActionCard({ id: 72, risk_level: "medium", foil: "" })],
        enabled: true,
        busyAction: null,
        onDecide: () => {},
      }),
    );
    expect(medHtml).toContain('data-action-card-risk="medium"');
    expect(medHtml).toContain("border-warning-border/65");
    expect(medHtml).not.toContain("border-l-[3px]");
    expect(medHtml).not.toContain('data-action-card-foil="72"');

    const lowHtml = renderToStaticMarkup(
      React.createElement(ChatActionCardList, {
        cards: [makeActionCard({ id: 73, risk_level: "low", foil: "" })],
        enabled: true,
        busyAction: null,
        onDecide: () => {},
      }),
    );
    expect(lowHtml).toContain('data-action-card-risk="low"');
    expect(lowHtml).toContain("border-border");
    expect(lowHtml).not.toContain("border-l-[3px]");
    expect(lowHtml).not.toContain("border-danger-border/75");
  });

  it("renders crisp private Lock chip for confidentiality=private and runtime private=true", () => {
    const byConfHtml = renderToStaticMarkup(
      React.createElement(ChatActionCardList, {
        cards: [
          makeActionCard({
            id: 81,
            confidentiality: "private",
            risk_level: "medium",
          }),
        ],
        enabled: true,
        busyAction: null,
        onDecide: () => {},
      }),
    );
    expect(byConfHtml).toContain('data-action-card-private="81"');
    expect(byConfHtml).toContain("private");

    const runtimePrivateCard = {
      ...makeActionCard({
        id: 82,
        confidentiality: "public",
        risk_level: "low",
      }),
      private: true,
    } as CoordinatorActionCardView;
    const byBoolHtml = renderToStaticMarkup(
      React.createElement(ChatActionCardList, {
        cards: [runtimePrivateCard],
        enabled: true,
        busyAction: null,
        onDecide: () => {},
      }),
    );
    expect(byBoolHtml).toContain('data-action-card-private="82"');
    expect(byBoolHtml).toContain("private");

    const publicHtml = renderToStaticMarkup(
      React.createElement(ChatActionCardList, {
        cards: [makeActionCard({ id: 83, confidentiality: "public" })],
        enabled: true,
        busyAction: null,
        onDecide: () => {},
      }),
    );
    expect(publicHtml).not.toContain('data-action-card-private="83"');
  });

  it("replaces Контраргумент (Foil) with На что обратить внимание and compacts empty high-risk notice", () => {
    const withFoilHtml = renderToStaticMarkup(
      React.createElement(ChatActionCardList, {
        cards: [makeActionCard({ id: 91, risk_level: "high" })],
        enabled: true,
        busyAction: null,
        onDecide: () => {},
      }),
    );
    expect(withFoilHtml).toContain('data-action-card-foil="91"');
    expect(withFoilHtml).toContain("На что обратить внимание");
    expect(withFoilHtml).toContain(
      "Убедитесь, что миграционный путь старого формата больше не используется.",
    );
    expect(withFoilHtml).not.toContain("Контраргумент (Foil)");
    expect(withFoilHtml).not.toContain("FOIL");

    const emptyHighFoilHtml = renderToStaticMarkup(
      React.createElement(ChatActionCardList, {
        cards: [makeActionCard({ id: 92, risk_level: "high", foil: "   " })],
        enabled: true,
        busyAction: null,
        onDecide: () => {},
      }),
    );
    expect(emptyHighFoilHtml).toContain('data-action-card-foil="92"');
    expect(emptyHighFoilHtml).toContain("Высокий риск");
    expect(emptyHighFoilHtml).not.toContain("Контраргумент (Foil)");
    expect(emptyHighFoilHtml).not.toContain("На что обратить внимание");
  });

  it("renders scannable phase labels, separated arguments, and crisp failure highlights in CoordinatorLogViewerView", () => {
    const lines = [
      '{"type":"assistant","message":{"content":[{"type":"tool_use","name":"read_file","input":{"path":"web/src/app.tsx"}}]}}',
      '{"type":"assistant","message":{"content":[{"type":"tool_use","name":"edit_file","input":{"path":"web/src/app.tsx"}}]}}',
      '{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"bun test web/test/app.test.tsx"}}]}}',
      '{"type":"item.completed","item":{"type":"command_execution","command":"go test ./...","exit_code":1}}',
    ].join("\n");

    const html = renderToStaticMarkup(
      React.createElement(CoordinatorLogViewerView, {
        dispatch: makeDispatch({ id: 701, status: "running" }),
        logData: { dispatch_id: 701, status: "running", lines },
        loading: false,
        error: null,
        initialViewMode: "readable",
        onReload: () => {},
      }),
    );

    expect(html).toContain('data-log-phase="read"');
    expect(html).toContain("Чтение");
    expect(html).toContain('data-log-phase="edit"');
    expect(html).toContain("Правка");
    expect(html).toContain('data-log-phase="test"');
    expect(html).toContain("Тест");
    expect(html).toContain('data-log-phase="error"');
    expect(html).toContain('data-log-step-args="true"');
    expect(html).toContain("border-danger-fg/80");
  });
});
