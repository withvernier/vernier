import * as bunTest from "bun:test";
import { describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";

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

import type { Integration, MergeBatchRequest } from "@/api/generated/model";
import { overrideGlobals } from "../../../test/with-window";
import {
  BatchMergeCandidateList,
  BatchMergeDialog,
  isPureQueueShrink,
} from "./batch-merge-dialog";
import type { CompatibleMergeBatch } from "./batch-selection";

const HEAD_1 = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa";
const HEAD_2 = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb";
const SHA_A = "1111111111111111111111111111111111111111";
const SHA_B = "2222222222222222222222222222222222222222";
const SHA_C = "3333333333333333333333333333333333333333";
const SHA_D = "4444444444444444444444444444444444444444";

function makeItem(
  source: string,
  sha: string,
  overrides: Partial<Integration> = {},
): Integration {
  return {
    canMerge: true,
    commits: [sha],
    conflicts: [],
    warnings: [],
    mergeBlocked: "",
    repo: "proj-1",
    sha,
    source,
    target: "main",
    targetHead: HEAD_1,
    tasks: ["VRN-1323"],
    updateCheckout: true,
    batchCompatible: true,
    ...overrides,
  };
}

function makeBatch(
  items: Integration[],
  overrides: Partial<CompatibleMergeBatch> = {},
): CompatibleMergeBatch {
  return {
    repo: "proj-1",
    target: "main",
    targetHead: HEAD_1,
    updateCheckout: true,
    items,
    excluded: [],
    dryRunVerified: true,
    ...overrides,
  };
}

function createDialogDomEnv() {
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

  return {
    dom,
    container: dom.window.document.getElementById("root")!,
    cleanup() {
      restore();
      dom.window.close();
    },
  };
}

describe("BatchMergeCandidateList", () => {
  it("does not render the overlapping native title tooltip on dry-run verified banner", () => {
    const batch = makeBatch([
      makeItem("work/vrn-1", SHA_A),
      makeItem("work/vrn-2", SHA_B),
    ]);
    const html = renderToStaticMarkup(
      React.createElement(BatchMergeCandidateList, { batch }),
    );
    expect(html).toContain('data-batch-dryrun-verified="true"');
    expect(html).not.toContain('title="Проверено merge-tree (dry-run)"');
    expect(html).toContain(`main @ ${HEAD_1.slice(0, 7)}`);
  });
});

describe("isPureQueueShrink", () => {
  it("returns true when a neighbor branch merged away and remaining branches kept exact same source and sha", () => {
    const before = makeBatch([
      makeItem("work/vrn-1", SHA_A),
      makeItem("work/vrn-2", SHA_B),
      makeItem("work/vrn-3", SHA_C),
    ]);
    const after = makeBatch(
      [
        makeItem("work/vrn-1", SHA_A, { targetHead: HEAD_2 }),
        makeItem("work/vrn-2", SHA_B, { targetHead: HEAD_2 }),
      ],
      { targetHead: HEAD_2 },
    );
    expect(isPureQueueShrink(before, after)).toBe(true);
  });

  it("returns false when a new branch is added, a sha changes, batch empties, or target/repo differs", () => {
    const before = makeBatch([
      makeItem("work/vrn-1", SHA_A),
      makeItem("work/vrn-2", SHA_B),
      makeItem("work/vrn-3", SHA_C),
    ]);

    const addedBranch = makeBatch([
      makeItem("work/vrn-1", SHA_A),
      makeItem("work/vrn-2", SHA_B),
      makeItem("work/vrn-3", SHA_C),
      makeItem("work/vrn-4", SHA_D),
    ]);
    const swappedWithNew = makeBatch([
      makeItem("work/vrn-1", SHA_A),
      makeItem("work/vrn-4", SHA_D),
    ]);
    const shaMutated = makeBatch([
      makeItem("work/vrn-1", SHA_D),
      makeItem("work/vrn-2", SHA_B),
    ]);
    const emptied = makeBatch([]);
    const sameSize = makeBatch(
      [
        makeItem("work/vrn-1", SHA_A, { targetHead: HEAD_2 }),
        makeItem("work/vrn-2", SHA_B, { targetHead: HEAD_2 }),
        makeItem("work/vrn-3", SHA_C, { targetHead: HEAD_2 }),
      ],
      { targetHead: HEAD_2 },
    );
    const differentTarget = makeBatch(
      [makeItem("work/vrn-1", SHA_A, { target: "release" })],
      { target: "release" },
    );

    expect(isPureQueueShrink(null, before)).toBe(false);
    expect(isPureQueueShrink(before, null)).toBe(false);
    expect(isPureQueueShrink(before, addedBranch)).toBe(false);
    expect(isPureQueueShrink(before, swappedWithNew)).toBe(false);
    expect(isPureQueueShrink(before, shaMutated)).toBe(false);
    expect(isPureQueueShrink(before, emptied)).toBe(false);
    expect(isPureQueueShrink(before, sameSize)).toBe(false);
    expect(isPureQueueShrink(before, differentTarget)).toBe(false);
  });
});

describe("BatchMergeDialog live queue shrink behavior", () => {
  it("auto-accepts pure queue shrink with calm info note and keeps strict gate on added branch or sha change", async () => {
    const env = createDialogDomEnv();
    const qc = new QueryClient();
    const root = createRoot(env.container);

    const renderDialog = async (batch: CompatibleMergeBatch | null) => {
      await React.act(async () => {
        root.render(
          React.createElement(
            QueryClientProvider,
            { client: qc },
            React.createElement(BatchMergeDialog, {
              open: true,
              onOpenChange: () => {},
              batch,
              rev: 100,
              blrdPlan: null,
            }),
          ),
        );
      });
    };

    try {
      const doc = env.dom.window.document;
      const initial = makeBatch([
        makeItem("work/vrn-1", SHA_A),
        makeItem("work/vrn-2", SHA_B),
        makeItem("work/vrn-3", SHA_C),
      ]);
      await renderDialog(initial);

      const confirmBefore = doc.querySelector(
        '[data-batch-merge-confirm="true"]',
      ) as HTMLButtonElement | null;
      expect(confirmBefore).not.toBeNull();
      expect(confirmBefore!.disabled).toBe(false);
      expect(doc.querySelector('[data-queue-review="true"]')).toBeNull();

      // Pure queue shrink: work/vrn-3 already merged into main (targetHead advanced).
      const shrunk = makeBatch(
        [
          makeItem("work/vrn-1", SHA_A, { targetHead: HEAD_2 }),
          makeItem("work/vrn-2", SHA_B, { targetHead: HEAD_2 }),
        ],
        { targetHead: HEAD_2 },
      );
      await renderDialog(shrunk);

      const confirmAfterShrink = doc.querySelector(
        '[data-batch-merge-confirm="true"]',
      ) as HTMLButtonElement | null;
      expect(confirmAfterShrink).not.toBeNull();
      expect(confirmAfterShrink!.disabled).toBe(false);
      expect(doc.querySelector('[data-queue-review="true"]')).toBeNull();

      const shrinkNote = doc.querySelector('[data-batch-queue-shrunk="true"]');
      expect(shrinkNote).not.toBeNull();
      expect(shrinkNote!.textContent).toContain("Уже влиты в main: work/vrn-3");

      // Adding a new unreviewed branch MUST re-trigger the strict QueueChanges approval gate.
      const withNewBranch = makeBatch(
        [
          makeItem("work/vrn-1", SHA_A, { targetHead: HEAD_2 }),
          makeItem("work/vrn-2", SHA_B, { targetHead: HEAD_2 }),
          makeItem("work/vrn-4", SHA_D, { targetHead: HEAD_2 }),
        ],
        { targetHead: HEAD_2 },
      );
      await renderDialog(withNewBranch);

      const confirmAfterAdd = doc.querySelector(
        '[data-batch-merge-confirm="true"]',
      ) as HTMLButtonElement | null;
      expect(confirmAfterAdd).not.toBeNull();
      expect(confirmAfterAdd!.disabled).toBe(true);
      expect(doc.querySelector('[data-queue-review="true"]')).not.toBeNull();
      expect(doc.querySelector('[data-batch-queue-shrunk="true"]')).toBeNull();

      // Mutating a branch SHA (even if queue shrinks) MUST also keep strict QueueChanges gate.
      const shaChanged = makeBatch(
        [makeItem("work/vrn-1", SHA_D, { targetHead: HEAD_2 })],
        { targetHead: HEAD_2 },
      );
      await renderDialog(shaChanged);

      const confirmAfterSha = doc.querySelector(
        '[data-batch-merge-confirm="true"]',
      ) as HTMLButtonElement | null;
      expect(confirmAfterSha).not.toBeNull();
      expect(confirmAfterSha!.disabled).toBe(true);
      expect(doc.querySelector('[data-queue-review="true"]')).not.toBeNull();
    } finally {
      await React.act(async () => {
        root.unmount();
      });
      env.cleanup();
    }
  });
});

describe("BatchMergeDialog cleanupWorktree default and explicit opt-out", () => {
  it("opens with cleanup checkbox checked and submits cleanup_worktree: true by default", async () => {
    const env = createDialogDomEnv();
    const qc = new QueryClient();
    const root = createRoot(env.container);
    const payloads: MergeBatchRequest[] = [];

    try {
      const batch = makeBatch([
        makeItem("work/vrn-1", SHA_A),
        makeItem("work/vrn-2", SHA_B),
      ]);
      await React.act(async () => {
        root.render(
          React.createElement(
            QueryClientProvider,
            { client: qc },
            React.createElement(BatchMergeDialog, {
              open: true,
              onOpenChange: () => {},
              batch,
              rev: 100,
              blrdPlan: null,
              submitMergeBatch: async (payload) => {
                payloads.push(payload);
                return {
                  merged: true,
                  mergedCount: 2,
                  mode: "batch",
                  requestCount: 2,
                  target: "main",
                  targetHead: HEAD_2,
                  verified: true,
                  mergedItems: [],
                };
              },
            }),
          ),
        );
      });

      const doc = env.dom.window.document;
      const checkbox = doc.querySelector(
        'input[type="checkbox"]',
      ) as HTMLInputElement | null;
      expect(checkbox).not.toBeNull();
      expect(checkbox!.checked).toBe(true);

      const confirmBtn = doc.querySelector(
        '[data-batch-merge-confirm="true"]',
      ) as HTMLButtonElement | null;
      expect(confirmBtn).not.toBeNull();

      await React.act(async () => {
        confirmBtn!.click();
      });

      expect(payloads).toHaveLength(1);
      expect(payloads[0]!.cleanup_worktree).toBe(true);
    } finally {
      await React.act(async () => {
        root.unmount();
      });
      env.cleanup();
    }
  });

  it("sends cleanup_worktree: false when operator unchecks the checkbox and resets to true on reopen", async () => {
    const env = createDialogDomEnv();
    const qc = new QueryClient();
    const root = createRoot(env.container);
    const payloads: MergeBatchRequest[] = [];
    const batch = makeBatch([
      makeItem("work/vrn-1", SHA_A),
      makeItem("work/vrn-2", SHA_B),
    ]);

    const renderDialog = async (open: boolean) => {
      await React.act(async () => {
        root.render(
          React.createElement(
            QueryClientProvider,
            { client: qc },
            React.createElement(BatchMergeDialog, {
              open,
              onOpenChange: () => {},
              batch,
              rev: 100,
              blrdPlan: null,
              submitMergeBatch: async (payload) => {
                payloads.push(payload);
                return {
                  merged: true,
                  mergedCount: 2,
                  mode: "batch",
                  requestCount: 2,
                  target: "main",
                  targetHead: HEAD_2,
                  verified: true,
                  mergedItems: [],
                };
              },
            }),
          ),
        );
      });
    };

    try {
      await renderDialog(true);
      const doc = env.dom.window.document;
      const checkbox = doc.querySelector(
        'input[type="checkbox"]',
      ) as HTMLInputElement | null;
      expect(checkbox).not.toBeNull();
      expect(checkbox!.checked).toBe(true);

      await React.act(async () => {
        checkbox!.click();
      });
      expect(checkbox!.checked).toBe(false);

      const confirmBtn = doc.querySelector(
        '[data-batch-merge-confirm="true"]',
      ) as HTMLButtonElement | null;
      expect(confirmBtn).not.toBeNull();

      await React.act(async () => {
        confirmBtn!.click();
      });

      expect(payloads).toHaveLength(1);
      expect(payloads[0]!.cleanup_worktree).toBe(false);

      // Closing and reopening resets cleanup checkbox back to true.
      await renderDialog(false);
      await renderDialog(true);

      const reopenedCheckbox = doc.querySelector(
        'input[type="checkbox"]',
      ) as HTMLInputElement | null;
      expect(reopenedCheckbox).not.toBeNull();
      expect(reopenedCheckbox!.checked).toBe(true);
    } finally {
      await React.act(async () => {
        root.unmount();
      });
      env.cleanup();
    }
  });
});
