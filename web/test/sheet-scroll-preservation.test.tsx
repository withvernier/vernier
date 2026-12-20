import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { resolveLiveQueryReady, useDeskData } from "@/api/use-desk-data";
import { resolveFallbackSheets } from "@/app/use-desk-trail";
import { ReviewArtifactsPanel, type ReviewArtifact } from "@/features/desk/sheets/review-artifacts-panel";
import { DeskConnectionsRail, resolveRailAnchorKey } from "@/features/desk/sliding/desk-connections-rail";
import { defaultSheetWidth, wideSheetWidth, type DeskSheet } from "@/features/desk/sliding/desk-sheets";
import type { StreamEntity } from "@/lib/stream-items";
import {
  clearSavedSheetScroll,
  getSavedSheetScroll,
  getSavedSheetScrollCount,
  MAX_SAVED_SHEET_SCROLLS,
  setSavedSheetScroll,
  usePreserveSheetScroll,
} from "@/lib/use-sheet-scroll";
import { overrideGlobals } from "./with-window";

const SRC_DIR = resolve(dirname(fileURLToPath(import.meta.url)), "../src");

interface FakeScrollNode {
  nodeType: number;
  nodeName: string;
  tagName: string;
  ownerDocument: Record<string, unknown>;
  parentNode: FakeScrollNode | null;
  childNodes: FakeScrollNode[];
  children: FakeScrollNode[];
  readonly firstChild: FakeScrollNode | null;
  readonly firstElementChild: FakeScrollNode | null;
  readonly lastChild: FakeScrollNode | null;
  readonly nextSibling: FakeScrollNode | null;
  clientHeight: number;
  scrollHeight: number;
  scrollTop: number;
  clientWidth: number;
  scrollWidth: number;
  scrollLeft: number;
  style: { getPropertyValue: (n: string) => string; setProperty: (n: string, v: string) => void };
  getBoundingClientRect: () => { height: number; width: number; top: number; left: number; bottom: number; right: number };
  setAttribute: (n: string, v: string) => void;
  removeAttribute: (n: string) => void;
  getAttribute: (n: string) => string | null;
  addEventListener: (t: string, fn: EventListener) => void;
  removeEventListener: (t: string, fn: EventListener) => void;
  dispatchEvent: (ev: Event) => boolean;
  listenerCount: (t: string) => number;
  appendChild: (c: FakeScrollNode) => FakeScrollNode;
  insertBefore: (c: FakeScrollNode, b: FakeScrollNode | null) => FakeScrollNode;
  removeChild: (c: FakeScrollNode) => FakeScrollNode;
  querySelector: (selector: string) => FakeScrollNode | null;
}

function createFakeNode(doc: Record<string, unknown>, nodeType: number, nodeName: string): FakeScrollNode {
  const children: FakeScrollNode[] = [];
  const attrs = new Map<string, string>();
  const styleProps = new Map<string, string>();
  const listeners = new Map<string, Set<EventListener>>();

  const node: FakeScrollNode = {
    nodeType,
    nodeName,
    tagName: nodeName,
    ownerDocument: doc,
    parentNode: null,
    childNodes: children,
    get children() { return children.filter((c) => c.nodeType === 1); },
    get firstChild() { return children[0] ?? null; },
    get firstElementChild() { return children.find((c) => c.nodeType === 1) ?? null; },
    get lastChild() { return children[children.length - 1] ?? null; },
    get nextSibling() {
      const siblings = node.parentNode?.childNodes;
      const idx = siblings ? siblings.indexOf(node) : -1;
      return idx >= 0 ? (siblings?.[idx + 1] ?? null) : null;
    },
    clientHeight: 400,
    scrollHeight: 1600,
    scrollTop: 0,
    clientWidth: 760,
    scrollWidth: 760,
    scrollLeft: 0,
    style: {
      getPropertyValue: (n) => styleProps.get(n) ?? "",
      setProperty: (n, v) => { styleProps.set(n, String(v)); },
    },
    getBoundingClientRect: () => ({ height: 80, width: 280, top: 0, left: 0, bottom: 80, right: 280 }),
    appendChild(child) { child.parentNode = node; children.push(child); return child; },
    insertBefore(child, before) {
      child.parentNode = node;
      const idx = before ? children.indexOf(before) : -1;
      if (idx >= 0) children.splice(idx, 0, child);
      else children.push(child);
      return child;
    },
    removeChild(child) {
      const idx = children.indexOf(child);
      if (idx >= 0) children.splice(idx, 1);
      child.parentNode = null;
      return child;
    },
    setAttribute(n, v) { attrs.set(n, String(v)); },
    removeAttribute(n) { attrs.delete(n); },
    getAttribute(n) { return attrs.get(n) ?? null; },
    addEventListener(t, fn) {
      let set = listeners.get(t);
      if (!set) { set = new Set(); listeners.set(t, set); }
      set.add(fn);
    },
    removeEventListener(t, fn) { listeners.get(t)?.delete(fn); },
    dispatchEvent(ev) {
      for (const fn of [...(listeners.get(ev.type) ?? [])]) fn(ev);
      return true;
    },
    listenerCount: (t) => listeners.get(t)?.size ?? 0,
    querySelector(selector) {
      const match = /^\[([^=\]]+)(?:="([^"]*)")?\]$/.exec(selector);
      if (!match) return null;
      const [, attrName, attrVal] = match;
      const visit = (n: FakeScrollNode): FakeScrollNode | null => {
        for (const c of n.children) {
          const got = c.getAttribute(attrName);
          if (got !== null && (attrVal === undefined || got === attrVal)) return c;
          const nested = visit(c);
          if (nested) return nested;
        }
        return null;
      };
      return visit(node);
    },
  };
  return node;
}

function createDomEnv() {
  const winListeners = new Map<string, Set<EventListener>>();
  const resizeCallbacks: Array<() => void> = [];
  let resizeDisconnected = 0;
  let mutationDisconnected = 0;
  class FakeResizeObserver {
    constructor(cb: () => void) { resizeCallbacks.push(cb); }
    observe() {}
    unobserve() {}
    disconnect() { resizeDisconnected += 1; }
  }
  class FakeMutationObserver {
    observe() {}
    disconnect() { mutationDisconnected += 1; }
  }
  const FakeHTMLElement = class HTMLElement {};
  const FakeSVGElement = class SVGElement {};
  const doc: Record<string, unknown> = { nodeType: 9, nodeName: "#document", activeElement: null, defaultView: null };
  const win = {
    document: doc,
    navigator: { userAgent: "bun-test", onLine: true },
    HTMLElement: FakeHTMLElement,
    HTMLIFrameElement: class HTMLIFrameElement {},
    SVGElement: FakeSVGElement,
    Element: Object,
    Node: Object,
    Event,
    addEventListener(t: string, fn: EventListener) {
      let set = winListeners.get(t);
      if (!set) { set = new Set(); winListeners.set(t, set); }
      set.add(fn);
    },
    removeEventListener(t: string, fn: EventListener) { winListeners.get(t)?.delete(fn); },
    dispatchEvent(ev: Event) {
      for (const fn of [...(winListeners.get(ev.type) ?? [])]) fn(ev);
      return true;
    },
    requestAnimationFrame: (cb: FrameRequestCallback) => { cb(0); return 1; },
    cancelAnimationFrame: () => {},
    setTimeout: globalThis.setTimeout.bind(globalThis),
    clearTimeout: globalThis.clearTimeout.bind(globalThis),
  };
  Object.assign(doc, {
    defaultView: win,
    documentElement: createFakeNode(doc, 1, "HTML"),
    body: createFakeNode(doc, 1, "BODY"),
    createElement: (tag: string) => createFakeNode(doc, 1, tag.toUpperCase()),
    createElementNS: (_ns: string, tag: string) => createFakeNode(doc, 1, tag.toUpperCase()),
    createTextNode: (text: string) => Object.assign(createFakeNode(doc, 3, "#text"), { nodeValue: text }),
    createComment: (text: string) => Object.assign(createFakeNode(doc, 8, "#comment"), { nodeValue: text }),
    addEventListener: () => {},
    removeEventListener: () => {},
  });
  const restore = overrideGlobals({
    window: win,
    document: doc,
    HTMLElement: FakeHTMLElement,
    SVGElement: FakeSVGElement,
    ResizeObserver: FakeResizeObserver,
    MutationObserver: FakeMutationObserver,
    requestAnimationFrame: win.requestAnimationFrame,
    cancelAnimationFrame: win.cancelAnimationFrame,
    IS_REACT_ACT_ENVIRONMENT: true,
  });
  return {
    container: createFakeNode(doc, 1, "DIV") as unknown as Element,
    triggerResize() { for (const cb of [...resizeCallbacks]) cb(); },
    counts: () => ({ resizeDisconnected, mutationDisconnected }),
    cleanup: restore,
  };
}

function makeEntity(code: string): StreamEntity {
  return {
    id: `task:${code}`, code, number: 1, title: code, kind: "work", level: "L2", risk: "low", riskReason: "",
    origin: "internal", isPending: false, state: "in_progress", unread: false, time: "now", author: "agent",
    summary: "", branch: "main", parentTaskId: null, paths: [], unblocks: [], openspecFiles: [], parts: [],
    runs: [], inputChecks: [], history: [], letters: [], timeline: [], markdownBody: "", hasConversation: false,
    hasDiff: false,
  };
}

function makeArtifact(id: number, requestId: number, caption: string): ReviewArtifact {
  return {
    id, request_id: requestId, task_key: "VRN-577", part_key: "R1", tree_sha: "aaaa1111", kind: "command_log",
    provenance: "harness_captured", caption, group_key: "", variant: "", media_type: "text/plain",
    size_bytes: 128, blob_sha256: `b${id}`, content_url: `/api/review-artifacts/${id}/content`,
    created_at: "2026-12-19T00:00:00Z",
  };
}

const jsonRes = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { "content-type": "application/json" } });

afterEach(() => {
  clearSavedSheetScroll();
});

describe("usePreserveSheetScroll", () => {
  it("persists scrollTop across unmount/remount (fold/unfold) and cleans up listeners", async () => {
    const env = createDomEnv();
    const root = createRoot(env.container);
    const scrollRef: React.RefObject<HTMLDivElement | null> = { current: null };

    function InnerSheet({ tick }: { tick: number }) {
      usePreserveSheetScroll("entity:VRN-577", scrollRef);
      return React.createElement("div", { ref: scrollRef, "data-tick": String(tick) });
    }
    function SheetHarness({ mounted, tick }: { mounted: boolean; tick: number }) {
      return mounted ? React.createElement(InnerSheet, { tick }) : null;
    }

    try {
      await React.act(async () => { root.render(React.createElement(SheetHarness, { mounted: true, tick: 1 })); });
      const firstNode = scrollRef.current as unknown as FakeScrollNode;
      expect(firstNode.listenerCount("scroll")).toBe(1);
      firstNode.scrollTop = 420;
      firstNode.dispatchEvent(new Event("scroll"));
      expect(getSavedSheetScroll("entity:VRN-577")).toBe(420);

      await React.act(async () => { root.render(React.createElement(SheetHarness, { mounted: false, tick: 2 })); });
      expect(firstNode.listenerCount("scroll")).toBe(0);
      expect(env.counts().resizeDisconnected).toBeGreaterThanOrEqual(1);
      expect(env.counts().mutationDisconnected).toBeGreaterThanOrEqual(1);

      await React.act(async () => { root.render(React.createElement(SheetHarness, { mounted: true, tick: 3 })); });
      const secondNode = scrollRef.current as unknown as FakeScrollNode;
      expect(secondNode).not.toBe(firstNode);
      expect(secondNode.scrollTop).toBe(420);
      await React.act(async () => { root.unmount(); });
    } finally {
      env.cleanup();
    }
  });

  it("guards against involuntary WKWebView scroll-to-0 jumps during live updates without fighting user scroll", async () => {
    const env = createDomEnv();
    const root = createRoot(env.container);
    const scrollRef: React.RefObject<HTMLDivElement | null> = { current: null };

    function LiveSheet({ rev }: { rev: number }) {
      usePreserveSheetScroll("entity:VRN-577", scrollRef);
      return React.createElement("div", { ref: scrollRef, "data-rev": String(rev) });
    }

    try {
      await React.act(async () => { root.render(React.createElement(LiveSheet, { rev: 1 })); });
      const node = scrollRef.current as unknown as FakeScrollNode;
      node.scrollTop = 540;
      node.dispatchEvent(new Event("scroll"));

      node.scrollTop = 0;
      await React.act(async () => { root.render(React.createElement(LiveSheet, { rev: 2 })); });
      expect(node.scrollTop).toBe(540);

      node.scrollTop = 0;
      node.dispatchEvent(new Event("scroll"));
      expect(node.scrollTop).toBe(540);

      node.scrollHeight = 520;
      node.scrollTop = 120;
      node.dispatchEvent(new Event("scroll"));
      node.scrollHeight = 1600;
      env.triggerResize();
      expect(node.scrollTop).toBe(540);

      node.dispatchEvent(new Event("wheel"));
      node.scrollTop = 0;
      node.dispatchEvent(new Event("scroll"));
      expect(getSavedSheetScroll("entity:VRN-577")).toBe(0);

      await React.act(async () => { root.render(React.createElement(LiveSheet, { rev: 3 })); });
      expect(node.scrollTop).toBe(0);
      await React.act(async () => { root.unmount(); });
    } finally {
      env.cleanup();
    }
  });

  it("bounds in-memory scroll map using LRU eviction", () => {
    for (let i = 0; i < MAX_SAVED_SHEET_SCROLLS + 15; i += 1) {
      setSavedSheetScroll(`entity:VRN-${i}`, 100 + i);
    }
    expect(getSavedSheetScrollCount()).toBe(MAX_SAVED_SHEET_SCROLLS);
    expect(getSavedSheetScroll("entity:VRN-0")).toBe(0);
    expect(getSavedSheetScroll(`entity:VRN-${MAX_SAVED_SHEET_SCROLLS + 14}`)).toBe(100 + MAX_SAVED_SHEET_SCROLLS + 14);
  });
});

describe("wider default sheet widths and inner reading column", () => {
  it("returns widened default and wide widths per sheet kind", () => {
    expect(defaultSheetWidth("entity")).toBe(716);
    expect(defaultSheetWidth("spec")).toBe(716);
    expect(defaultSheetWidth("doc")).toBe(716);
    expect(defaultSheetWidth("today")).toBe(716);
    expect(defaultSheetWidth("c4")).toBe(680);
    expect(defaultSheetWidth("diff")).toBe(820);
    expect(defaultSheetWidth("stream")).toBe(352);
    expect(defaultSheetWidth("knowledge")).toBe(440);
    expect(wideSheetWidth("entity")).toBe(920);
    expect(wideSheetWidth("c4")).toBe(920);
    expect(wideSheetWidth("diff")).toBe(1080);
    expect(wideSheetWidth("stream")).toBe(440);
    expect(wideSheetWidth("knowledge")).toBe(540);
  });

  it("widens reading container to max-w-[760px] and wires scroll preservation across sheets", () => {
    for (const rel of [
      "features/desk/sheets/entity-sheet.tsx",
      "features/desk/sheets/plan-sheet.tsx",
      "features/desk/sheets/doc-sheet.tsx",
    ]) {
      const src = readFileSync(resolve(SRC_DIR, rel), "utf8");
      expect(src).toContain("max-w-[760px]");
      expect(src).not.toContain("max-w-[660px]");
    }
    expect(readFileSync(resolve(SRC_DIR, "features/stream/stream-diff-pane.tsx"), "utf8")).toContain("keepPreviousData");
    expect(readFileSync(resolve(SRC_DIR, "features/desk/sheets/entity-overview.tsx"), "utf8")).not.toContain("key={entity.id}");
    expect(readFileSync(resolve(SRC_DIR, "features/desk/sheets/entity-git-impact.tsx"), "utf8")).not.toContain("key={entity.id}");
  });
});

describe("use-desk-trail referential stability", () => {
  it("returns the exact same prev array reference when all open sheets remain valid on SSE updates", () => {
    const streamSheet: DeskSheet = { id: "stream:root", kind: "stream" };
    const prev: DeskSheet[] = [streamSheet, { id: "entity:VRN-577", kind: "entity", code: "VRN-577" }];
    expect(resolveFallbackSheets(prev, [makeEntity("VRN-577")], "VRN-577", {}, streamSheet).sheets).toBe(prev);
    expect(
      resolveFallbackSheets(prev, [makeEntity("VRN-577"), makeEntity("VRN-578")], "VRN-577", {}, streamSheet).sheets,
    ).toBe(prev);

    const resDropped = resolveFallbackSheets(
      [streamSheet, { id: "entity:VRN-577", kind: "entity", code: "VRN-577" }, { id: "entity:VRN-578", kind: "entity", code: "VRN-578" }],
      [makeEntity("VRN-577")],
      "VRN-577",
      {},
      streamSheet,
    );
    expect(resDropped.sheets.map((s) => s.id)).toEqual(["stream:root", "entity:VRN-577"]);
  });
});

describe("DeskConnectionsRail anchor-only scroll reset", () => {
  it("preserves scroll when effectiveLens or live items change on the same anchor and resets only when anchor changes", async () => {
    expect(
      resolveRailAnchorKey({ anchorSheetId: "entity:VRN-577", anchorNode: { id: "task:VRN-577" } as never }),
    ).toBe("entity:VRN-577");

    const env = createDomEnv();
    const root = createRoot(env.container);
    const makeState = (anchorSheetId: string, lens: string, heading: string) => ({
      showGhostColumn: true, overlayOpen: false, trackWidth: 1400, showArchivedConnections: false,
      setShowArchivedConnections: () => {}, ghostColRef: { current: null }, flowSyncRef: { current: null },
      ghostContext: {
        key: `${anchorSheetId}:${lens}`, anchorSheetId, anchorNode: { id: `node:${anchorSheetId}` },
        effectiveLens: lens, hasGraphAnchor: true, heading, items: [], allItems: [], archived: { count: 0, items: [] },
      },
    });
    const fakeProps = { sheets: [], onOpenZones: () => {}, onHoverLinkSheet: () => {} };

    try {
      await React.act(async () => {
        root.render(React.createElement(DeskConnectionsRail, { props: fakeProps as never, state: makeState("entity:VRN-577", "work", "Связано") as never }));
      });
      const scrollEl = (env.container as unknown as FakeScrollNode).querySelector('[data-ghost-scroll="true"]')!;
      scrollEl.scrollTop = 260;
      scrollEl.dispatchEvent(new Event("scroll"));

      await React.act(async () => {
        root.render(React.createElement(DeskConnectionsRail, { props: fakeProps as never, state: makeState("entity:VRN-577", "arch", "Связано (обновлено)") as never }));
      });
      expect(scrollEl.scrollTop).toBe(260);

      await React.act(async () => {
        root.render(React.createElement(DeskConnectionsRail, { props: fakeProps as never, state: makeState("entity:VRN-578", "arch", "Другая задача") as never }));
      });
      expect(scrollEl.scrollTop).toBe(0);
      await React.act(async () => { root.unmount(); });
    } finally {
      env.cleanup();
    }
  });
});

describe("stale-while-revalidate in useDeskData and ReviewArtifactsPanel", () => {
  it("keeps liveReady and cached data mounted when background state/knowledge refresh fails", async () => {
    expect(resolveLiveQueryReady("live", true)).toBe(true);
    expect(resolveLiveQueryReady("live", false)).toBe(false);
    expect(resolveLiveQueryReady("demo", true)).toBe(false);

    const env = createDomEnv();
    let failRequests = false;
    const restoreFetch = overrideGlobals({
      EventSource: class FakeEventSource { addEventListener() {} removeEventListener() {} close() {} },
      fetch: async (input: RequestInfo | URL) => {
        const url = String(input);
        if (failRequests) return jsonRes({ message: "transient 503" }, 503);
        if (url.includes("/api/state")) {
          return jsonRes({
            project: "vernier", active_branch: "main",
            data: { rev: 42, tasks: [{ id: "task-577", code: "VRN-577", number: 577, title: "Scroll", kind: "work", state: "in_progress" }], reviews: [], mail: [] },
          });
        }
        if (url.includes("/api/knowledge")) {
          return jsonRes({
            branch: "main", sha: "abcdef123456",
            adrs: [{ id: "ADR-0025", title: "Craft", status: "accepted", path: "docs/adr/ADR-0025.md", body: "Scroll preservation rule." }],
            specs: [], c4: [],
          });
        }
        return jsonRes({});
      },
    });
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: Infinity } } });
    const root = createRoot(env.container);
    const latestRef: { current: ReturnType<typeof useDeskData> | null } = { current: null };
    function DeskProbe() { latestRef.current = useDeskData("live"); return null; }

    try {
      await React.act(async () => {
        root.render(React.createElement(QueryClientProvider, { client: queryClient }, React.createElement(DeskProbe)));
      });
      for (let i = 0; i < 10 && !latestRef.current?.liveReady; i += 1) {
        await React.act(async () => { await new Promise((r) => setTimeout(r, 15)); });
      }
      expect(latestRef.current!.liveReady).toBe(true);
      expect(latestRef.current!.liveError).toBe(false);
      expect(latestRef.current!.tasks.map((t) => t.code)).toContain("VRN-577");
      expect(latestRef.current!.knowledgeDocs.length).toBeGreaterThan(0);

      failRequests = true;
      await React.act(async () => { await queryClient.refetchQueries(); });
      await React.act(async () => { await new Promise((r) => setTimeout(r, 20)); });
      expect(latestRef.current!.liveError).toBe(true);
      expect(latestRef.current!.liveReady).toBe(true);
      expect(latestRef.current!.tasks.map((t) => t.code)).toContain("VRN-577");
      expect(latestRef.current!.knowledgeDocs.length).toBeGreaterThan(0);
      await React.act(async () => { root.unmount(); });
    } finally {
      queryClient.clear();
      restoreFetch();
      env.cleanup();
    }
  });

  it("keeps previous artifacts visible during same-entity refetch and clears on entity switch", async () => {
    const env = createDomEnv();
    const artifactA = makeArtifact(1, 101, "evaluate pass: bun test");
    const artifactB = makeArtifact(2, 102, "evaluate pass: build");
    let resolvePending: (() => void) | null = null;
    const restoreFetch = overrideGlobals({
      fetch: async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.includes("request_id=102")) {
          await new Promise<void>((r) => { resolvePending = r; });
          return jsonRes({ artifacts: [artifactB] });
        }
        if (url.includes("request_id=101")) return jsonRes({ artifacts: [artifactA] });
        return jsonRes({ artifacts: [] });
      },
    });
    const root = createRoot(env.container);
    const rootNode = env.container as unknown as FakeScrollNode;
    try {
      await React.act(async () => {
        root.render(React.createElement(ReviewArtifactsPanel, { requestIds: [101] }));
        await new Promise((r) => setTimeout(r, 20));
      });
      expect(rootNode.querySelector("[data-review-artifacts]")).not.toBeNull();

      await React.act(async () => {
        root.render(React.createElement(ReviewArtifactsPanel, { requestIds: [101, 102] }));
        await new Promise((r) => setTimeout(r, 10));
      });
      expect(rootNode.querySelector('[data-artifact-card="1"]')).not.toBeNull();

      await React.act(async () => { resolvePending?.(); await new Promise((r) => setTimeout(r, 20)); });
      expect(rootNode.querySelector('[data-artifact-card="2"]')).not.toBeNull();

      await React.act(async () => {
        root.render(React.createElement(ReviewArtifactsPanel, { requestIds: [205] }));
        await new Promise((r) => setTimeout(r, 20));
      });
      expect(rootNode.querySelector("[data-review-artifacts]")).toBeNull();
      await React.act(async () => { root.unmount(); });
    } finally {
      restoreFetch();
      env.cleanup();
    }
  });
});
