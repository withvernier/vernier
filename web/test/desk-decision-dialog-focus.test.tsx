import * as bunTest from "bun:test";
import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot, type Root } from "react-dom/client";

// @base-ui/utils caches `typeof document !== "undefined"` at module evaluation time,
// which freezes useIsoLayoutEffect as a noop when earlier SSR tests load @base-ui first.
const bunMock = (
  bunTest as unknown as {
    mock?: { module: (specifier: string, factory: () => Record<string, unknown>) => void };
  }
).mock;
const runLayoutEffect = React.useLayoutEffect;
bunMock?.module("@base-ui/utils/useIsoLayoutEffect", () => ({
  useIsoLayoutEffect: (effect: React.EffectCallback, deps?: React.DependencyList) => {
    if (typeof document !== "undefined") {
      runLayoutEffect(effect, deps);
    }
  },
}));
import type { Integration } from "@/api/generated/model";
import type { DeskInboxItem } from "@/api/use-desk-data";
import { BatchMergeDialog } from "@/features/desk/batch-merge-dialog";
import type { CompatibleMergeBatch } from "@/features/desk/batch-selection";
import { DeskDecisionDialogs } from "@/features/desk/sliding/desk-decision-dialogs";
import type { SlidingDeskProps } from "@/features/desk/sliding/desk-props";
import type { SlidingDeskState } from "@/features/desk/sliding/use-sliding-desk";
import { t } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { overrideGlobals } from "./with-window";

const SHA_HEAD = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa";
const SHA_A = "1111111111111111111111111111111111111111";
const SHA_B = "2222222222222222222222222222222222222222";

function createDomEnv() {
  const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>", {
    url: "http://127.0.0.1:8791/",
  });
  const raf = (cb: FrameRequestCallback) =>
    setTimeout(() => cb(Date.now()), 0) as unknown as number;
  const caf = (id: number) => clearTimeout(id);
  dom.window.requestAnimationFrame = raf;
  dom.window.cancelAnimationFrame = caf;

  const restore = overrideGlobals({
    window: dom.window,
    document: dom.window.document,
    navigator: dom.window.navigator,
    Window: dom.window.Window,
    Document: dom.window.Document,
    HTMLElement: dom.window.HTMLElement,
    HTMLButtonElement: dom.window.HTMLButtonElement,
    SVGElement: dom.window.SVGElement,
    Node: dom.window.Node,
    Element: dom.window.Element,
    Event: dom.window.Event,
    CustomEvent: dom.window.CustomEvent,
    MouseEvent: dom.window.MouseEvent,
    KeyboardEvent: dom.window.KeyboardEvent,
    FocusEvent: dom.window.FocusEvent,
    MutationObserver: dom.window.MutationObserver,
    ResizeObserver: class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
    getComputedStyle: dom.window.getComputedStyle.bind(dom.window),
    requestAnimationFrame: raf,
    cancelAnimationFrame: caf,
    IS_REACT_ACT_ENVIRONMENT: true,
  });

  const container = dom.window.document.getElementById("root")!;
  return {
    dom,
    container,
    cleanup() {
      restore();
      dom.window.close();
    },
  };
}

async function waitForFocus(
  predicate: () => boolean,
  timeoutMs = 500,
): Promise<void> {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (predicate()) return;
    await new Promise((resolve) => setTimeout(resolve, 10));
  }
}

function makeMergeEntity(): StreamEntity {
  const inboxItem = {
    id: "merge:proj-1:feat/vrn-864",
    task: "VRN-864",
    kind: "merge",
    level: "L4",
    title: "Fix confirmation dialog focus",
    summary: "Merge ready",
    liveRef: {
      merge: {
        repo: "proj-1",
        source: "feat/vrn-864",
        target: "main",
        sha: SHA_A,
        targetHead: SHA_HEAD,
        commits: [SHA_A],
        tasks: ["VRN-864"],
        canMerge: true,
      },
    },
  } as unknown as DeskInboxItem;

  return {
    id: "VRN-864",
    code: "VRN-864",
    number: 864,
    title: "Fix confirmation dialog focus",
    kind: "merge",
    level: "L4",
    risk: "low",
    riskReason: "ok",
    origin: "internal",
    isPending: true,
    state: "merge_due",
    unread: false,
    time: "12:00",
    author: "Agent",
    summary: "Merge ready",
    branch: "feat/vrn-864",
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
    hasConversation: false,
    hasDiff: true,
    inboxItem,
    liveRef: inboxItem.liveRef,
  };
}

function makeDecisionMocks(options: {
  entities: StreamEntity[];
  approveConfirmTarget: SlidingDeskState["approveConfirmTarget"];
  isMutating?: boolean;
  onDecide?: SlidingDeskProps["onDecide"];
  setApproveConfirmTarget?: SlidingDeskState["setApproveConfirmTarget"];
}) {
  const props = {
    entities: options.entities,
    isMutating: options.isMutating ?? false,
    isTaskMerging: false,
    mergingTaskKeys: new Set<string>(),
    onDecide: options.onDecide ?? (() => {}),
  } as unknown as SlidingDeskProps;

  const state = {
    returnTargetCode: null,
    setReturnTargetCode: () => {},
    returnReason: "",
    setReturnReason: () => {},
    returnEntity: undefined,
    returnRemarks: [],
    handleReturnSubmit: () => {},
    approveConfirmTarget: options.approveConfirmTarget,
    setApproveConfirmTarget: options.setApproveConfirmTarget ?? (() => {}),
    isCleanupWorktree: () => false,
    closeTargetCode: null,
    setCloseTargetCode: () => {},
    closeReason: "",
    setCloseReason: () => {},
    closeEntity: undefined,
    handleCloseSubmit: () => {},
  } as unknown as SlidingDeskState;

  return { props, state };
}

function makeBatch(): CompatibleMergeBatch {
  const itemA: Integration = {
    canMerge: true,
    commits: [SHA_A],
    conflicts: [],
    warnings: [],
    mergeBlocked: "",
    repo: "proj-1",
    sha: SHA_A,
    source: "feat/vrn-1",
    target: "main",
    targetHead: SHA_HEAD,
    tasks: ["VRN-1"],
    updateCheckout: true,
  };
  const itemB: Integration = {
    ...itemA,
    sha: SHA_B,
    commits: [SHA_B],
    source: "feat/vrn-2",
    tasks: ["VRN-2"],
  };
  return {
    repo: "proj-1",
    target: "main",
    targetHead: SHA_HEAD,
    updateCheckout: true,
    items: [itemA, itemB],
    excluded: [],
    dryRunVerified: true,
  };
}

describe("confirmation dialog initial focus", () => {
  let root: Root | null = null;
  let env: ReturnType<typeof createDomEnv> | null = null;

  afterEach(async () => {
    if (root) {
      await React.act(async () => {
        root?.unmount();
      });
      root = null;
    }
    env?.cleanup();
    env = null;
  });

  it("focuses the primary confirm button in DeskApproveDialog instead of Cancel and confirms on activation", async () => {
    env = createDomEnv();
    const entity = makeMergeEntity();
    const decisions: Array<{ items: DeskInboxItem[]; decision: "approved" | "returned" }> = [];
    let closedTarget: unknown = "unset";

    const { props, state } = makeDecisionMocks({
      entities: [entity],
      approveConfirmTarget: { entity, reasons: ["Requires manual confirmation"] },
      onDecide: (items, decision) => {
        decisions.push({ items, decision });
      },
      setApproveConfirmTarget: (next) => {
        closedTarget = next;
      },
    });

    root = createRoot(env.container);
    await React.act(async () => {
      root?.render(<DeskDecisionDialogs props={props} state={state} />);
    });

    const doc = env.dom.window.document;
    const confirmBtn = doc.querySelector(
      '[data-approve-confirm="true"]',
    ) as HTMLButtonElement | null;
    expect(confirmBtn).not.toBeNull();
    expect(confirmBtn?.disabled).toBe(false);

    await waitForFocus(() => doc.activeElement === confirmBtn);

    const cancelText = t("common.cancel");
    const cancelBtn = Array.from(doc.querySelectorAll("button")).find(
      (btn) => btn.textContent?.trim() === cancelText,
    );
    expect(cancelBtn).toBeDefined();
    expect(doc.activeElement).toBe(confirmBtn);
    expect(doc.activeElement).not.toBe(cancelBtn);

    await React.act(async () => {
      (doc.activeElement as HTMLButtonElement).click();
    });

    expect(closedTarget).toBeNull();
    expect(decisions).toHaveLength(1);
    expect(decisions[0].decision).toBe("approved");
    expect(decisions[0].items).toEqual([entity.inboxItem!]);
  });

  it("focuses the confirm button in BatchMergeDialog when batch is ready instead of Cancel", async () => {
    env = createDomEnv();
    const qc = new QueryClient();
    const batch = makeBatch();
    let closed = false;

    root = createRoot(env.container);
    await React.act(async () => {
      root?.render(
        <QueryClientProvider client={qc}>
          <BatchMergeDialog
            open
            onOpenChange={(next) => {
              if (!next) closed = true;
            }}
            batch={batch}
            rev={42}
            blrdPlan={null}
          />
        </QueryClientProvider>,
      );
    });

    const doc = env.dom.window.document;
    const confirmBtn = doc.querySelector(
      '[data-batch-merge-confirm="true"]',
    ) as HTMLButtonElement | null;
    expect(confirmBtn).not.toBeNull();
    expect(confirmBtn?.disabled).toBe(false);

    await waitForFocus(() => doc.activeElement === confirmBtn);

    const cancelBtn = Array.from(doc.querySelectorAll("button")).find(
      (btn) => btn.textContent?.trim() === "Отмена",
    );
    expect(cancelBtn).toBeDefined();
    expect(doc.activeElement).toBe(confirmBtn);
    expect(doc.activeElement).not.toBe(cancelBtn);

    const KeyboardEventCtor = env.dom.window.KeyboardEvent;
    await React.act(async () => {
      doc.dispatchEvent(new KeyboardEventCtor("keydown", { key: "Escape", bubbles: true }));
    });
    expect(closed).toBe(true);
  });

  it("renders DeskApproveDialog cleanly without throwing when approval target is unavailable", async () => {
    env = createDomEnv();
    const entity = makeMergeEntity();

    const { props, state } = makeDecisionMocks({
      entities: [],
      approveConfirmTarget: { entity, reasons: ["Stale snapshot"] },
    });

    root = createRoot(env.container);
    await React.act(async () => {
      root?.render(<DeskDecisionDialogs props={props} state={state} />);
    });

    const confirmBtn = env.dom.window.document.querySelector(
      '[data-approve-confirm="true"]',
    ) as HTMLButtonElement | null;
    expect(confirmBtn).not.toBeNull();
    expect(confirmBtn?.disabled).toBe(true);

    await new Promise((resolve) => setTimeout(resolve, 30));
    expect(env.dom.window.document.activeElement).not.toBe(confirmBtn);
  });
});
