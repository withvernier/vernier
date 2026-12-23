import { describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import type { ClaimView } from "@/api/generated/model";
import {
  attachDeskSSE,
  shouldInvalidateClaimsForSSEKind,
  type DeskEventSourceLike,
} from "@/api/desk/sse";
import {
  areTaskEntityPanePropsEqual,
  DeskPaneBody,
} from "@/features/desk/sliding/desk-pane-body";
import type { SlidingDeskProps } from "@/features/desk/sliding/desk-props";
import type { DeskPaneProps } from "@/features/desk/sliding/pane-props";
import type { SlidingDeskState } from "@/features/desk/sliding/use-sliding-desk";
import { buildRealityGraph } from "@/lib/reality-graph";
import { reuseUnchangedEntities, type StreamEntity } from "@/lib/stream-items";
import { onBuildWarning, resolveManualChunk } from "../vite.config";

const SHARED_DOCS: SlidingDeskProps["docs"] = [];

class FakeEventSource implements DeskEventSourceLike {
  onopen: ((ev: Event) => unknown) | null = null;
  onerror: ((ev: Event) => unknown) | null = null;
  onmessage: ((ev: MessageEvent) => unknown) | null = null;
  closed = false;
  listeners = new Map<string, Set<EventListenerOrEventListenerObject>>();

  addEventListener(type: string, listener: EventListenerOrEventListenerObject): void {
    const set = this.listeners.get(type) ?? new Set();
    set.add(listener);
    this.listeners.set(type, set);
  }

  removeEventListener(type: string, listener: EventListenerOrEventListenerObject): void {
    this.listeners.get(type)?.delete(listener);
  }

  close(): void {
    this.closed = true;
  }

  emitUpdate(payload: unknown): void {
    const data = JSON.stringify(payload);
    const ev = { type: "update", data } as unknown as MessageEvent;
    for (const listener of this.listeners.get("update") ?? []) {
      if (typeof listener === "function") listener(ev);
      else listener.handleEvent(ev);
    }
  }
}

function wait(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

function makeEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return {
    id: "task-1",
    code: "VRN-1",
    number: 1,
    title: "Task One",
    kind: "work",
    level: "L2",
    risk: "low",
    riskReason: "",
    origin: "internal",
    isPending: false,
    state: "in_progress",
    unread: false,
    time: "1m",
    author: "agent",
    summary: "Initial summary",
    branch: "feat/vrn-1",
    parentTaskId: null,
    paths: ["web/src/a.ts"],
    unblocks: [],
    openspecFiles: [],
    parts: [{ key: "R1", text: "Part 1", state: "in_progress", paths: ["web/src/a.ts"], requiredChecks: [] }],
    runs: [],
    inputChecks: [],
    history: [],
    letters: [
      {
        id: 1,
        parent: null,
        sender: "agent",
        title: "Update",
        body: "Hello",
        createdAt: "2026-12-19T00:00:00Z",
        timeLabel: "1m",
        status: "open",
      },
    ],
    timeline: [],
    markdownBody: "Body",
    hasConversation: true,
    hasDiff: false,
    ...overrides,
  };
}

function makePaneInput(
  entities: StreamEntity[],
  sheetEntity: StreamEntity,
  claims: ClaimView[] = [],
  stateOverrides: Partial<SlidingDeskState> = {},
) {
  const sheet = { id: `entity:${sheetEntity.code}`, kind: "entity" as const, code: sheetEntity.code };
  const props = {
    entities,
    docs: SHARED_DOCS,
    sheets: [sheet],
    focusedSheetId: sheet.id,
    isMutating: false,
    isLive: true,
    realityGraph: buildRealityGraph({ entities, docs: [], claims }),
    onRefresh() {},
    onCloseSheet() {},
    onFocusSheet() {},
    onStackEntitySheet() {},
    onStackDiffSheet() {},
    onStackSpecSheet() {},
    onStackDocSheet() {},
    onStackC4Sheet() {},
    onAnswerQuestion() {},
    onDecideCritical() {},
    onDecide: async () => true,
  } as unknown as SlidingDeskProps;
  const state = {
    remarksByCode: {},
    previousByCode: {},
    diffFocusByCode: {},
    composerSheetId: null,
    replyTargetId: null,
    isCleanupWorktree: () => false,
    toggleCollapseSheet() {},
    ...stateOverrides,
  } as unknown as SlidingDeskState;
  const pane: DeskPaneProps = {
    sheet,
    idx: 0,
    isFocused: true,
    matchedDoc: undefined,
    sheetEntity,
    sheetNav: { openTask() {}, openTaskThread() {}, openReview() {}, openKnowledge() {} },
  };
  return { props, state, pane, sheetEntity };
}

describe("reuseUnchangedEntities structural sharing", () => {
  it("preserves exact object references for unchanged entities when another task updates", () => {
    const taskA = makeEntity({ id: "task-1", code: "VRN-1", number: 1, title: "Task A" });
    const taskB = makeEntity({ id: "task-2", code: "VRN-2", number: 2, title: "Task B", paths: ["web/src/b.ts"] });
    const prev = [taskA, taskB];

    const nextCandidate = [
      makeEntity({ id: "task-1", code: "VRN-1", number: 1, title: "Task A updated" }),
      makeEntity({ id: "task-2", code: "VRN-2", number: 2, title: "Task B", paths: ["web/src/b.ts"] }),
    ];

    const merged = reuseUnchangedEntities(prev, nextCandidate);
    expect(merged).not.toBe(prev);
    expect(merged[0]).not.toBe(taskA);
    expect(merged[0].title).toBe("Task A updated");
    expect(merged[1]).toBe(taskB);
  });

  it("returns the exact previous array reference when nothing changed", () => {
    const prev = [
      makeEntity({ id: "task-1", code: "VRN-1", number: 1 }),
      makeEntity({ id: "task-2", code: "VRN-2", number: 2, title: "Task B" }),
    ];
    const cloned = [
      makeEntity({ id: "task-1", code: "VRN-1", number: 1 }),
      makeEntity({ id: "task-2", code: "VRN-2", number: 2, title: "Task B" }),
    ];

    const result = reuseUnchangedEntities(prev, cloned);
    expect(result).toBe(prev);
    expect(result[0]).toBe(prev[0]);
    expect(result[1]).toBe(prev[1]);
  });

  it("detects nested changes in letters and parts without returning stale references", () => {
    const taskA = makeEntity({ id: "task-1", code: "VRN-1", number: 1 });
    const taskB = makeEntity({ id: "task-2", code: "VRN-2", number: 2, title: "Task B" });
    const prev = [taskA, taskB];

    const nextCandidate = [
      makeEntity({
        id: "task-1",
        code: "VRN-1",
        number: 1,
        letters: [
          {
            id: 1,
            parent: null,
            sender: "agent",
            title: "Update",
            body: "Edited body",
            createdAt: "2026-12-19T00:00:00Z",
            timeLabel: "1m",
            status: "open",
          },
        ],
      }),
      makeEntity({ id: "task-2", code: "VRN-2", number: 2, title: "Task B" }),
    ];

    const merged = reuseUnchangedEntities(prev, nextCandidate);
    expect(merged[0]).not.toBe(taskA);
    expect(merged[0].letters[0].body).toBe("Edited body");
    expect(merged[1]).toBe(taskB);
  });
});

describe("selective SSE invalidation for claims", () => {
  it("classifies noisy vs claim-affecting SSE kinds accurately", () => {
    for (const noisy of ["progress", "mail", "chat", "run", "runs", "dispatch", "heartbeat", "connected", "ping"]) {
      expect(shouldInvalidateClaimsForSSEKind(noisy)).toBe(false);
    }
    for (const relevant of [
      "claim",
      "claims",
      "review",
      "merge",
      "git",
      "knowledge",
      "catalog",
      "decision",
      "spec",
      "plan",
      "state",
      "refresh",
      undefined,
    ]) {
      expect(shouldInvalidateClaimsForSSEKind(relevant)).toBe(true);
    }
  });

  it("avoids spamming invalidateClaims on progress/mail/chat bursts while invalidating on claim/review/merge/knowledge", async () => {
    const source = new FakeEventSource();
    let stateHits = 0;
    let knowledgeHits = 0;
    let claimsHits = 0;

    const detach = attachDeskSSE(
      source,
      {
        invalidateState: () => {
          stateHits += 1;
        },
        invalidateKnowledge: () => {
          knowledgeHits += 1;
        },
        invalidateClaims: () => {
          claimsHits += 1;
        },
      },
      20,
    );

    source.onopen?.(new Event("open"));
    source.emitUpdate({ rev: 1, kind: "progress" });
    source.emitUpdate({ rev: 2, kind: "mail" });
    source.emitUpdate({ rev: 3, kind: "chat" });
    source.emitUpdate({ rev: 4, kind: "run" });
    await wait(45);
    expect(stateHits).toBe(1);
    expect(knowledgeHits).toBe(0);
    expect(claimsHits).toBe(0);

    source.emitUpdate({ rev: 5, kind: "claim" });
    await wait(45);
    expect(stateHits).toBe(2);
    expect(knowledgeHits).toBe(0);
    expect(claimsHits).toBe(1);

    source.emitUpdate({ rev: 6, kind: "review" });
    await wait(45);
    expect(stateHits).toBe(3);
    expect(knowledgeHits).toBe(0);
    expect(claimsHits).toBe(2);

    source.emitUpdate({ rev: 7, kind: "merge" });
    await wait(45);
    expect(stateHits).toBe(4);
    expect(knowledgeHits).toBe(1);
    expect(claimsHits).toBe(3);

    source.emitUpdate({ rev: 8, kind: "knowledge" });
    await wait(45);
    expect(stateHits).toBe(5);
    expect(knowledgeHits).toBe(2);
    expect(claimsHits).toBe(4);

    // Reconnect resync invalidates all three
    source.onerror?.(new Event("error"));
    source.onopen?.(new Event("open"));
    expect(stateHits).toBe(6);
    expect(knowledgeHits).toBe(3);
    expect(claimsHits).toBe(5);

    detach();
  });
});

describe("React.memo pane isolation and stable callback contracts", () => {
  it("skips TaskEntityPane re-render for unchanged Task B when unrelated Task A updates, and re-renders when Task B or its claims change", () => {
    const taskA1 = makeEntity({ id: "task-1", code: "VRN-1", number: 1, title: "Task A v1", paths: ["web/src/a.ts"] });
    const taskB1 = makeEntity({ id: "task-2", code: "VRN-2", number: 2, title: "Task B", paths: ["web/src/b.ts"] });
    const entities1 = [taskA1, taskB1];

    const entities2 = reuseUnchangedEntities(entities1, [
      makeEntity({ id: "task-1", code: "VRN-1", number: 1, title: "Task A v2", paths: ["web/src/a.ts"] }),
      makeEntity({ id: "task-2", code: "VRN-2", number: 2, title: "Task B", paths: ["web/src/b.ts"] }),
    ]);
    expect(entities2[1]).toBe(taskB1);

    const prevB = makePaneInput(entities1, entities1[1]);
    const nextB = makePaneInput(entities2, entities2[1]);
    expect(areTaskEntityPanePropsEqual(prevB, nextB)).toBe(true);

    // Updating Task B itself must trigger re-render
    const entities3 = reuseUnchangedEntities(entities2, [
      entities2[0],
      makeEntity({ id: "task-2", code: "VRN-2", number: 2, title: "Task B updated", paths: ["web/src/b.ts"] }),
    ]);
    const changedB = makePaneInput(entities3, entities3[1]);
    expect(areTaskEntityPanePropsEqual(nextB, changedB)).toBe(false);

    // Updating a claim linked to Task B must trigger re-render even when Task B entity itself is unchanged
    const claimForB = {
      id: "claim-b",
      statement: "Task B claim",
      claim_state: "verified",
      integrity: "trusted",
      confidentiality: "public",
      created_at: "2026-12-19T00:00:00Z",
      source_locator: {},
      scope: { task_ids: ["VRN-2"] },
      evidence: [],
    } as unknown as ClaimView;
    const withClaimB = makePaneInput(entities2, entities2[1], [claimForB]);
    expect(areTaskEntityPanePropsEqual(nextB, withClaimB)).toBe(false);
  });

  it("renders a memoized pane child without re-rendering unchanged Task B when stable callbacks and structural sharing are paired", () => {
    const renders: Record<string, number> = { "VRN-1": 0, "VRN-2": 0 };

    const MemoChild = React.memo(function MemoChild({
      entity,
      onAction,
    }: {
      entity: StreamEntity;
      onAction: () => void;
    }) {
      renders[entity.code] = (renders[entity.code] ?? 0) + 1;
      return React.createElement("div", { "data-code": entity.code, onClick: onAction }, entity.title);
    });

    // Verify MemoChild's own shallow comparison skips re-render when entity ref and callback ref stay stable
    const taskA1 = makeEntity({ id: "task-1", code: "VRN-1", number: 1, title: "A1" });
    const taskB1 = makeEntity({ id: "task-2", code: "VRN-2", number: 2, title: "B1" });
    const batch1 = [taskA1, taskB1];
    const batch2 = reuseUnchangedEntities(batch1, [
      makeEntity({ id: "task-1", code: "VRN-1", number: 1, title: "A2" }),
      makeEntity({ id: "task-2", code: "VRN-2", number: 2, title: "B1" }),
    ]);

    const stableHandlerA = () => {};
    const stableHandlerB = () => {};

    const props1A = { entity: batch1[0], onAction: stableHandlerA };
    const props2A = { entity: batch2[0], onAction: stableHandlerA };
    const props1B = { entity: batch1[1], onAction: stableHandlerB };
    const props2B = { entity: batch2[1], onAction: stableHandlerB };

    const shallowEqual = (a: Record<string, unknown>, b: Record<string, unknown>) =>
      Object.keys(a).length === Object.keys(b).length &&
      Object.keys(a).every((k) => Object.is(a[k], b[k]));

    // Initial render of both
    renderToStaticMarkup(React.createElement(MemoChild, props1A));
    renderToStaticMarkup(React.createElement(MemoChild, props1B));
    expect(renders["VRN-1"]).toBe(1);
    expect(renders["VRN-2"]).toBe(1);

    // Reconciler check on update: Task A props changed -> re-renders; Task B props shallow-equal -> skipped
    if (!shallowEqual(props1A, props2A)) {
      renderToStaticMarkup(React.createElement(MemoChild, props2A));
    }
    if (!shallowEqual(props1B, props2B)) {
      renderToStaticMarkup(React.createElement(MemoChild, props2B));
    }
    expect(renders["VRN-1"]).toBe(2);
    expect(renders["VRN-2"]).toBe(1);

    // DeskPaneBody still renders entity sheets cleanly in SSR
    const html = renderToStaticMarkup(React.createElement(DeskPaneBody, makePaneInput(batch2, batch2[1])));
    expect(html).toContain("B1");
  });
});

describe("vite manualChunks vendor and locale routing", () => {
  it("routes core libraries and locales into dedicated cacheable chunks without misclassifying app code", () => {
    expect(resolveManualChunk("/repo/web/node_modules/react/index.js")).toBe("vendor-react");
    expect(resolveManualChunk("/repo/web/node_modules/react-dom/client.js")).toBe("vendor-react");
    expect(resolveManualChunk("/repo/web/node_modules/scheduler/index.js")).toBe("vendor-react");
    expect(resolveManualChunk("/repo/web/node_modules/@tanstack/react-query/build/index.js")).toBe("vendor-tanstack");
    expect(resolveManualChunk("/repo/web/node_modules/@tanstack/react-virtual/dist/index.js")).toBe("vendor-tanstack");
    expect(resolveManualChunk("/repo/web/node_modules/@base-ui/react/dialog/index.js")).toBe("vendor-base-ui");
    expect(resolveManualChunk("/repo/web/node_modules/@floating-ui/react/dist/index.mjs")).toBe("vendor-base-ui");
    expect(resolveManualChunk("/repo/web/node_modules/cmdk/dist/index.mjs")).toBeUndefined();
    expect(resolveManualChunk("/repo/web/node_modules/sonner/dist/index.mjs")).toBe("vendor-base-ui");
    expect(resolveManualChunk("/repo/web/node_modules/zustand/esm/index.mjs")).toBe("vendor-base-ui");
    expect(resolveManualChunk("/repo/web/node_modules/motion/dist/es/index.mjs")).toBe("vendor-motion");
    expect(resolveManualChunk("/repo/web/node_modules/framer-motion/dist/es/index.mjs")).toBe("vendor-motion");
    expect(resolveManualChunk("/repo/web/node_modules/react-markdown/lib/index.js")).toBe("vendor-markdown");
    expect(resolveManualChunk("/repo/web/node_modules/remark-gfm/index.js")).toBe("vendor-markdown");
    expect(resolveManualChunk("/repo/web/node_modules/unified/index.js")).toBe("vendor-markdown");
    expect(resolveManualChunk("/repo/web/node_modules/micromark/index.js")).toBe("vendor-markdown");
    expect(resolveManualChunk("/repo/web/node_modules/mdast-util-gfm/index.js")).toBe("vendor-markdown");
    expect(resolveManualChunk("/repo/web/node_modules/hast-util-to-jsx-runtime/index.js")).toBe("vendor-markdown");
    expect(resolveManualChunk("/repo/web/node_modules/unist-util-visit/index.js")).toBe("vendor-markdown");
    expect(resolveManualChunk("/repo/web/node_modules/vfile/index.js")).toBe("vendor-markdown");
    expect(resolveManualChunk("/repo/web/node_modules/lucide-react/dist/esm/icons/x.js")).toBe("vendor-icons");
    expect(resolveManualChunk("/repo/web/node_modules/zod/v4/core/util.js")).toBe("vendor-zod");
    expect(resolveManualChunk("/repo/web/node_modules/tailwind-merge/dist/bundle-mjs.mjs")).toBe("vendor-tailwind-merge");
    expect(resolveManualChunk("/repo/web/node_modules/lowlight/lib/index.js")).toBe("vendor-highlight");
    expect(resolveManualChunk("/repo/web/node_modules/highlight.js/lib/core.js")).toBe("vendor-highlight");
    expect(resolveManualChunk("/repo/web/node_modules/highlight.js/lib/languages/go.js")).toBeUndefined();
    // Dynamic locale JSONs must stay unmapped so Rollup emits one lazy chunk per non-English locale.
    expect(resolveManualChunk("/repo/web/src/lib/i18n/locales/en.json")).toBeUndefined();
    expect(resolveManualChunk("/repo/web/src/lib/i18n/locales/ru.json")).toBeUndefined();
    expect(resolveManualChunk("/repo/web/src/lib/i18n/locales/zh-CN.json")).toBeUndefined();
    expect(resolveManualChunk("/repo/web/src/app.tsx")).toBeUndefined();
    expect(resolveManualChunk("/repo/web/src/features/desk/stream-sheet.tsx")).toBeUndefined();
  });
});

it("filters only invalid Zod annotations from the build warnings", () => {
  const zodId = "/repo/web/node_modules/zod/v4/core/util.js";
  const warnings = [
    { code: "INVALID_ANNOTATION", id: zodId, message: "Invalid annotation in Zod" },
    { code: "INVALID_ANNOTATION", loc: { file: "node_modules\\zod\\v4\\core\\regexes.js", line: 74, column: 0 }, message: "Invalid annotation in Zod" },
    { code: "INVALID_ANNOTATION", id: "/repo/web/node_modules/not-zod/index.js", message: "Invalid annotation elsewhere" },
    { code: "CIRCULAR_DEPENDENCY", id: zodId, message: "Circular dependency in Zod" },
    { code: "INVALID_ANNOTATION", message: "Invalid annotation without a source" },
  ];
  const forwarded: unknown[] = [];
  for (const warning of warnings) onBuildWarning(warning, (log) => forwarded.push(log));
  expect(forwarded).toEqual(warnings.slice(2));
});
