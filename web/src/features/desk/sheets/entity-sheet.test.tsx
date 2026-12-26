import { afterEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import type { PlanPreflightWarning } from "@/api/generated/model";
import type { DeskTaskItem } from "@/api/use-desk-data";
import { PlanMergeWarnings } from "@/features/desk/components/plan-merge-warnings";
import { LEVEL_COLOR } from "@/lib/color-coding";
import { getLocale, setLocale } from "@/lib/i18n";
import type { DeskNavigator } from "@/lib/nav-graph";
import { entityStateMeta, type StreamEntity } from "@/lib/stream-items";
import { EntitySheet } from "./entity-sheet";
import {
  EntitySheetHeader,
  shouldShowHeaderRiskChip,
} from "./entity-sheet-header";
import { SpecSheet } from "./plan-sheet";
import type { EntitySheetProps } from "./use-entity-sheet";

const INITIAL_LOCALE = getLocale();
afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

const noopNav: DeskNavigator = {
  openTask: () => {},
  openTaskThread: () => {},
  openReview: () => {},
  openKnowledge: () => {},
};

const sampleWarning: PlanPreflightWarning = {
  code: "merge_check_unavailable",
  part: "R2",
  path: "~/.vernier/merge-checks/local-test.json",
  message: "Для сценария «bun --cwd web test» нужна разрешённая команда L4.",
  suggestion:
    "Проверьте точное имя сценария в локальной настройке проекта или VRN_MERGE_CHECKS.",
};

function makeTaskItem(overrides: Partial<DeskTaskItem> = {}): DeskTaskItem {
  return {
    id: "task-538",
    code: "VRN-538",
    number: 538,
    title: "P0: L4 preflight warnings",
    kind: "work",
    parent: null,
    state: "plan_review",
    branch: "main",
    risk: "high",
    parts: [
      {
        key: "R2",
        text: "Показать баннер на карточке EntitySheet",
        state: "missing",
        paths: ["web/src/features/desk/sheets/entity-sheet.tsx"],
        requiredChecks: ["bun --cwd web test"],
      },
    ],
    runs: [],
    inputChecks: [],
    letters: [],
    history: [],
    ...overrides,
  };
}

function makeEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  const taskItem = overrides.taskItem ?? makeTaskItem();
  return {
    id: "VRN-538",
    code: "VRN-538",
    number: 538,
    title: "P0: L4 preflight warnings",
    kind: "work",
    level: "L2",
    risk: "high",
    riskReason: "План на согласовании",
    origin: "internal",
    isPending: true,
    state: "plan_review",
    unread: true,
    time: "17:00",
    author: "Агент",
    summary: "Вынести PlanMergeWarnings на EntitySheet",
    branch: "main",
    parentTaskId: null,
    paths: ["web/src/features/desk/sheets/entity-sheet.tsx"],
    unblocks: [],
    openspecFiles: [],
    parts: taskItem.parts,
    runs: [],
    inputChecks: [],
    history: [],
    letters: [],
    timeline: [],
    markdownBody: "",
    taskItem,
    hasConversation: false,
    hasDiff: false,
    ...overrides,
  };
}

function makeEntitySheetProps(entity: StreamEntity): EntitySheetProps {
  return {
    entity,
    allEntities: [entity],
    remarks: [],
    replyTargetId: null,
    diffOpen: false,
    specOpen: false,
    nav: noopNav,
    canClose: true,
    onOpenDiffSheet: () => {},
    onOpenSpecSheet: () => {},
    onCloseSheet: () => {},
    onOpenRelatedTask: () => {},
    onSelectReplyTarget: () => {},
    onQuoteToReply: () => {},
    onAddTextRemark: () => {},
    onUpdateRemark: () => {},
    onDeleteRemark: () => {},
    onAnswerQuestion: () => {},
    onDecideCritical: () => {},
    onOpenReturnDialog: () => {},
    onOpenCloseDialog: () => {},
  };
}

describe("PlanMergeWarnings on EntitySheet and SpecSheet", () => {
  it("renders merge check warnings banner on EntitySheet in plan_review state", () => {
    const entity = makeEntity({
      state: "plan_review",
      taskItem: makeTaskItem({
        state: "plan_review",
        mergeCheckWarnings: [sampleWarning],
      }),
    });

    const html = renderToStaticMarkup(
      React.createElement(EntitySheet, makeEntitySheetProps(entity)),
    );

    expect(html).toContain('data-entity-plan-merge-warnings="true"');
    expect(html).toContain('data-plan-merge-warnings="true"');
    expect(html).toContain("Проверки перед слиянием");
    expect(html).toContain("R2");
    expect(html).toContain(sampleWarning.message);
    expect(html).toContain(sampleWarning.path);
  });

  it("renders merge check warnings banner on EntitySheet in proposal state", () => {
    const entity = makeEntity({
      state: "proposal",
      taskItem: makeTaskItem({
        state: "proposal",
        mergeCheckWarnings: [sampleWarning],
      }),
    });

    const html = renderToStaticMarkup(
      React.createElement(EntitySheet, makeEntitySheetProps(entity)),
    );

    expect(html).toContain('data-entity-plan-merge-warnings="true"');
    expect(html).toContain(sampleWarning.message);
  });

  it("does not render merge check warnings banner when warnings array is empty", () => {
    const entity = makeEntity({
      state: "plan_review",
      taskItem: makeTaskItem({
        state: "plan_review",
        mergeCheckWarnings: [],
      }),
    });

    const html = renderToStaticMarkup(
      React.createElement(EntitySheet, makeEntitySheetProps(entity)),
    );

    expect(html).not.toContain('data-entity-plan-merge-warnings="true"');
    expect(html).not.toContain('data-plan-merge-warnings="true"');
  });

  it("does not render merge check warnings banner outside plan approval states", () => {
    const entity = makeEntity({
      state: "results_due",
      isPending: false,
      taskItem: makeTaskItem({
        state: "results_due",
        mergeCheckWarnings: [sampleWarning],
      }),
    });

    const html = renderToStaticMarkup(
      React.createElement(EntitySheet, makeEntitySheetProps(entity)),
    );

    expect(html).not.toContain('data-entity-plan-merge-warnings="true"');
    expect(html).not.toContain('data-plan-merge-warnings="true"');
  });

  it("does not render merge check warnings banner for closed entities", () => {
    const entity = makeEntity({
      state: "plan_review",
      closedStatus: "cancelled",
      taskItem: makeTaskItem({
        state: "plan_review",
        closedStatus: "cancelled",
        mergeCheckWarnings: [sampleWarning],
      }),
    });

    const html = renderToStaticMarkup(
      React.createElement(EntitySheet, makeEntitySheetProps(entity)),
    );

    expect(html).not.toContain('data-entity-plan-merge-warnings="true"');
    expect(html).not.toContain('data-plan-merge-warnings="true"');
  });

  it("reuses PlanMergeWarnings in SpecSheet and uses semantic theme tokens only", () => {
    const entity = makeEntity({
      state: "plan_review",
      taskItem: makeTaskItem({
        state: "plan_review",
        mergeCheckWarnings: [sampleWarning],
      }),
    });

    const specHtml = renderToStaticMarkup(
      React.createElement(SpecSheet, {
        entity,
        allEntities: [entity],
        onAddTextRemark: () => {},
        onQuoteToReply: () => {},
        onOpenDiffSheet: () => {},
        onCloseSheet: () => {},
      }),
    );

    expect(specHtml).toContain('data-plan-merge-warnings="true"');
    expect(specHtml).toContain(sampleWarning.message);

    const bannerHtml = renderToStaticMarkup(
      React.createElement(PlanMergeWarnings, { warnings: [sampleWarning] }),
    );
    expect(bannerHtml).toContain("border-warning-border");
    expect(bannerHtml).toContain("bg-warning-bg");
    expect(bannerHtml).toContain("text-warning-fg");
    expect(bannerHtml).not.toContain("dark:");
  });
});

function renderSheetHeader(entity: StreamEntity): string {
  const noop = () => {};
  return renderToStaticMarkup(
    React.createElement(EntitySheetHeader, {
      entity,
      allEntities: [entity],
      diffOpen: false,
      specOpen: false,
      canClose: true,
      onOpenDiffSheet: noop,
      onOpenSpecSheet: noop,
      onOpenRelatedTask: noop,
      onCloseSheet: noop,
      onOpenCloseDialog: noop,
      lc: LEVEL_COLOR[entity.level],
      meta: entityStateMeta(entity),
      hasSpecOrPlan: false,
    }),
  );
}

describe("EntitySheetHeader quiet precision (VRN-1229 R2)", () => {
  it("removes A1..A4 codes from visible status pills while keeping gate codes in title tooltips", () => {
    setLocale("ru", { persist: false, notifyBridge: false });

    const l1Html = renderSheetHeader(
      makeEntity({ level: "L1", kind: "question", state: "awaiting_answer", risk: "low" }),
    );
    expect(l1Html).toContain(">Нужен ответ<");
    expect(l1Html).not.toContain(">A1 ·");
    expect(l1Html).toContain('title="A1 · Ответ"');

    const planHtml = renderSheetHeader(
      makeEntity({ level: "L2", state: "plan_review", risk: "low" }),
    );
    expect(planHtml).toContain(">План<");
    expect(planHtml).not.toContain(">A2 ·");
    expect(planHtml).toContain('title="A2 · План"');

    const singlePartReview = renderSheetHeader(
      makeEntity({
        level: "L2",
        state: "review_due",
        part: "R1",
        risk: "low",
        parts: [{ key: "R1", text: "Single", state: "review", paths: [], requiredChecks: [] }],
        liveRef: { taskId: "task-538", requestId: 11, partKey: "R1" },
      }),
    );
    expect(singlePartReview).toContain(">Приёмка<");
    expect(singlePartReview).not.toContain(">Приёмка R1<");
    expect(singlePartReview).toContain('title="A2 · Приёмка R1"');

    const multiPartReview = renderSheetHeader(
      makeEntity({
        level: "L2",
        state: "review_due",
        part: "R2",
        risk: "low",
        parts: [
          { key: "R1", text: "First", state: "accepted", paths: [], requiredChecks: [] },
          { key: "R2", text: "Second", state: "review", paths: [], requiredChecks: [] },
        ],
        liveRef: { taskId: "task-538", requestId: 12, partKey: "R2" },
      }),
    );
    expect(multiPartReview).toContain(">Приёмка R2<");
    expect(multiPartReview).not.toContain(">A2 ·");
    expect(multiPartReview).toContain('title="A2 · Приёмка R2"');

    const l3Html = renderSheetHeader(
      makeEntity({ level: "L3", state: "results_due", risk: "low" }),
    );
    expect(l3Html).toContain(">Требует подтверждения<");
    expect(l3Html).not.toContain(">A3 ·");
    expect(l3Html).toContain('title="A3 · Критично"');

    const l4ReadyHtml = renderSheetHeader(
      makeEntity({
        level: "L4",
        kind: "merge",
        state: "merge_due",
        risk: "low",
        liveRef: {
          taskId: "task-538",
          merge: { repo: "vernier", target: "main", sha: "a".repeat(40), commits: ["a".repeat(40)], tasks: ["VRN-538"], canMerge: true },
        },
      }),
    );
    expect(l4ReadyHtml).toContain(">Готово к слиянию<");
    expect(l4ReadyHtml).toContain('title="A4 · Готово к слиянию"');

    const l4BlockedHtml = renderSheetHeader(
      makeEntity({
        level: "L4",
        kind: "merge",
        state: "merge_due",
        risk: "low",
        liveRef: {
          taskId: "task-538",
          merge: { repo: "vernier", target: "main", sha: "a".repeat(40), commits: ["a".repeat(40)], tasks: ["VRN-538"], canMerge: false, mergeBlocked: "Conflict" },
        },
      }),
    );
    expect(l4BlockedHtml).toContain(">Слияние · блок<");
    expect(l4BlockedHtml).not.toContain(">A4 ·");
    expect(l4BlockedHtml).toContain('title="A4 · Блок"');
  });

  it("hides low-risk chip when checks are green and shows it for medium/high risk or failing checks", () => {
    const cleanLow = makeEntity({
      risk: "low",
      parts: [{ key: "R1", text: "Done", state: "review", paths: [], requiredChecks: [], testGuardPassed: true }],
    });
    expect(shouldShowHeaderRiskChip(cleanLow)).toBe(false);
    expect(renderSheetHeader(cleanLow)).not.toContain("data-risk-chip");

    const mediumRisk = makeEntity({ risk: "medium" });
    expect(shouldShowHeaderRiskChip(mediumRisk)).toBe(true);
    expect(renderSheetHeader(mediumRisk)).toContain('data-risk-chip="medium"');

    const highRisk = makeEntity({ risk: "high" });
    expect(shouldShowHeaderRiskChip(highRisk)).toBe(true);
    expect(renderSheetHeader(highRisk)).toContain('data-risk-chip="high"');

    const lowWithFailedGuard = makeEntity({
      risk: "low",
      parts: [{ key: "R1", text: "Guard fail", state: "review", paths: [], requiredChecks: [], testGuardPassed: false }],
    });
    expect(shouldShowHeaderRiskChip(lowWithFailedGuard)).toBe(true);
    expect(renderSheetHeader(lowWithFailedGuard)).toContain('data-risk-chip="low"');

    const lowWithSkippedEvidence = makeEntity({
      risk: "low",
      liveRef: {
        taskId: "task-538",
        evidence: [{ scenario: "unit", required: true, status: "skipped" }],
      },
    });
    expect(shouldShowHeaderRiskChip(lowWithSkippedEvidence)).toBe(true);
    expect(renderSheetHeader(lowWithSkippedEvidence)).toContain('data-risk-chip="low"');

    const calmMetaHtml = renderSheetHeader(
      makeEntity({ risk: "low", authorityTag: "Owner", sessionMode: "pair" }),
    );
    expect(calmMetaHtml).toContain('data-header-meta="channel"');
    expect(calmMetaHtml).toContain("Owner");
    expect(calmMetaHtml).toContain('data-session-mode="pair"');
  });
});
