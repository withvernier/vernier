import { describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import type { PlanPreflightWarning } from "@/api/generated/model";
import type { DeskTaskItem } from "@/api/use-desk-data";
import { PlanMergeWarnings } from "@/features/desk/components/plan-merge-warnings";
import type { DeskNavigator } from "@/lib/nav-graph";
import type { StreamEntity } from "@/lib/stream-items";
import { EntitySheet } from "./entity-sheet";
import { SpecSheet } from "./plan-sheet";
import type { EntitySheetProps } from "./use-entity-sheet";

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
