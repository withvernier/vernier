import { describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { CoordinatorActionCards } from "./coordinator-action-cards";
import { DispatchCardRow } from "./coordinator-dispatch-list";
import type {
  CoordinatorActionCardView,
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

function renderDispatch(
  dispatch: Dispatch,
  extra: Partial<React.ComponentProps<typeof DispatchCardRow>> = {},
): string {
  const noop = () => {};
  return renderToStaticMarkup(
    React.createElement(DispatchCardRow, {
      dispatch,
      selected: false,
      runners: makeRunners(),
      fallbackProfile: "agy",
      busyAction: null,
      enabled: true,
      nowMs: Date.parse("2026-12-16T18:15:00Z"),
      onSelect: noop,
      onOpenTask: noop,
      onApproveOne: noop,
      onSkipOne: noop,
      onResumeOne: noop,
      onStopOne: noop,
      onRetryOne: noop,
      ...extra,
    }),
  );
}

describe("Compact DispatchCardRow redesign", () => {
  it("renders header actions inline, P0 title chip, collapsed paths chip, tooltip session, and 1-line error", () => {
    const html = renderDispatch(makeDispatch());

    expect(html).toContain('data-coordinator-dispatch="422"');
    expect(html).toContain('data-dispatch-status="stopped"');
    expect(html).toContain("flex items-center justify-between gap-2");
    expect(html).toContain('data-dispatch-resume="422"');
    expect(html).toContain("Продолжить");
    expect(html).toContain('data-dispatch-retry="422"');
    expect(html).toContain("agy · #532");
    expect(html).toContain("сессия conv-agy-session-987654321");
    expect(html).not.toContain(">сессия conv-agy-ses<");

    expect(html).toContain('data-dispatch-priority="P0"');
    expect(html).toContain(
      "Стабилизировать state_digest и Git-проверку Pending",
    );
    expect(html).not.toContain(">P0: Стабилизировать");

    expect(html).toContain('data-dispatch-paths-toggle="422"');
    expect(html).toContain('aria-expanded="false"');
    expect(html).toContain("4 файла · coordinator_chief_cards.go +3");
    expect(html).not.toContain('data-dispatch-paths-list="422"');
    expect(html).toContain("coord/vrn-422-r1-agy");

    expect(html).toContain('data-dispatch-error="422"');
    expect(html).toContain("truncate");
    expect(html).toContain(
      'title="Аварийная остановка оператором · PID 39338 · подробная диагностика сбоя"',
    );
  });

  it("expands full paths list cleanly when paths chip is open and renders Log/Stop for running dispatches", () => {
    const runningHtml = renderDispatch(
      makeDispatch({
        id: 538,
        task_key: "VRN-538",
        task_title: "Вынести L4 preflight на подачу плана",
        priority: 0,
        status: "running",
        provider_session_id: "",
        error_message: "",
      }),
      { initialPathsOpen: true },
    );

    expect(runningHtml).toContain('data-dispatch-log="538"');
    expect(runningHtml).toContain("Лог");
    expect(runningHtml).toContain('data-dispatch-stop="538"');
    expect(runningHtml).toContain('data-dispatch-priority="P0"');
    expect(runningHtml).toContain('aria-expanded="true"');
    expect(runningHtml).toContain('data-dispatch-paths-list="538"');
    expect(runningHtml).toContain("internal/desk/coordinator_chief_cards.go");
    expect(runningHtml).toContain("internal/gitcheck/pending_test.go");
    expect(runningHtml).not.toContain('data-dispatch-error="538"');
  });

  it("renders stalled idle badge, pending_confirm approve/skip controls, and singular file count", () => {
    const pendingHtml = renderDispatch(
      makeDispatch({
        id: 601,
        status: "pending_confirm",
        priority: 1,
        task_title: "Обычная задача без P0",
        paths: ["web/src/features/coordinator/coordinator-dispatch-list.tsx"],
        error_message: "",
      }),
    );

    expect(pendingHtml).toContain('data-dispatch-approve="601"');
    expect(pendingHtml).toContain('data-dispatch-skip="601"');
    expect(pendingHtml).not.toContain('data-dispatch-priority="P0"');
    expect(pendingHtml).toContain("1 файл · coordinator-dispatch-list.tsx");
  });
});

describe("CoordinatorActionCards redesign", () => {
  it("uses uniform 1px semantic borders per risk level without border-l-[3px]", () => {
    const highHtml = renderToStaticMarkup(
      React.createElement(CoordinatorActionCards, {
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
      React.createElement(CoordinatorActionCards, {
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
      React.createElement(CoordinatorActionCards, {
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
      React.createElement(CoordinatorActionCards, {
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
      React.createElement(CoordinatorActionCards, {
        cards: [runtimePrivateCard],
        enabled: true,
        busyAction: null,
        onDecide: () => {},
      }),
    );
    expect(byBoolHtml).toContain('data-action-card-private="82"');
    expect(byBoolHtml).toContain("private");

    const publicHtml = renderToStaticMarkup(
      React.createElement(CoordinatorActionCards, {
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
      React.createElement(CoordinatorActionCards, {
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
      React.createElement(CoordinatorActionCards, {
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
});
