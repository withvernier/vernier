import { describe, expect, it } from "bun:test";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import type { DeskInboxItem, DeskTaskItem } from "@/api/use-desk-data";
import {
  canCloseEntityFromProperties,
  EntityPropertiesContent,
} from "@/features/desk/sheets/entity-sheet-header";
import type { StreamEntity } from "@/lib/stream-items";
import type { SlidingDeskProps } from "./desk-props";
import { DeskTaskFooter } from "./desk-task-footer";
import type { DeskPaneActionProps, DeskPaneProps } from "./pane-props";
import type { SlidingDeskState } from "./use-sliding-desk";

const noop = () => {};

function makeTaskItem(overrides: Partial<DeskTaskItem> = {}): DeskTaskItem {
  return {
    id: "group-1393-uuid",
    code: "VRN-1393",
    number: 1393,
    title: "Группа задач",
    kind: "group",
    state: "group",
    branch: "main",
    risk: "low",
    parent: null,
    unblocks: [],
    parts: [],
    runs: [],
    inputChecks: [],
    letters: [],
    history: [],
    ...overrides,
  } as DeskTaskItem;
}

function makeEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return {
    id: "VRN-1393",
    code: "VRN-1393",
    number: 1393,
    title: "Группа задач",
    kind: "group",
    level: "L1",
    risk: "low",
    riskReason: "test",
    origin: "internal",
    isPending: false,
    state: "group",
    unread: false,
    time: "12:00",
    author: "Vernier",
    summary: "Группа задач",
    branch: "main",
    parentTaskId: null,
    paths: [],
    unblocks: [],
    openspecFiles: [],
    parts: [],
    runs: [],
    inputChecks: [],
    history: [],
    letters: [],
    timeline: [],
    markdownBody: "",
    taskItem: makeTaskItem(),
    hasConversation: false,
    hasDiff: false,
    ...overrides,
  };
}

type FooterOverrides = {
  isMutating?: boolean;
  groupProg?: DeskPaneActionProps["groupProg"];
  onFocusSheet?: (sheetId: string) => void;
  setCloseTargetCode?: (code: string | null) => void;
};

function makeFooterArgs(entity: StreamEntity, overrides: FooterOverrides = {}) {
  const props = {
    isMutating: overrides.isMutating ?? false,
    onRefresh: noop,
    onFocusSheet: overrides.onFocusSheet ?? noop,
  } as unknown as SlidingDeskProps;
  const state = {
    requestApprove: noop,
    setReturnTargetCode: noop,
    openComposerFor: noop,
    remarksSheetId: null,
    setRemarksSheetId: noop,
    setCloseTargetCode: overrides.setCloseTargetCode ?? noop,
    handleQuarantineAction: async () => {},
    handleOpenDiscrepancy: noop,
    setReplyTextFor: noop,
    handleUseInPlan: noop,
  } as unknown as SlidingDeskState;
  const pane = {
    sheet: {
      id: `sheet-${entity.code.toLowerCase()}`,
      kind: "entity",
      code: entity.code,
    },
    idx: 1,
    isFocused: true,
    matchedDoc: undefined,
    sheetEntity: entity,
    sheetNav: {} as DeskPaneProps["sheetNav"],
  } as DeskPaneProps;
  const actions: DeskPaneActionProps = {
    sheetRemarks: [],
    showComposer: false,
    diffAlreadyOpen: false,
    specAlreadyOpen: false,
    hasSpecContent: false,
    groupProg: overrides.groupProg ?? null,
  };
  return { props, state, pane, actions };
}

function collectElements(node: React.ReactNode): React.ReactElement[] {
  const found: React.ReactElement[] = [];
  const visit = (cur: React.ReactNode): void => {
    if (
      cur == null ||
      typeof cur === "boolean" ||
      typeof cur === "string" ||
      typeof cur === "number"
    ) {
      return;
    }
    if (Array.isArray(cur)) {
      for (const item of cur) visit(item);
      return;
    }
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

async function clickInDom(element: React.ReactElement, selector: string): Promise<boolean> {
  const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>");
  const saved = new Map<string, PropertyDescriptor | undefined>();
  const globals: Record<string, unknown> = {
    window: dom.window,
    document: dom.window.document,
    HTMLElement: dom.window.HTMLElement,
    SVGElement: dom.window.SVGElement,
    Element: dom.window.Element,
    Node: dom.window.Node,
    navigator: dom.window.navigator,
    IS_REACT_ACT_ENVIRONMENT: true,
  };
  for (const [k, v] of Object.entries(globals)) {
    saved.set(k, Object.getOwnPropertyDescriptor(globalThis, k));
    Object.defineProperty(globalThis, k, { configurable: true, writable: true, value: v });
  }
  const container = dom.window.document.getElementById("root") as HTMLDivElement;
  const root = createRoot(container);
  try {
    await React.act(async () => {
      root.render(element);
    });
    const btn = Array.from(container.querySelectorAll("button")).find((el) =>
      el.textContent?.includes(selector),
    );
    if (!btn) return false;
    await React.act(async () => {
      btn.click();
    });
    return true;
  } finally {
    await React.act(async () => {
      root.unmount();
    });
    for (const [k, d] of saved.entries()) {
      if (d) Object.defineProperty(globalThis, k, d);
      else Reflect.deleteProperty(globalThis, k);
    }
    dom.window.close();
  }
}

describe("EntityPropertiesContent group close button", () => {
  it("shows close button for open groups with task backing and triggers close dialog", async () => {
    const openGroup = makeEntity();
    const liveRefGroup = makeEntity({
      id: "VRN-1394",
      code: "VRN-1394",
      number: 1394,
      taskItem: undefined,
      liveRef: { taskId: "group-1394-uuid" },
    });

    expect(canCloseEntityFromProperties(openGroup)).toBe(true);
    expect(canCloseEntityFromProperties(liveRefGroup)).toBe(true);

    let dialogOpened = 0;
    const propsEl = React.createElement(EntityPropertiesContent, {
      entity: openGroup,
      onOpenSpecSheet: noop,
      onOpenCloseDialog: () => {
        dialogOpened += 1;
      },
    });
    const html = renderToStaticMarkup(propsEl);
    expect(html).toContain("Закрыть задачу VRN-1393");

    const clicked = await clickInDom(propsEl, "Закрыть задачу VRN-1393");
    expect(clicked).toBe(true);
    expect(dialogOpened).toBe(1);
  });

  it("hides close button for closed groups and groups without task backing", () => {
    const cancelledGroup = makeEntity({ closedStatus: "cancelled" });
    const supersededGroup = makeEntity({ closedStatus: "superseded" });
    const unbackedGroup = makeEntity({ taskItem: undefined, liveRef: undefined });

    expect(canCloseEntityFromProperties(cancelledGroup)).toBe(false);
    expect(canCloseEntityFromProperties(supersededGroup)).toBe(false);
    expect(canCloseEntityFromProperties(unbackedGroup)).toBe(false);

    const closedHtml = renderToStaticMarkup(
      React.createElement(EntityPropertiesContent, {
        entity: cancelledGroup,
        onOpenSpecSheet: noop,
        onOpenCloseDialog: noop,
      }),
    );
    expect(closedHtml).not.toContain("Закрыть задачу");
  });

  it("keeps properties close behavior unchanged for regular work tasks", () => {
    const openWork = makeEntity({
      kind: "work",
      state: "in_progress",
      taskItem: makeTaskItem({ kind: "work", state: "in_progress" }),
    });
    const completedWork = makeEntity({
      kind: "work",
      state: "evidence_complete",
      taskItem: makeTaskItem({ kind: "work", state: "evidence_complete" }),
    });
    const closedWork = makeEntity({
      kind: "work",
      state: "in_progress",
      closedStatus: "cancelled",
      taskItem: makeTaskItem({ kind: "work", closedStatus: "cancelled" }),
    });
    const mailItem = makeEntity({
      id: "MAIL-10",
      code: "MAIL-10",
      kind: "review",
      state: "needs_plan",
      taskItem: undefined,
      liveRef: { letterId: 10 },
    });

    expect(canCloseEntityFromProperties(openWork)).toBe(true);
    expect(canCloseEntityFromProperties(completedWork)).toBe(false);
    expect(canCloseEntityFromProperties(closedWork)).toBe(false);
    expect(canCloseEntityFromProperties(mailItem)).toBe(false);
  });
});

describe("DeskTaskFooter group close button", () => {
  it("renders close button in open empty and completed group footers and opens close dialog on click", () => {
    const emptyGroup = makeEntity();
    const focusedSheets: string[] = [];
    const closeTargets: Array<string | null> = [];
    const emptyArgs = makeFooterArgs(emptyGroup, {
      groupProg: null,
      onFocusSheet: (id) => focusedSheets.push(id),
      setCloseTargetCode: (code) => closeTargets.push(code),
    });

    const emptyHtml = renderToStaticMarkup(
      React.createElement(DeskTaskFooter, emptyArgs),
    );
    expect(emptyHtml).toContain("Группа задач");
    expect(emptyHtml).toContain('data-close-task-footer="true"');
    expect(emptyHtml).toContain("Закрыть");
    expect(emptyHtml).toContain("Обновить");

    const closeBtn = collectElements(DeskTaskFooter(emptyArgs)).find(
      (el) =>
        (el.props as Record<string, unknown>)["data-close-task-footer"] ===
        "true",
    );
    expect(closeBtn).toBeDefined();
    expect((closeBtn!.props as { disabled?: boolean }).disabled).toBe(false);
    (closeBtn!.props as { onClick: () => void }).onClick();
    expect(focusedSheets).toEqual(["sheet-vrn-1393"]);
    expect(closeTargets).toEqual(["VRN-1393"]);

    const completedArgs = makeFooterArgs(emptyGroup, {
      groupProg: { done: 3, total: 3, percent: 100 },
    });
    const completedHtml = renderToStaticMarkup(
      React.createElement(DeskTaskFooter, completedArgs),
    );
    expect(completedHtml).toContain("Группа · 3/3 завершено");
    expect(completedHtml).toContain('data-close-task-footer="true"');
    expect(completedHtml).toContain("Закрыть");

    const mutatingHtml = renderToStaticMarkup(
      React.createElement(
        DeskTaskFooter,
        makeFooterArgs(emptyGroup, { isMutating: true }),
      ),
    );
    expect(mutatingHtml).toContain('data-close-task-footer="true"');
    expect(mutatingHtml).toContain('disabled=""');
  });

  it("hides close button in footer for closed groups and unbacked groups", () => {
    const closedGroup = makeEntity({ closedStatus: "cancelled" });
    const closedHtml = renderToStaticMarkup(
      React.createElement(
        DeskTaskFooter,
        makeFooterArgs(closedGroup, {
          groupProg: { done: 2, total: 2, percent: 100 },
        }),
      ),
    );
    expect(closedHtml).toContain("Группа · 2/2 завершено");
    expect(closedHtml).toContain("Обновить");
    expect(closedHtml).not.toContain("data-close-task-footer");
    expect(closedHtml).not.toContain("Закрыть");

    const unbackedGroup = makeEntity({
      taskItem: undefined,
      liveRef: undefined,
    });
    const unbackedHtml = renderToStaticMarkup(
      React.createElement(DeskTaskFooter, makeFooterArgs(unbackedGroup)),
    );
    expect(unbackedHtml).not.toContain("data-close-task-footer");
    expect(unbackedHtml).not.toContain("Закрыть");
  });

  it("preserves regular work task footer behavior", () => {
    const needsPlanWork = makeEntity({
      id: "VRN-501",
      code: "VRN-501",
      number: 501,
      kind: "work",
      state: "needs_plan",
      taskItem: makeTaskItem({ id: "w-501", code: "VRN-501", kind: "work", state: "needs_plan" }),
    });
    const focused: string[] = [];
    const closed: Array<string | null> = [];
    const needsPlanArgs = makeFooterArgs(needsPlanWork, {
      onFocusSheet: (id) => focused.push(id),
      setCloseTargetCode: (code) => closed.push(code),
    });
    const needsPlanHtml = renderToStaticMarkup(
      React.createElement(DeskTaskFooter, needsPlanArgs),
    );
    expect(needsPlanHtml).toContain("Ответить");
    expect(needsPlanHtml).toContain('data-close-task-footer="true"');
    const closeBtn = collectElements(DeskTaskFooter(needsPlanArgs)).find(
      (el) =>
        (el.props as Record<string, unknown>)["data-close-task-footer"] ===
        "true",
    );
    (closeBtn!.props as { onClick: () => void }).onClick();
    expect(focused).toEqual(["sheet-vrn-501"]);
    expect(closed).toEqual(["VRN-501"]);

    const inProgressWork = makeEntity({
      id: "VRN-502",
      code: "VRN-502",
      number: 502,
      kind: "work",
      state: "in_progress",
      taskItem: makeTaskItem({ id: "w-502", code: "VRN-502", kind: "work", state: "in_progress" }),
    });
    const inProgressHtml = renderToStaticMarkup(
      React.createElement(DeskTaskFooter, makeFooterArgs(inProgressWork)),
    );
    expect(inProgressHtml).toContain("Ответить");
    expect(inProgressHtml).not.toContain("data-close-task-footer");

    const pendingReview = makeEntity({
      id: "VRN-503",
      code: "VRN-503",
      number: 503,
      kind: "review",
      level: "L2",
      isPending: true,
      state: "review_due",
      liveRef: { taskId: "w-503", requestId: 99, partKey: "R1" },
      inboxItem: {
        id: "in-503",
        kind: "review",
        title: "Review",
        body: [],
      } as unknown as DeskInboxItem,
      taskItem: makeTaskItem({ id: "w-503", code: "VRN-503", kind: "work", state: "review_due" }),
    });
    const reviewHtml = renderToStaticMarkup(
      React.createElement(DeskTaskFooter, makeFooterArgs(pendingReview)),
    );
    expect(reviewHtml).toContain("Принять");
    expect(reviewHtml).toContain("На доработку");
    expect(reviewHtml).not.toContain("data-close-task-footer");
  });
});
