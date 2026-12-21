import { describe, expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { buildInitialDemoItems } from "@/api/desk/demo";
import { INITIAL_INBOX_ITEMS } from "@/data/mock-desk";
import {
  getReturnDialogCopy,
  resolveDeskApprovalTarget,
} from "@/features/desk/sliding/desk-decision-dialogs";
import { DeskPaneBody } from "@/features/desk/sliding/desk-pane-body";
import { DeskPaneFooter } from "@/features/desk/sliding/desk-pane-footer";
import type { SlidingDeskProps } from "@/features/desk/sliding/desk-props";
import type { DeskPaneActionProps, DeskPaneProps } from "@/features/desk/sliding/pane-props";
import { renderDeskPane } from "@/features/desk/sliding/render-desk-pane";
import { submitCloseEntity } from "@/features/desk/sliding/use-desk-controls";
import type { SlidingDeskState } from "@/features/desk/sliding/use-sliding-desk";
import { buildRealityGraph } from "@/lib/reality-graph";
import type { StreamEntity } from "@/lib/stream-items";

function makeEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return {
    id: "task-1", code: "VRN-1", number: 1, title: "Test task", kind: "work", level: "L2",
    risk: "low", riskReason: "", origin: "internal", isPending: true, state: "needs_plan",
    unread: false, time: "", author: "", summary: "", branch: "", parentTaskId: null,
    paths: [], unblocks: [], openspecFiles: [], parts: [], runs: [], inputChecks: [],
    history: [], letters: [], timeline: [], markdownBody: "", hasConversation: false, hasDiff: true,
    inboxItem: buildInitialDemoItems(INITIAL_INBOX_ITEMS.slice(0, 1))[0],
    ...overrides,
  };
}

function paneFixture(
  kind: "entity" | "diff" | "spec",
  sheetEntity: StreamEntity | undefined,
  actions: Partial<DeskPaneActionProps> = {},
) {
  const sheet = { id: `${kind}:VRN-1`, kind, code: "VRN-1" };
  const entities = sheetEntity ? [sheetEntity] : [];
  const props = {
    entities, docs: [], sheets: [sheet], isMutating: false,
    realityGraph: buildRealityGraph({ entities, docs: [] }),
    onRefresh() {}, onStackDiffSheet() {}, onStackSpecSheet() {}, onStackDocSheet() {},
  } as unknown as SlidingDeskProps;
  const state = {
    collapsedIds: new Set<string>(), trackWidth: 1200, focusedSheet: sheet,
    customWidths: {}, stickyLefts: [0], remarksByCode: {}, previousByCode: {},
    draggingSheet: null, didDragSpineRef: { current: false }, remarksSheetId: null,
    flowSyncRef: { current: null }, sheetRefs: { current: new Map() },
    isCleanupWorktree: () => false,
  } as unknown as SlidingDeskState;
  const pane: DeskPaneProps = {
    sheet, idx: 0, isFocused: true, matchedDoc: undefined, sheetEntity,
    sheetNav: { openTask() {}, openTaskThread() {}, openReview() {}, openKnowledge() {} },
  };
  return {
    props, state, pane,
    actions: { sheetRemarks: [], showComposer: false, diffAlreadyOpen: false, specAlreadyOpen: false,
      hasSpecContent: true, groupProg: null, ...actions } satisfies DeskPaneActionProps,
  };
}

describe("Sliding Desk pane switches", () => {
  it("uses a missing entity pane for entity, diff and plan rather than rendering actions for another selection", () => {
    for (const kind of ["entity", "diff", "spec"] as const) {
      const fixture = paneFixture(kind, undefined);
      fixture.props.entities = [makeEntity({ code: "VRN-2" })];
      const body = renderToStaticMarkup(<DeskPaneBody {...fixture} />);
      expect(body).toContain("VRN-1");
      expect(body).toContain("не найд");
      expect(body).not.toContain("VRN-2");
    }
  });

  it("keeps the active pane key and folded/expanded attributes when the same selection changes state", () => {
    const { props, state, pane } = paneFixture("entity", undefined);
    expect(renderToStaticMarkup(renderDeskPane(props, state, pane))).toContain('data-focused="true"');
    state.collapsedIds.add(pane.sheet.id);
    const folded = renderToStaticMarkup(renderDeskPane(props, state, pane));
    expect(folded).toContain('data-sheet-id="entity:VRN-1"');
    expect(folded).toContain('data-collapsed="true"');
    expect(folded).toContain('data-focused="false"');
    expect(folded).not.toContain("не найд");
  });

  it("labels decisions by review kind, suppresses already open navigation, and hides the footer for reply composer", () => {
    const review = makeEntity();
    const diff = paneFixture("diff", review, { specAlreadyOpen: true });
    const spec = paneFixture("spec", review);
    const diffHtml = renderToStaticMarkup(<DeskPaneFooter {...diff} />);
    const specHtml = renderToStaticMarkup(<DeskPaneFooter {...spec} />);
    expect(diffHtml).toContain("Утвердить");
    expect(diffHtml).not.toContain(">План<");
    expect(specHtml).toContain("Утвердить план");
    expect(specHtml).toContain("Дифф");
    expect(renderToStaticMarkup(<DeskPaneFooter {...paneFixture("entity", review, { showComposer: true })} />)).toBe("");
  });

  it("keeps external actions ahead of ordinary decisions except for a pending merge", () => {
    const external = makeEntity({ origin: "external_ai" });
    const externalHtml = renderToStaticMarkup(<DeskPaneFooter {...paneFixture("entity", external)} />);
    expect(externalHtml).toContain("В план / OpenSpec");
    expect(externalHtml).not.toContain("Утвердить");
    const merge = makeEntity({ ...external, kind: "merge", inboxItem: { ...external.inboxItem!, kind: "merge" } });
    const mergeHtml = renderToStaticMarkup(<DeskPaneFooter {...paneFixture("entity", merge)} />);
    expect(mergeHtml).toContain("Слить");
    expect(mergeHtml).not.toContain("В план / OpenSpec");
  });
});

describe("Sliding Desk approval confirmation", () => {
  it("rechecks the selected decision version and eligibility before approval", () => {
    const confirmed = makeEntity({ sha: "original" });
    const target = { entity: confirmed, reasons: ["Review required"] };
    const current = { ...confirmed, summary: "Current author text" };
    expect(resolveDeskApprovalTarget([current], target)).toBe(current);
    expect(resolveDeskApprovalTarget([makeEntity({ sha: "replacement" })], target)).toBe(undefined);
    expect(resolveDeskApprovalTarget([{ ...current, isPending: false }], target)).toBe(undefined);
    expect(resolveDeskApprovalTarget([makeEntity({ code: "VRN-2", sha: "original" })], target)).toBe(undefined);
  });

  it("renders proposal dismiss labels in footer and dialog copy and guards close_task for MAIL items", () => {
    const baseInbox = buildInitialDemoItems(INITIAL_INBOX_ITEMS.slice(0, 1))[0];
    const proposalInbox = {
      ...baseInbox,
      id: "letter-42",
      task: "MAIL-42",
      kind: "review" as const,
      liveRef: { letterId: 42 },
    };
    const mailProposal = makeEntity({
      id: "MAIL-42",
      code: "MAIL-42",
      kind: "review",
      level: "L1",
      state: "needs_plan",
      isPending: true,
      origin: "internal",
      taskItem: undefined,
      liveRef: { letterId: 42 },
      inboxItem: proposalInbox,
    });

    const proposalFooterHtml = renderToStaticMarkup(<DeskPaneFooter {...paneFixture("entity", mailProposal)} />);
    expect(proposalFooterHtml).toContain("Принять предложение");
    expect(proposalFooterHtml).toContain("Отклонить");
    expect(proposalFooterHtml).not.toContain("На доработку");

    const nonPendingMail = { ...mailProposal, isPending: false };
    const nonPendingMailHtml = renderToStaticMarkup(<DeskPaneFooter {...paneFixture("entity", nonPendingMail)} />);
    expect(nonPendingMailHtml).not.toContain("data-close-task-footer");
    expect(nonPendingMailHtml).not.toContain("Закрыть");

    const nonPendingTask = makeEntity({
      isPending: false,
      state: "needs_plan",
      liveRef: { taskId: "task-1-uuid" },
    });
    const nonPendingTaskHtml = renderToStaticMarkup(<DeskPaneFooter {...paneFixture("entity", nonPendingTask)} />);
    expect(nonPendingTaskHtml).toContain('data-close-task-footer="true"');

    const proposalCopy = getReturnDialogCopy(mailProposal, 0);
    expect(proposalCopy.title).toBe("Отклонить предложение MAIL-42");
    expect(proposalCopy.submitLabel).toBe("Отклонить");
    expect(proposalCopy.description).not.toContain("повторной сдачей");

    const proposalWithRemarks = getReturnDialogCopy(mailProposal, 2);
    expect(proposalWithRemarks.description).toContain("вместе с отказом");

    const taskCopy = getReturnDialogCopy(makeEntity({ code: "VRN-7", liveRef: { taskId: "t-7", requestId: 9 } }), 0);
    expect(taskCopy.title).toBe("Вернуть VRN-7 на доработку");
    expect(taskCopy.submitLabel).toBe("Вернуть на доработку");

    // submitCloseEntity never invokes close_task on MAIL without task backing
    let closeTaskCalls = 0;
    let bulkCloseCalls = 0;
    const decideCalls: Array<{ verdict: string; reason?: string }> = [];
    const outcome = submitCloseEntity({
      entity: mailProposal,
      reason: "Не нужно",
      onCloseTask: () => {
        closeTaskCalls += 1;
      },
      onBulkCloseTasks: () => {
        bulkCloseCalls += 1;
      },
      onDecide: async (_items, verdict, reason) => {
        decideCalls.push({ verdict, reason });
        return true;
      },
    });
    expect(outcome).toBe("dismiss");
    expect(closeTaskCalls).toBe(0);
    expect(bulkCloseCalls).toBe(0);
    expect(decideCalls).toEqual([{ verdict: "returned", reason: "Не нужно" }]);

    const orphanOutcome = submitCloseEntity({
      entity: { ...mailProposal, liveRef: undefined, inboxItem: undefined },
      reason: "",
      onCloseTask: () => {
        closeTaskCalls += 1;
      },
      onBulkCloseTasks: () => {
        bulkCloseCalls += 1;
      },
      onDecide: async () => true,
    });
    expect(orphanOutcome).toBe("noop");
    expect(closeTaskCalls).toBe(0);
    expect(bulkCloseCalls).toBe(0);
  });
});
