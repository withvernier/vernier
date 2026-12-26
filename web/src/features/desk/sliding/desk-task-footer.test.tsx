import { describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import type { TaskActionability } from "@/api/desk/actionability";
import type { DeskInboxItem } from "@/api/use-desk-data";
import type { C4Node } from "@/data/mock-desk-types";
import { EntityConversation } from "@/features/desk/sheets/entity-conversation";
import { EntitySheetHeader } from "@/features/desk/sheets/entity-sheet-header";
import { VernierCaliperBar } from "@/features/desk/sheets/vernier-caliper-bar";
import { PrimaryCollisionStrip } from "@/features/desk/sheets/vernier-caliper-sections";
import { LEVEL_COLOR } from "@/lib/color-coding";
import { getLocale, setLocale } from "@/lib/i18n";
import { entityStateMeta, type StreamEntity } from "@/lib/stream-items";
import { computeEntityCalibration } from "@/lib/vernier-insights";
import type { SlidingDeskProps } from "./desk-props";
import {
  DeskTaskFooter,
  disabledApproveTitle,
  scrollToCriticalGate,
  scrollToQuestionOptions,
} from "./desk-task-footer";
import { focusFromPaneMouseDown } from "./render-desk-pane";
import type { DeskPaneActionProps, DeskPaneProps } from "./pane-props";
import type { SlidingDeskState } from "./use-sliding-desk";

function makeInboxItem(overrides: Partial<DeskInboxItem> = {}): DeskInboxItem {
  return { id: "item-1", kind: "question", title: "Уточнение по задаче", body: "Выберите подходящий вариант", ...overrides } as DeskInboxItem;
}

function makeEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return {
    id: "VRN-545", code: "VRN-545", number: 545, title: "Уточнение по L1",
    kind: "review", level: "L2", risk: "low", riskReason: "test", origin: "internal",
    isPending: true, state: "review_due", unread: false, time: "12:00",
    author: "agent", summary: "summary", branch: "vrn-545-r1", parentTaskId: null,
    paths: [], unblocks: [], openspecFiles: [], parts: [], runs: [],
    inputChecks: [], history: [], letters: [], timeline: [], markdownBody: "",
    inboxItem: makeInboxItem({ kind: "review" }), hasConversation: true, hasDiff: false,
    ...overrides,
  };
}

type FooterOverrides = {
  isFocused?: boolean; isMutating?: boolean; isTaskMerging?: boolean;
  mergingTaskKeys?: ReadonlySet<string>; requestApprove?: (e: StreamEntity) => void;
  onDecideCritical?: (item: DeskInboxItem, verdict: "approve" | "return") => void;
  actionability?: TaskActionability; actionabilityRev?: number;
};

function makeFooterArgs(entity: StreamEntity, overrides: FooterOverrides = {}) {
  const noop = () => {};
  const props = { isMutating: overrides.isMutating ?? false, isTaskMerging: overrides.isTaskMerging, mergingTaskKeys: overrides.mergingTaskKeys, onRefresh: noop, onFocusSheet: noop, onDecideCritical: overrides.onDecideCritical } as unknown as SlidingDeskProps;
  const state = { requestApprove: overrides.requestApprove ?? noop, setReturnTargetCode: noop, openComposerFor: noop, remarksSheetId: null, setRemarksSheetId: noop, setCloseTargetCode: noop, handleQuarantineAction: async () => {}, handleOpenDiscrepancy: noop, setReplyTextFor: noop, handleUseInPlan: noop } as unknown as SlidingDeskState;
  const pane = { sheet: { id: `sheet-${entity.code.toLowerCase()}`, kind: "entity", code: entity.code }, idx: 1, isFocused: overrides.isFocused ?? true, matchedDoc: undefined, sheetEntity: entity, sheetNav: {} as DeskPaneProps["sheetNav"] } as DeskPaneProps;
  const actions: DeskPaneActionProps = { sheetRemarks: [], showComposer: false, diffAlreadyOpen: false, specAlreadyOpen: false, hasSpecContent: false, groupProg: null };
  return { props, state, pane, actions, actionability: overrides.actionability, actionabilityRev: overrides.actionabilityRev };
}

const renderFooter = (entity: StreamEntity, overrides?: FooterOverrides) =>
  renderToStaticMarkup(React.createElement(DeskTaskFooter, makeFooterArgs(entity, overrides)));

function renderHeader(e: StreamEntity): string {
  const noop = () => {};
  return renderToStaticMarkup(React.createElement(EntitySheetHeader, { entity: e, allEntities: [e], diffOpen: false, specOpen: false, canClose: true, onOpenDiffSheet: noop, onOpenSpecSheet: noop, onOpenRelatedTask: noop, onCloseSheet: noop, onOpenCloseDialog: noop, lc: LEVEL_COLOR[e.level], meta: entityStateMeta(e), hasSpecOrPlan: false }));
}

function renderCaliper(e: StreamEntity, c4Nodes: C4Node[] = [], calibrated = false): string {
  const baseCal = computeEntityCalibration({ entity: e, allEntities: [e] });
  const noop = () => {};
  return renderToStaticMarkup(React.createElement(VernierCaliperBar, { entity: e, calibration: calibrated ? { ...baseCal, status: "calibrated" } : baseCal, blastRadius: { c4Nodes, boundaries: [] }, hasSpecOrPlan: false, diffOpen: false, specOpen: false, onOpenDiffSheet: noop, onOpenSpecSheet: noop, onOpenRelatedTask: noop }));
}

function renderConversation(entity: StreamEntity): string {
  const noop = () => {};
  return renderToStaticMarkup(React.createElement(EntityConversation, { entity, isMutating: false, remarks: [], replyTargetId: null, onOpenRelatedTask: noop, onSelectReplyTarget: noop, onQuoteToReply: noop, onUpdateRemark: noop, onDeleteRemark: noop, onOpenDiscrepancy: noop, onAnswerQuestion: noop, onDecideCritical: noop, onOpenReturnDialog: noop, progress: null, handleVerifyMessage: noop, handleUseMessageInPlan: noop, handleDisputeMessage: noop, parentEntity: undefined, childEntities: [] }));
}

function collectElements(node: React.ReactNode): React.ReactElement[] {
  const found: React.ReactElement[] = [];
  const visit = (cur: React.ReactNode): void => {
    if (cur == null || typeof cur === "boolean" || typeof cur === "string" || typeof cur === "number") return;
    if (Array.isArray(cur)) { for (const item of cur) visit(item); return; }
    if (!React.isValidElement(cur)) return;
    found.push(cur);
    if (typeof cur.type === "function") {
      visit((cur.type as (p: unknown) => React.ReactNode)(cur.props));
      return;
    }
    visit((cur.props as { children?: React.ReactNode }).children);
  };
  visit(node);
  return found;
}

describe("DeskTaskFooter L1 question options and decision buttons", () => {
  it("replaces disabled Approve with active jump-to-options button for L1 question with options and scrolls/focuses on click", () => {
    const entity = makeEntity({
      kind: "question", level: "L1", inboxItem: makeInboxItem({ kind: "question" }),
      liveRef: { taskId: "task-545", letterId: 651, options: ["Вариант A", "Вариант B", "Вариант C"] },
    });
    let approved = 0;
    const args = makeFooterArgs(entity, { requestApprove: () => { approved += 1; } });
    const html = renderToStaticMarkup(React.createElement(DeskTaskFooter, args));
    expect(html).toContain('data-question-options-jump="true"');
    expect(html).toContain("К вариантам (3)");
    expect(html).not.toContain("Утвердить");
    expect(html).not.toContain('disabled=""');

    const jumpBtn = collectElements(DeskTaskFooter(args)).find(
      (el) => (el.props as Record<string, unknown>)["data-question-options-jump"] === "true",
    );
    expect(jumpBtn).toBeDefined();
    expect((jumpBtn!.props as { disabled?: boolean }).disabled).toBeFalsy();

    const scrollCalls: Array<ScrollIntoViewOptions | boolean | undefined> = [];
    const focusCalls: Array<FocusOptions | undefined> = [];
    const firstOptionBtn = { focus: (opts?: FocusOptions) => { focusCalls.push(opts); } } as unknown as HTMLButtonElement;
    const optionsContainer = {
      scrollIntoView: (opts?: ScrollIntoViewOptions | boolean) => { scrollCalls.push(opts); },
      querySelector: (selector: string) => (selector.includes("button") ? firstOptionBtn : null),
    } as unknown as HTMLElement;
    const sheetContainer = {
      querySelector: (selector: string) => (selector === '[data-slot="question-options"]' ? optionsContainer : null),
    } as unknown as HTMLElement;
    const mockButton = {
      closest: (selector: string) => (selector === "[data-sheet-id]" ? sheetContainer : null),
      parentElement: null,
    } as unknown as HTMLElement;
    (jumpBtn!.props as { onClick: (e: { currentTarget: HTMLElement }) => void }).onClick({ currentTarget: mockButton });
    expect(scrollCalls).toEqual([{ behavior: "smooth", block: "center" }]);
    expect(focusCalls).toEqual([{ preventScroll: true }]);
    expect(approved).toBe(0);
  });

  it("falls back to nearest ancestor containing [data-slot='question-options'] when [data-sheet-id] is absent", () => {
    const scrollCalls: Array<ScrollIntoViewOptions | boolean | undefined> = [];
    let focused = false;
    const optionBtn = { focus: () => { focused = true; } } as unknown as HTMLButtonElement;
    const optionsEl = {
      scrollIntoView: (opts?: ScrollIntoViewOptions | boolean) => { scrollCalls.push(opts); },
      querySelector: () => optionBtn,
    } as unknown as HTMLElement;
    const ancestor = {
      querySelector: (s: string) => (s === '[data-slot="question-options"]' ? optionsEl : null),
      parentElement: null,
    } as unknown as HTMLElement;
    const trigger = { closest: () => null, parentElement: { querySelector: () => null, parentElement: ancestor } } as unknown as HTMLElement;
    expect(scrollToQuestionOptions(trigger)).toBe(true);
    expect(scrollCalls).toEqual([{ behavior: "smooth", block: "center" }]);
    expect(focused).toBe(true);
    expect(scrollToQuestionOptions(null)).toBe(false);
  });

  it("renders data-slot='question-options' in EntityConversation for L1 options", () => {
    const entity = makeEntity({
      kind: "question", level: "L1", inboxItem: makeInboxItem({ kind: "question" }),
      liveRef: { taskId: "task-545", letterId: 651, options: ["Оставить как есть", "Добавить кнопку"] },
    });
    const html = renderConversation(entity);
    expect(html).toContain('data-slot="question-options"');
    expect(html).toContain("Оставить как есть");
    expect(html).toContain("Добавить кнопку");
  });

  it("renders active Approve button for regular review without options", () => {
    const entity = makeEntity({ kind: "review", liveRef: { taskId: "task-545", requestId: 1088, partKey: "R1" } });
    const approved: string[] = [];
    const args = makeFooterArgs(entity, { requestApprove: (e) => approved.push(e.code) });
    const html = renderToStaticMarkup(React.createElement(DeskTaskFooter, args));
    expect(html).toContain("Принять");
    expect(html).not.toContain("Принять R1");
    expect(html).toContain("На доработку");
    expect(html).not.toContain('data-question-options-jump="true"');
    expect(html).not.toContain('disabled=""');

    const multiPart = makeEntity({
      kind: "review",
      parts: [
        { key: "R1", text: "First", state: "review", paths: [], requiredChecks: [] },
        { key: "R2", text: "Second", state: "open", paths: [], requiredChecks: [] },
      ],
      liveRef: { taskId: "task-545", requestId: 1088, partKey: "R1" },
    });
    expect(renderToStaticMarkup(React.createElement(DeskTaskFooter, makeFooterArgs(multiPart)))).toContain("Принять R1");

    const elements = collectElements(DeskTaskFooter(args));
    const approveBtn = elements.find(
      (el) => (el.props as Record<string, unknown>).variant === "primary" && typeof (el.props as Record<string, unknown>).onClick === "function",
    );
    expect(approveBtn).toBeDefined();
    expect((approveBtn!.props as { disabled?: boolean }).disabled).toBe(false);
    (approveBtn!.props as { onClick: () => void }).onClick();
    expect(approved).toEqual(["VRN-545"]);
  });

  it("renders Accept proposal button for internal proposal", () => {
    const entity = makeEntity({
      id: "MAIL-651", code: "MAIL-651", kind: "work", origin: "internal",
      inboxItem: makeInboxItem({ kind: "decision" }), liveRef: { letterId: 651 },
    });
    const html = renderToStaticMarkup(React.createElement(DeskTaskFooter, makeFooterArgs(entity)));
    expect(html).toContain("Принять предложение");
    expect(html).toContain("Отклонить");
    expect(html).not.toContain('disabled=""');
  });

  it("provides clear titles for disabled approve states such as critical, quarantine, and blocked merge", () => {
    const criticalEntity = makeEntity({
      level: "L3", liveRef: { taskId: "task-545", critical: { part: "R1", before: "", change: "—", verdict: null } },
    });
    expect(disabledApproveTitle(criticalEntity)).toBe(
      "Критичное отклонение: примите решение в карточке выше",
    );

    const verdicts: string[] = [];
    const directArgs = makeFooterArgs(criticalEntity, { onDecideCritical: (_item, verdict) => verdicts.push(verdict) });
    const returnTargets: string[] = [];
    directArgs.state.setReturnTargetCode = (code) => { if (code) returnTargets.push(code); };
    const directHtml = renderToStaticMarkup(React.createElement(DeskTaskFooter, directArgs));
    expect(directHtml).toContain("Разрешить");
    expect(directHtml).not.toContain("Разрешить A3");
    expect(directHtml).toContain("Запретить");
    expect(directHtml).not.toContain("Утвердить");
    expect(directHtml).not.toContain('disabled=""');

    const prevLoc = getLocale();
    try {
      setLocale("en", { persist: false, notifyBridge: false });
      const enDirectHtml = renderToStaticMarkup(React.createElement(DeskTaskFooter, directArgs));
      expect(enDirectHtml).toContain("Allow");
      expect(enDirectHtml).not.toContain("Allow A3");
    } finally {
      setLocale(prevLoc, { persist: false, notifyBridge: false });
    }

    const directEls = collectElements(DeskTaskFooter(directArgs));
    const approveL3 = directEls.find((el) => (el.props as Record<string, unknown>)["data-critical-approve"] === "true");
    const rejectL3 = directEls.find((el) => (el.props as Record<string, unknown>)["data-critical-reject"] === "true");
    (approveL3!.props as { onClick: () => void }).onClick();
    (rejectL3!.props as { onClick: () => void }).onClick();
    expect(verdicts).toEqual(["approve"]);
    expect(returnTargets).toEqual([criticalEntity.code]);

    const jumpHtml = renderToStaticMarkup(React.createElement(DeskTaskFooter, makeFooterArgs(criticalEntity)));
    expect(jumpHtml).toContain('data-critical-gate-jump="true"');
    expect(jumpHtml).toContain("К решению");
    expect(jumpHtml).not.toContain("К решению A3");
    expect(jumpHtml).not.toContain('disabled=""');

    let scrolled = false;
    const gateEl = { scrollIntoView: () => { scrolled = true; }, querySelector: () => null } as unknown as HTMLElement;
    const trigger = {
      closest: () => ({ querySelector: (s: string) => (s === '[data-slot="critical-gate"]' ? gateEl : null) }),
      parentElement: null,
    } as unknown as HTMLElement;
    expect(scrollToCriticalGate(trigger)).toBe(true);
    expect(scrolled).toBe(true);

    const convHtml = renderConversation(criticalEntity);
    expect(convHtml).toContain('data-slot="critical-gate"');
    expect(convHtml).not.toContain("По плану");
    expect(convHtml).not.toContain("Отклонение");
    expect(convHtml).not.toContain("В этой задаче пока нет сообщений");
  });

  it("renders L4 blocked merge with primary Return and Слить (блок), L2 plan vs part labels, header pills, and honest caliper", () => {
    expect(disabledApproveTitle(makeEntity({ quarantined: true, liveRef: { letterId: 900 } }))).toBe(
      "Требуется проверка карантина перед утверждением",
    );
    const blockedMergeEntity = makeEntity({
      kind: "merge", level: "L4", inboxItem: makeInboxItem({ kind: "merge" }),
      liveRef: {
        taskId: "task-545",
        merge: {
          repo: "vernier", target: "main", sha: "a".repeat(40), mergeMode: "fast_forward",
          commits: ["a".repeat(40)], tasks: ["VRN-545"], canMerge: false, mergeBlocked: "Ветка отстала от main",
        },
      },
    });
    const mergeHtml = renderToStaticMarkup(React.createElement(DeskTaskFooter, makeFooterArgs(blockedMergeEntity)));
    expect(mergeHtml).toContain('data-return-primary="true"');
    expect(mergeHtml).toContain("На доработку");
    expect(mergeHtml).toContain("Слить (блок)");
    expect(mergeHtml).toContain('title="Ветка отстала от main"');

    const planEntity = makeEntity({ state: "plan_review", level: "L2", part: "R1", liveRef: { taskId: "task-545", requestId: 901 } });
    expect(renderToStaticMarkup(React.createElement(DeskTaskFooter, makeFooterArgs(planEntity)))).toContain("Утвердить план");
    const planHdr = renderHeader(planEntity);
    expect(planHdr).toContain(">План<");
    expect(planHdr).toContain('title="A2 · План"');
    const reviewHdr = renderHeader(makeEntity({ level: "L2", state: "review_due", part: "R1", liveRef: { taskId: "t", requestId: 1, partKey: "R1" } }));
    expect(reviewHdr).toContain(">Приёмка<");
    expect(reviewHdr).toContain('title="A2 · Приёмка R1"');
    const blockedHdr = renderHeader(blockedMergeEntity);
    expect(blockedHdr).toContain(">Слияние · блок<");
    expect(blockedHdr).toContain('title="A4 · Блок"');
    expect(blockedHdr).toContain("text-danger-fg");

    expect(renderCaliper(makeEntity({ id: "MAIL-901", code: "MAIL-901", kind: "work", level: "L1", state: "open", liveRef: { letterId: 901 } }))).toBe("");
    expect(renderCaliper(makeEntity({ isPending: false, state: "needs_plan", parts: [] }))).toBe("");
    expect(renderCaliper(makeEntity({
      isPending: false, state: "evidence_complete", paths: ["web/src/app.tsx"],
      parts: [{ key: "R1", text: "Done", state: "accepted", paths: [], requiredChecks: [] }],
    }))).toBe("");
    const completedHtml = renderCaliper(makeEntity({ isPending: false, state: "evidence_complete", paths: ["web/src/app.tsx"], parts: [] }), [], true);
    expect(completedHtml).toContain("Проверки пройдены");
    expect(completedHtml).toContain('data-calibration-status="calibrated"');
    expect(completedHtml).not.toContain("Не проверено");
  });

  it("applies high-contrast primary CTA, teal C4 pills, subtle code-chip, and hides caliper on cancelled tasks", () => {
    const review = makeEntity({ liveRef: { taskId: "t", requestId: 9, partKey: "R1" } });
    const html = renderToStaticMarkup(React.createElement(DeskTaskFooter, makeFooterArgs(review)));
    expect(html).toContain("bg-primary");
    expect(html).toContain("text-primary-foreground");
    expect(html).toContain("border-primary-foreground/25 bg-primary-foreground/15 text-primary-foreground");
    const quarantined = makeEntity({ quarantined: true, liveRef: { letterId: 90 } });
    expect(renderToStaticMarkup(React.createElement(DeskTaskFooter, makeFooterArgs(quarantined)))).not.toContain("bg-primary");
    expect(renderHeader(review)).toContain("bg-surface-subtle");
    const cancelled = makeEntity({ isPending: false, state: "cancelled", closedStatus: "cancelled" });
    expect(renderCaliper(cancelled)).toBe("");
    const caliperHtml = renderCaliper(makeEntity({ state: "in_progress", parts: [] }), [{ id: "desk", label: "Desk", tech: "Go", layer: "core" }], true);
    expect(caliperHtml).toContain('data-passport-link="c4:desk"');
    expect(caliperHtml).toContain("rounded-md border border-border-subtle bg-surface-subtle/50");
  });

  it("shows explicit spinner, localized Merging label, disabled and aria-busy while L4 merge is in-flight", () => {
    const mergeEntity = makeEntity({
      kind: "merge", level: "L4", inboxItem: makeInboxItem({ kind: "merge" }),
      liveRef: {
        taskId: "task-545",
        merge: {
          repo: "vernier", target: "main", sha: "b".repeat(40), mergeMode: "fast_forward",
          commits: ["b".repeat(40)], tasks: ["VRN-545"], canMerge: true,
        },
      },
    });
    const idleHtml = renderToStaticMarkup(
      React.createElement(DeskTaskFooter, makeFooterArgs(mergeEntity, { isMutating: false })),
    );
    expect(idleHtml).toContain("Слить");
    expect(idleHtml).not.toContain("Слияние…");
    expect(idleHtml).not.toContain("animate-spin");
    expect(idleHtml).not.toContain('aria-busy="true"');

    const pendingArgs = makeFooterArgs(mergeEntity, { isMutating: true });
    const pendingHtml = renderToStaticMarkup(React.createElement(DeskTaskFooter, pendingArgs));
    expect(pendingHtml).toContain("Слияние…");
    expect(pendingHtml).toContain("animate-spin");
    expect(pendingHtml).toContain('aria-busy="true"');
    expect(pendingHtml).toContain('data-merge-pending="true"');
    expect(pendingHtml).toContain('disabled=""');
    expect(pendingHtml).not.toContain(">A</kbd>");

    const pendingBtn = collectElements(DeskTaskFooter(pendingArgs)).find(
      (el) => (el.props as Record<string, unknown>)["data-merge-pending"] === "true",
    );
    expect(pendingBtn).toBeDefined();
    expect((pendingBtn!.props as { disabled?: boolean }).disabled).toBe(true);

    const prevLocale = getLocale();
    try {
      setLocale("en", { persist: false, notifyBridge: false });
      const enPendingHtml = renderToStaticMarkup(React.createElement(DeskTaskFooter, pendingArgs));
      expect(enPendingHtml).toContain("Merging…");
      expect(enPendingHtml).toContain("animate-spin");
      expect(enPendingHtml).toContain('aria-busy="true"');
    } finally {
      setLocale(prevLocale, { persist: false, notifyBridge: false });
    }

    const reviewMutatingHtml = renderToStaticMarkup(React.createElement(
      DeskTaskFooter,
      makeFooterArgs(makeEntity({ liveRef: { taskId: "t", requestId: 9, partKey: "R1" } }), { isMutating: true }),
    ));
    expect(reviewMutatingHtml).toContain("Принять");
    expect(reviewMutatingHtml).not.toContain("Принять R1");
    expect(reviewMutatingHtml).not.toContain("animate-spin");
    expect(reviewMutatingHtml).not.toContain('aria-busy="true"');
  });

  it("separates red collision card from neutral boundaries, omits merge bar, and makes collision row single-click", () => {
    const entity = makeEntity({
      code: "VRN-768", kind: "merge", level: "L4", hasDiff: true,
      liveRef: { taskId: "task-768", merge: { repo: "vernier", target: "main", sha: "c".repeat(40), mergeMode: "fast_forward", commits: ["c".repeat(40)], tasks: ["VRN-768"], canMerge: true } },
    });
    const collision = { id: "c-670", kind: "active_run" as const, aCode: "VRN-768", bCode: "VRN-670", sharedPaths: ["macos/Info.plist"] };
    const html = renderToStaticMarkup(React.createElement(VernierCaliperBar, {
      entity, calibration: { status: "drift", vernierOffset: 1, driftCount: 1, pendingCount: 0, axes: [], activeCollisions: [collision], plannedOverlaps: [] },
      blastRadius: { c4Nodes: [{ id: "macos-shell", label: "macOS Shell", tech: "Swift", layer: "client" }], boundaries: [] },
      hasSpecOrPlan: true, diffOpen: false, specOpen: false, cleanupWorktree: true,
      onOpenDiffSheet: () => {}, onOpenSpecSheet: () => {}, onOpenRelatedTask: () => {}, onOpenPeerDiff: () => {},
    }));
    expect(html).toContain("flex flex-col gap-2");
    expect(html).toContain('data-caliper-card="alert"');
    expect(html).toContain("Коллизия путей");
    expect(html).toContain("Детали");
    expect(html).not.toContain("Сверка");
    expect(html).not.toContain('data-merge-cleanup-worktree="true"');
    expect(html).not.toContain("fast_forward");
    expect(html).not.toContain("Удалить worktree и ветку после слияния");
    const [alertSection, boundariesSection = ""] = html.split("</section>");
    const [visibleAlertCard] = alertSection.split('<div aria-hidden="true"');
    expect(visibleAlertCard).toContain('data-collision-row="VRN-670"');
    expect(visibleAlertCard).toContain("macos/Info.plist");
    expect(visibleAlertCard).toContain('title="macos/Info.plist"');
    expect(visibleAlertCard).not.toContain("Файл");
    expect(visibleAlertCard).not.toContain("Открыть");
    expect(alertSection).not.toContain("macos-shell");
    expect(boundariesSection).toContain('data-caliper-boundaries="true"');
    expect(boundariesSection).toContain("Границы");
    expect(boundariesSection).toContain('data-passport-link="c4:macos-shell"');
    expect(boundariesSection).not.toContain("border-danger-border");
    expect(boundariesSection).not.toContain("bg-danger-bg");
    const opened: string[] = [];
    (PrimaryCollisionStrip({ primaryCollision: collision, primaryPeer: "VRN-670", activeCollisionCount: 1, onOpenRelatedTask: (c) => opened.push(c) }).props as { onClick: () => void }).onClick();
    expect(opened).toEqual(["VRN-670"]);
  });

  it("shows per-task background merge progress and blocks duplicate click without locking other cards", () => {
    const mergeA = makeEntity({
      id: "task-771", code: "VRN-771", kind: "merge", level: "L4",
      inboxItem: makeInboxItem({ kind: "merge" }),
      liveRef: { taskId: "task-771", merge: { repo: "vernier", target: "main", sha: "d".repeat(40), mergeMode: "fast_forward", commits: ["d".repeat(40)], tasks: ["VRN-771"], canMerge: true } },
    });
    const mergeB = makeEntity({
      id: "task-772", code: "VRN-772", kind: "merge", level: "L4",
      inboxItem: makeInboxItem({ kind: "merge" }),
      liveRef: { taskId: "task-772", merge: { repo: "vernier", target: "main", sha: "e".repeat(40), mergeMode: "fast_forward", commits: ["e".repeat(40)], tasks: ["VRN-772"], canMerge: true } },
    });
    const reviewC = makeEntity({
      id: "task-773", code: "VRN-773", kind: "review", level: "L2",
      liveRef: { taskId: "task-773", requestId: 773, partKey: "R1" },
    });
    const mergingSet = new Set(["VRN-771"]);
    const approved: string[] = [];

    const argsA = makeFooterArgs(mergeA, { isMutating: false, mergingTaskKeys: mergingSet, requestApprove: (e) => approved.push(e.code) });
    const htmlA = renderToStaticMarkup(React.createElement(DeskTaskFooter, argsA));
    expect(htmlA).toContain("Слияние…");
    expect(htmlA).toContain("animate-spin");
    expect(htmlA).toContain('aria-busy="true"');
    expect(htmlA).toContain('data-merge-pending="true"');
    expect(htmlA).toContain('disabled=""');
    expect(htmlA).not.toContain(">A</kbd>");
    const btnA = collectElements(DeskTaskFooter(argsA)).find((el) => (el.props as Record<string, unknown>)["data-merge-pending"] === "true");
    expect(btnA).toBeDefined();
    expect((btnA!.props as { disabled?: boolean }).disabled).toBe(true);
    (btnA!.props as { onClick: () => void }).onClick();
    expect(approved).toEqual([]);

    const argsB = makeFooterArgs(mergeB, { isMutating: false, mergingTaskKeys: mergingSet, requestApprove: (e) => approved.push(e.code) });
    const htmlB = renderToStaticMarkup(React.createElement(DeskTaskFooter, argsB));
    expect(htmlB).toContain("Слить");
    const renderSplit = (e: StreamEntity, o: Parameters<typeof makeFooterArgs>[1]) => {
      const a = makeFooterArgs(e, o);
      return renderToStaticMarkup(React.createElement(DeskTaskFooter, { ...a, state: { ...a.state, isCleanupWorktree: () => false, setCleanupWorktreeByCode: () => {} } }));
    };
    const splitPendingHtml = renderSplit(mergeA, { isMutating: false, mergingTaskKeys: mergingSet });
    const [pendingLeft, pendingRight] = (splitPendingHtml.match(/<button[^>]+>/g) ?? []).slice(0, 2);
    for (const c of ["border-primary", "bg-primary", "disabled:opacity-70", "active:scale-100"]) { expect(pendingLeft).toContain(c); expect(pendingRight).toContain(c); }
    expect(pendingLeft).toContain("border-r-0");
    expect(pendingRight).toContain("border-l-primary-foreground/20");
    expect(splitPendingHtml).not.toContain("border-l-border");
    const splitActiveHtml = renderSplit(mergeB, { isMutating: false, mergingTaskKeys: mergingSet });
    expect(splitActiveHtml).toContain("border-l-primary-foreground/20");
    expect(splitActiveHtml).toContain("active:scale-100");
    expect(splitActiveHtml).not.toContain(" border-primary-foreground/20");
    const splitDisabledHtml = renderSplit(mergeB, { isMutating: true, isTaskMerging: false });
    expect(splitDisabledHtml).toContain("border-r-0");
    expect(splitDisabledHtml).toContain("border-l-border");
    expect(splitDisabledHtml).not.toContain("border-l-primary-foreground/20");
    expect(htmlB).not.toContain("Слияние…");
    expect(htmlB).not.toContain("animate-spin");
    expect(htmlB).not.toContain('aria-busy="true"');
    const btnB = collectElements(DeskTaskFooter(argsB)).find(
      (el) => (el.props as Record<string, unknown>).variant === "primary" && typeof (el.props as Record<string, unknown>).onClick === "function",
    );
    expect(btnB).toBeDefined();
    expect((btnB!.props as { disabled?: boolean }).disabled).toBe(false);
    (btnB!.props as { onClick: () => void }).onClick();

    const argsC = makeFooterArgs(reviewC, { isMutating: false, mergingTaskKeys: mergingSet, requestApprove: (e) => approved.push(e.code) });
    const btnC = collectElements(DeskTaskFooter(argsC)).find(
      (el) => (el.props as Record<string, unknown>).variant === "primary" && typeof (el.props as Record<string, unknown>).onClick === "function",
    );
    expect(btnC).toBeDefined();
    expect((btnC!.props as { disabled?: boolean }).disabled).toBe(false);
    (btnC!.props as { onClick: () => void }).onClick();
    expect(approved).toEqual(["VRN-772", "VRN-773"]);

    const directFlagArgs = makeFooterArgs(mergeB, { isMutating: false, isTaskMerging: true, requestApprove: (e) => approved.push(e.code) });
    const directFlagHtml = renderToStaticMarkup(React.createElement(DeskTaskFooter, directFlagArgs));
    expect(directFlagHtml).toContain("Слияние…");
    expect(directFlagHtml).toContain('data-merge-pending="true"');
    expect(directFlagHtml).toContain('disabled=""');
    const explicitFalseHtml = renderToStaticMarkup(
      React.createElement(DeskTaskFooter, makeFooterArgs(mergeB, { isMutating: true, isTaskMerging: false })),
    );
    expect(explicitFalseHtml).toContain("Слить");
    expect(explicitFalseHtml).not.toContain("Слияние…");
    expect(explicitFalseHtml).not.toContain("animate-spin");

    const inboxAliasMerge = makeEntity({
      id: "task-alias", code: "VRN-779", kind: "merge", level: "L4",
      inboxItem: makeInboxItem({ id: "live-merge-alias", task: "VRN-771", kind: "merge" }),
      liveRef: { taskId: "task-alias", merge: { repo: "vernier", target: "main", sha: "f".repeat(40), mergeMode: "fast_forward", commits: ["f".repeat(40)], tasks: ["VRN-771"], canMerge: true } },
    });
    const aliasHtml = renderToStaticMarkup(
      React.createElement(DeskTaskFooter, makeFooterArgs(inboxAliasMerge, { isMutating: false, mergingTaskKeys: mergingSet })),
    );
    expect(aliasHtml).toContain("Слияние…");
    expect(aliasHtml).toContain('data-merge-pending="true"');
  });

  it("hides jump-to-options after answer, keeps Kbd mounted with opacity-0 when unfocused, and skips pane mousedown focus on interactive elements", () => {
    const answered = makeEntity({
      kind: "question", level: "L1", inboxItem: makeInboxItem({ kind: "question" }),
      liveRef: { taskId: "task-545", letterId: 651, options: ["Вариант A", "Вариант B"], answer: "Вариант A" },
    });
    const answeredHtml = renderToStaticMarkup(React.createElement(DeskTaskFooter, makeFooterArgs(answered)));
    expect(answeredHtml).not.toContain('data-question-options-jump="true"');
    expect(answeredHtml).not.toContain("К вариантам");
    expect(answeredHtml).not.toContain("Утвердить");

    const review = makeEntity({ kind: "review", liveRef: { taskId: "task-545", requestId: 1088, partKey: "R1" } });
    const unfocusedApproveHtml = renderToStaticMarkup(React.createElement(DeskTaskFooter, makeFooterArgs(review, { isFocused: false })));
    expect(unfocusedApproveHtml).toContain(">A</kbd>");
    expect(unfocusedApproveHtml).toContain("opacity-0");
    expect(unfocusedApproveHtml).toContain('aria-hidden="true"');

    const replyOnly = makeEntity({ isPending: false, state: "in_progress" });
    const unfocusedReplyHtml = renderToStaticMarkup(React.createElement(DeskTaskFooter, makeFooterArgs(replyOnly, { isFocused: false })));
    expect(unfocusedReplyHtml).toContain(">E</kbd>");
    expect(unfocusedReplyHtml).toContain("opacity-0");
    expect(unfocusedReplyHtml).toContain('aria-hidden="true"');
    const focusedReplyHtml = renderToStaticMarkup(React.createElement(DeskTaskFooter, makeFooterArgs(replyOnly, { isFocused: true })));
    expect(focusedReplyHtml).toContain(">E</kbd>");
    expect(focusedReplyHtml).not.toContain("opacity-0");

    const focusedIds: string[] = [];
    const base = makeFooterArgs(review, { isFocused: false });
    const paneCtx = {
      props: { ...base.props, onFocusSheet: (id: string) => focusedIds.push(`focus:${id}`), onFocusSheetSilent: (id: string) => focusedIds.push(`silent:${id}`) },
      state: { ...base.state, sheetRefs: { current: new Map() } },
      details: base.pane,
    };
    const mkTarget = (tag: "button" | "input" | "a[href]" | "div") =>
      ({
        target: {
          closest: (selector: string) =>
            tag !== "div" && selector.includes(tag) ? {} : null,
        },
      }) as unknown as Pick<React.MouseEvent, "target">;
    focusFromPaneMouseDown(mkTarget("button"), paneCtx, false);
    focusFromPaneMouseDown(mkTarget("input"), paneCtx, false);
    focusFromPaneMouseDown(mkTarget("a[href]"), paneCtx, false);
    expect(focusedIds).toEqual([]);
    focusFromPaneMouseDown(mkTarget("div"), paneCtx, false);
    expect(focusedIds).toEqual(["silent:sheet-vrn-545"]);
  });

  it("integrates ADR-0060 actionability command contract, merge_blocked, and action_scope in DeskTaskFooter", () => {
    const review = makeEntity({ kind: "review", liveRef: { taskId: "task-545", requestId: 1088, partKey: "R1" } });
    const boundActionability: TaskActionability = {
      task_id: "task-545", rev: 50, lifecycle: "open", group: "mine", phase: "review_due",
      action_scope: "desk_operator", primary_part: "R1", reason: "review_pending",
      primary_action: { kind: "review_result", part: "R1", task_id: "task-545", rev: 50 },
      available_actions: [{ kind: "review_result", part: "R1", task_id: "task-545", rev: 50 }],
    };
    const validHtml = renderFooter(review, { actionability: boundActionability, actionabilityRev: 50 });
    expect(validHtml).toContain("Принять");
    expect(validHtml).not.toContain("Принять R1");
    expect(validHtml).not.toContain('disabled=""');
    expect(renderFooter(review, { actionability: boundActionability, actionabilityRev: 51 })).toContain('disabled=""');

    const mergeEntity = makeEntity({
      kind: "merge", level: "L4", inboxItem: makeInboxItem({ kind: "merge" }),
      liveRef: { taskId: "task-545", merge: { repo: "vernier", target: "main", sha: "a".repeat(40), commits: ["a".repeat(40)], tasks: ["VRN-545"], canMerge: true } },
    });
    const mergeBlockedHtml = renderFooter(mergeEntity, {
      actionability: { task_id: "task-545", lifecycle: "open", group: "mine", phase: "merge_due", action_scope: "desk_operator", reason: "merge_blocked", explanation: "Требуется обновление ветки" },
      actionabilityRev: 50,
    });
    expect(mergeBlockedHtml).toContain('data-return-primary="true"');
    expect(mergeBlockedHtml).toContain("Слить (блок)");
    expect(mergeBlockedHtml).toContain('title="Требуется обновление ветки"');

    const workerScopeHtml = renderFooter(review, { actionability: { ...boundActionability, action_scope: "agent_worker" }, actionabilityRev: 50 });
    expect(workerScopeHtml).not.toContain("Принять");
    expect(workerScopeHtml).toContain("Ответить");
  });
});
