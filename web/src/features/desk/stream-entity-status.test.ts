import { afterEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import type { TaskActionability } from "@/api/desk/actionability";
import { resolveNextStepView } from "@/api/desk/card-status";
import { getLocale, setLocale, t } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { StreamEntityRow, type StreamEntityRowProps } from "./stream-entity-row";
import {
  isBlockedMergeRow,
  isMergeDueRow,
  resolveMergeBlockedAlarmReason,
  resolveRowStatusText,
} from "./stream-entity-status";

const INITIAL_LOCALE = getLocale();
const noop = () => {};

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

function makeEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return {
    id: "VRN-1335",
    code: "VRN-1335",
    number: 1335,
    title: "Задача на слияние",
    kind: "work",
    level: "L2",
    risk: "low",
    riskReason: "test",
    origin: "internal",
    isPending: true,
    state: "merge_due",
    unread: false,
    time: "1м",
    author: "Агент",
    summary: "test",
    branch: "work/vrn-1335-r1",
    parentTaskId: null,
    paths: [],
    unblocks: [],
    openspecFiles: [],
    parts: [
      { key: "R1", text: "Part 1", state: "accepted", paths: [], requiredChecks: [] },
      { key: "R2", text: "Part 2", state: "accepted", paths: [], requiredChecks: [] },
    ],
    runs: [],
    inputChecks: [],
    history: [],
    letters: [],
    timeline: [],
    markdownBody: "",
    hasConversation: true,
    hasDiff: true,
    part: "R1",
    liveRef: { taskId: "task-1335", requestId: 901, partKey: "R1" },
    ...overrides,
  };
}

function renderWaitingRow(
  item: StreamEntity,
  actionability?: TaskActionability,
): string {
  return renderToStaticMarkup(
    React.createElement(StreamEntityRow, {
      item,
      variant: "waiting",
      actionability,
      actionabilityRev: 100,
      entities: [item],
      sheets: [],
      activeCollisionsByCode: new Map(),
      batchState: {
        selectionActive: false,
        greenByTaskCode: new Map(),
        selectedIds: new Set(),
        toggleGreenRequests: noop,
      } as unknown as StreamEntityRowProps["batchState"],
      query: "",
      hoveredCodeRef: { current: null },
      onOpenEntity: noop,
      onStackEntity: noop,
    }),
  );
}

describe("VRN-1335 R1: merge_due waiting row status without ready mergePlan", () => {
  it("resolves merge status instead of Приёмка R1 when state is merge_due, level is L2, and liveRef.merge is absent", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const entity = makeEntity({
      level: "L2",
      kind: "review",
      state: "merge_due",
      part: "R1",
      liveRef: { taskId: "task-1335", requestId: 901, partKey: "R1" },
    });

    expect(isMergeDueRow(entity)).toBe(true);
    expect(isBlockedMergeRow(entity, "waiting")).toBe(false);

    const nextStep = resolveNextStepView(entity);
    const status = resolveRowStatusText(entity, "waiting", false, nextStep);
    expect(status).toBe(t("stream.statusMerge"));
    expect(status).not.toContain("Приёмка");

    const html = renderWaitingRow(entity);
    expect(html).toContain(t("stream.statusMerge"));
    expect(html).not.toContain(t("stream.statusReviewPart", { part: "R1" }));
    expect(html).toContain("text-l4-fg");
  });

  it("shows blocked merge status when state is merge_due without mergePlan and actionability indicates external/dependency block", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const entity = makeEntity({
      level: "L2",
      state: "merge_due",
      part: "R1",
      liveRef: { taskId: "task-1335", partKey: "R1" },
    });
    const actionability: TaskActionability = {
      task_id: "task-1335",
      lifecycle: "open",
      group: "mine",
      phase: "merge_due",
      reason: "dependency_blocked",
      blocked_by_task: "VRN-1330",
      blocked_hint: "VRN-1330 (R1), проверка задачи ещё не завершена.",
    };

    expect(isBlockedMergeRow(entity, "waiting", actionability)).toBe(true);
    const nextStep = resolveNextStepView(entity, actionability, 100);
    expect(resolveRowStatusText(entity, "waiting", true, nextStep, actionability)).toBe(
      t("stream.statusMergeBlocked"),
    );
    expect(
      resolveMergeBlockedAlarmReason(entity, true, nextStep, actionability),
    ).toBe("VRN-1330 (R1), проверка задачи ещё не завершена.");

    const html = renderWaitingRow(entity, actionability);
    expect(html).toContain(t("stream.statusMergeBlocked"));
    expect(html).toContain("VRN-1330 (R1), проверка задачи ещё не завершена.");
    expect(html).toContain("text-danger-fg");
    expect(html).not.toContain("Приёмка");
  });

  it("treats non-L4 merge_due row with blocked merge warnings as blocked merge", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const entity = makeEntity({
      level: "L2",
      state: "merge_due",
      liveRef: {
        taskId: "task-1335",
        partKey: "R1",
        merge: {
          repo: "vernier",
          source: "work/vrn-1335-r1",
          target: "main",
          sha: "b".repeat(40),
          commits: ["b".repeat(40)],
          tasks: ["VRN-1335"],
          canMerge: false,
          warnings: ["VRN-1330 (R1), проверка задачи ещё не завершена."],
        },
      },
    });

    expect(isBlockedMergeRow(entity, "waiting")).toBe(true);
    const html = renderWaitingRow(entity);
    expect(html).toContain(t("stream.statusMergeBlocked"));
    expect(html).not.toContain("Приёмка");
  });

  it("keeps standard Приёмка R1 review status for multi-part non-merge review rows", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const reviewEntity = makeEntity({
      level: "L2",
      kind: "review",
      state: "review_due",
      part: "R1",
      liveRef: { taskId: "task-1335", requestId: 901, partKey: "R1" },
    });

    expect(isMergeDueRow(reviewEntity)).toBe(false);
    expect(isBlockedMergeRow(reviewEntity, "waiting")).toBe(false);
    const nextStep = resolveNextStepView(reviewEntity);
    expect(resolveRowStatusText(reviewEntity, "waiting", false, nextStep)).toBe(
      t("stream.statusReviewPart", { part: "R1" }),
    );
  });
});
