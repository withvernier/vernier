import * as bunTest from "bun:test";
import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot, type Root } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";

// @base-ui/utils caches `typeof document !== "undefined"` at module load time;
// keep layout effects active once JSDOM provides `document` during test execution.
const bunMock = (
  bunTest as unknown as {
    mock?: {
      module: (
        specifier: string,
        factory: () => Record<string, unknown>,
      ) => void;
    };
  }
).mock;
const runLayoutEffect = React.useLayoutEffect;
bunMock?.module("@base-ui/utils/useIsoLayoutEffect", () => ({
  useIsoLayoutEffect: (
    effect: React.EffectCallback,
    deps?: React.DependencyList,
  ) => {
    if (typeof document !== "undefined") {
      runLayoutEffect(effect, deps);
    }
  },
}));

import type { Integration } from "@/api/generated/model";
import type { DeskInboxItem, DeskTaskItem } from "@/api/use-desk-data";
import { t } from "@/lib/i18n";
import { buildStreamEntities, type StreamEntity } from "@/lib/stream-items";
import { DeskDecisionDialogs } from "./desk-decision-dialogs";
import type { SlidingDeskProps } from "./desk-props";
import {
  approveButtonLabel,
  resolveEntityMergeTargets,
} from "./desk-task-footer-logic";
import { useDeskThread } from "./use-desk-thread";
import type { SlidingDeskState } from "./use-sliding-desk";

const SHA_HEAD = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa";
const SHA_R1 = "1111111111111111111111111111111111111111";
const SHA_R2 = "2222222222222222222222222222222222222222";
const SHA_HEAD_OTHER = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb";

function makeTask(overrides: Partial<DeskTaskItem> = {}): DeskTaskItem {
  return {
    id: "task-vrn-969",
    code: "VRN-969",
    number: 969,
    title: "Multi-part feature",
    kind: "work",
    parent: null,
    state: "merge_due",
    branch: "feat/vrn-969-r1",
    risk: "low",
    parts: [],
    runs: [],
    inputChecks: [],
    letters: [],
    history: [],
    ...overrides,
  };
}

function makeMergeInboxItem(
  id: string,
  mergeOverrides: Partial<Integration> = {},
  itemOverrides: Partial<DeskInboxItem> = {},
): DeskInboxItem {
  const merge: Integration = {
    repo: "vernier",
    source: "feat/vrn-969-r1",
    target: "main",
    targetHead: SHA_HEAD,
    sha: SHA_R1,
    commits: [mergeOverrides.sha ?? SHA_R1],
    tasks: ["VRN-969"],
    canMerge: true,
    updateCheckout: false,
    ...mergeOverrides,
  };
  return {
    id,
    task: "VRN-969",
    kind: "merge",
    level: "L4",
    status: "pending",
    risk: "low",
    riskReason: "clean",
    title: "Multi-part feature",
    summary: `Merge ${merge.source ?? ""}`,
    author: "Vernier",
    time: "12:00",
    unread: false,
    branch: merge.source ?? "main",
    commitSha: merge.sha,
    paths: [],
    unblocks: [],
    body: [],
    timeline: [],
    liveRef: {
      taskId: "task-vrn-969",
      merge,
    },
    ...itemOverrides,
  } as DeskInboxItem;
}

function HookProbe<T>({
  run,
  onCapture,
}: {
  run: () => T;
  onCapture: (value: T) => void;
}) {
  onCapture(run());
  return null;
}

function captureHook<T>(run: () => T): T {
  let value: T | undefined;
  renderToStaticMarkup(
    React.createElement(HookProbe<T>, {
      run,
      onCapture: (captured) => {
        value = captured;
      },
    }),
  );
  if (value === undefined) throw new Error("Hook did not return");
  return value;
}

function createDomEnv() {
  const dom = new JSDOM(
    "<!doctype html><html><body><div id='root'></div></body></html>",
    { url: "http://127.0.0.1:8791/" },
  );
  const raf = (cb: FrameRequestCallback) =>
    setTimeout(() => cb(Date.now()), 0) as unknown as number;
  const caf = (id: number) => clearTimeout(id);
  dom.window.requestAnimationFrame = raf;
  dom.window.cancelAnimationFrame = caf;

  const globals: Record<string, unknown> = {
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
  };
  const saved = new Map<string, PropertyDescriptor | undefined>();
  for (const [key, value] of Object.entries(globals)) {
    saved.set(key, Object.getOwnPropertyDescriptor(globalThis, key));
    Object.defineProperty(globalThis, key, {
      value,
      writable: true,
      configurable: true,
    });
  }

  return {
    dom,
    container: dom.window.document.getElementById("root")!,
    cleanup() {
      for (const [key, desc] of saved.entries()) {
        if (desc) Object.defineProperty(globalThis, key, desc);
        else Reflect.deleteProperty(globalThis, key);
      }
      dom.window.close();
    },
  };
}

describe("multi-part merge batching on task cards", () => {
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

  it("collects compatible pending merge items, resolves both targets, and appends count to merge label", () => {
    const task = makeTask();
    const mergeR1 = makeMergeInboxItem("merge-r1", {
      source: "feat/vrn-969-r1",
      sha: SHA_R1,
    });
    const mergeR2 = makeMergeInboxItem("merge-r2", {
      source: "feat/vrn-969-r2",
      sha: SHA_R2,
    });

    const [entity] = buildStreamEntities([task], [mergeR1, mergeR2], []);

    expect(entity.code).toBe("VRN-969");
    expect(entity.inboxItem).toBe(mergeR1);
    expect(entity.pendingMergeItems).toEqual([mergeR1, mergeR2]);
    expect(resolveEntityMergeTargets(entity)).toEqual([mergeR1, mergeR2]);
    expect(approveButtonLabel(entity, false, false, false)).toBe(
      `${t("footer.merge")} (2)`,
    );
    expect(approveButtonLabel(entity, false, false, true)).toBe(
      t("footer.merging"),
    );
    expect(approveButtonLabel(entity, false, true, false)).toBe(
      t("footer.mergeBlocked"),
    );
  });

  it("leaves pendingMergeItems undefined and omits count when task has a single pending merge", () => {
    const task = makeTask();
    const mergeR1 = makeMergeInboxItem("merge-r1", {
      source: "feat/vrn-969-r1",
      sha: SHA_R1,
    });

    const [entity] = buildStreamEntities([task], [mergeR1], []);

    expect(entity.pendingMergeItems).toBeUndefined();
    expect(resolveEntityMergeTargets(entity)).toEqual([mergeR1]);
    expect(approveButtonLabel(entity, false, false, false)).toBe(
      t("footer.merge"),
    );
  });

  it("fails closed when the second merge has warnings, conflicts, mismatched targetHead, or batchCompatible=false", () => {
    const task = makeTask();
    const mergeR1 = makeMergeInboxItem("merge-r1", {
      source: "feat/vrn-969-r1",
      sha: SHA_R1,
    });

    const incompatibleCases: Array<Partial<Integration>> = [
      { source: "feat/vrn-969-r2", sha: SHA_R2, warnings: ["Branch is behind"] },
      { source: "feat/vrn-969-r2", sha: SHA_R2, conflicts: ["web/src/app.tsx"] },
      { source: "feat/vrn-969-r2", sha: SHA_R2, targetHead: SHA_HEAD_OTHER },
      { source: "feat/vrn-969-r2", sha: SHA_R2, batchCompatible: false },
      { source: "feat/vrn-969-r2", sha: SHA_R2, updateCheckout: true },
      { source: "feat/vrn-969-r1", sha: SHA_R2 },
    ];

    for (const badOverride of incompatibleCases) {
      const mergeR2 = makeMergeInboxItem("merge-r2", badOverride);
      const [entity] = buildStreamEntities([task], [mergeR1, mergeR2], []);
      expect(entity.pendingMergeItems).toBeUndefined();
      expect(resolveEntityMergeTargets(entity)).toEqual([mergeR1]);
      expect(approveButtonLabel(entity, false, false, false)).toBe(
        t("footer.merge"),
      );
    }
  });

  it("passes all compatible merge items in a single onDecide call with cleanupWorktree from requestApprove and confirm dialog", async () => {
    const task = makeTask();
    const mergeR1 = makeMergeInboxItem("merge-r1", {
      source: "feat/vrn-969-r1",
      sha: SHA_R1,
    });
    const mergeR2 = makeMergeInboxItem("merge-r2", {
      source: "feat/vrn-969-r2",
      sha: SHA_R2,
    });
    const [entity] = buildStreamEntities([task], [mergeR1, mergeR2], []);

    const directCalls: Array<{
      items: DeskInboxItem[];
      decision: "approved" | "returned";
      reason?: string;
      options?: { cleanupWorktree?: boolean };
    }> = [];
    const queryClient = new QueryClient();
    try {
      const thread = captureHook(() =>
        useDeskThread({
          projectKey: "vernier",
          isMutating: false,
          entities: [entity],
          sheets: [],
          focusedSheetId: "",
          onStackEntitySheet: () => {},
          onStackDiffSheet: () => {},
          onStackSpecSheet: () => {},
          onStackDocSheet: () => {},
          onDecide: (items, decision, reason, options) => {
            directCalls.push({ items, decision, reason, options });
            return true;
          },
          queryClient,
          setComposerSheetId: () => {},
          setRemarksSheetId: () => {},
          setApproveConfirmTarget: () => {},
          setReplyTargetId: () => {},
          setReplyDrafts: () => {},
          setRemarksByCode: () => {},
          remarksByCode: {},
          isCleanupWorktree: (code) => code === "VRN-969",
          composerRef: { current: null },
        }),
      );

      await thread.requestApprove(entity);
      expect(directCalls).toHaveLength(1);
      expect(directCalls[0]).toEqual({
        items: [mergeR1, mergeR2],
        decision: "approved",
        reason: undefined,
        options: { cleanupWorktree: true },
      });
    } finally {
      queryClient.clear();
    }

    env = createDomEnv();
    const confirmCalls: Array<{
      items: DeskInboxItem[];
      decision: "approved" | "returned";
      reason?: string;
      options?: { cleanupWorktree?: boolean };
    }> = [];
    const highRiskEntity: StreamEntity = { ...entity, risk: "high" };
    const props = {
      entities: [highRiskEntity],
      isMutating: false,
      isTaskMerging: false,
      mergingTaskKeys: new Set<string>(),
      onDecide: (
        items: DeskInboxItem[],
        decision: "approved" | "returned",
        reason?: string,
        options?: { cleanupWorktree?: boolean },
      ) => {
        confirmCalls.push({ items, decision, reason, options });
      },
    } as unknown as SlidingDeskProps;
    const state = {
      returnTargetCode: null,
      setReturnTargetCode: () => {},
      returnReason: "",
      setReturnReason: () => {},
      returnEntity: undefined,
      returnRemarks: [],
      handleReturnSubmit: () => {},
      approveConfirmTarget: {
        entity: highRiskEntity,
        reasons: ["High risk confirmation"],
      },
      setApproveConfirmTarget: () => {},
      isCleanupWorktree: (code: string) => code === "VRN-969",
      closeTargetCode: null,
      setCloseTargetCode: () => {},
      closeReason: "",
      setCloseReason: () => {},
      closeEntity: undefined,
      handleCloseSubmit: () => {},
    } as unknown as SlidingDeskState;

    root = createRoot(env.container);
    await React.act(async () => {
      root?.render(React.createElement(DeskDecisionDialogs, { props, state }));
    });

    const confirmBtn = env.dom.window.document.querySelector(
      '[data-approve-confirm="true"]',
    ) as HTMLButtonElement | null;
    expect(confirmBtn).not.toBeNull();
    await React.act(async () => {
      confirmBtn?.click();
    });

    expect(confirmCalls).toHaveLength(1);
    expect(confirmCalls[0]).toEqual({
      items: [mergeR1, mergeR2],
      decision: "approved",
      reason: undefined,
      options: { cleanupWorktree: true },
    });
  });
});
