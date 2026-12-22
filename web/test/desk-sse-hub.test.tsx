import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { JSDOM } from "jsdom";
import { clearAuthRequired, notifyAuthRequired } from "@/api/desk/auth-session";
import {
  attachDeskSSE,
  getSharedDeskEventSubscriberCount,
  shouldInvalidateClaimsForSSEKind,
  shouldInvalidateStateForSSEKind,
  subscribeDeskEvent,
  useDeskSync,
  type DeskEventSourceLike,
} from "@/api/desk/sse";
import {
  type ChiefSSEEvent,
  markChiefRead,
  subscribeSharedChiefSSE,
} from "@/features/coordinator/chief-sse";
import {
  type CoordinatorLogStreamEvent,
  subscribeSharedCoordinatorSSE,
} from "@/features/coordinator/use-coordinator";
import { overrideGlobals } from "./with-window";

class MockSharedEventSource implements DeskEventSourceLike {
  readonly url: string;
  readonly listeners = new Map<string, Set<EventListenerOrEventListenerObject>>();
  onopen: ((ev: Event) => unknown) | null = null;
  onerror: ((ev: Event) => unknown) | null = null;
  onmessage: ((ev: MessageEvent) => unknown) | null = null;
  readyState = 1;
  closed = false;

  constructor(url: string) {
    this.url = url;
  }

  addEventListener(type: string, listener: EventListenerOrEventListenerObject): void {
    const set = this.listeners.get(type) ?? new Set();
    set.add(listener);
    this.listeners.set(type, set);
  }

  removeEventListener(type: string, listener: EventListenerOrEventListenerObject): void {
    this.listeners.get(type)?.delete(listener);
  }

  emit(type: string, payload: unknown): void {
    const data = typeof payload === "string" ? payload : JSON.stringify(payload);
    const ev = { type, data } as unknown as MessageEvent;
    for (const listener of Array.from(this.listeners.get(type) ?? [])) {
      if (typeof listener === "function") listener(ev);
      else listener.handleEvent(ev);
    }
  }

  open(): void {
    this.onopen?.(new Event("open"));
  }

  close(): void {
    this.closed = true;
    this.readyState = 2;
  }
}

function createDomEnv() {
  const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>", {
    url: "http://127.0.0.1:8791/",
  });
  const restore = overrideGlobals({
    window: dom.window,
    document: dom.window.document,
    navigator: dom.window.navigator,
    HTMLElement: dom.window.HTMLElement,
    Node: dom.window.Node,
    Element: dom.window.Element,
    Event: dom.window.Event,
    CustomEvent: dom.window.CustomEvent,
    IS_REACT_ACT_ENVIRONMENT: true,
  });
  const container = dom.window.document.getElementById("root")!;
  return {
    container,
    cleanup() {
      restore();
      dom.window.close();
    },
  };
}

afterEach(() => {
  clearAuthRequired();
  markChiefRead();
});

describe("shared SSE transport hub and over-invalidation guard", () => {
  it("shares one EventSource('/api/events') across desk SSE, chief SSE, coordinator SSE, and avoids P0.1 ref-count leaks", async () => {
    const created: MockSharedEventSource[] = [];
    const env = createDomEnv();
    const restore = overrideGlobals({
      EventSource: class TrackingEventSource extends MockSharedEventSource {
        constructor(url: string) {
          super(url);
          created.push(this);
        }
      },
    });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const root = createRoot(env.container);
    let sseConnected = false;

    function DeskSyncProbe() {
      const sync = useDeskSync("live");
      sseConnected = sync.sseConnected;
      return null;
    }

    const chiefEvents: ChiefSSEEvent[] = [];
    const chiefListener = (ev: ChiefSSEEvent) => chiefEvents.push(ev);
    const coordRefreshes: number[] = [];
    const coordLogs: CoordinatorLogStreamEvent[] = [];
    const rawUpdatePayloads: string[] = [];

    const unsubChief1 = subscribeSharedChiefSSE(chiefListener);
    const unsubChief2 = subscribeSharedChiefSSE(chiefListener);
    const unsubCoord1 = subscribeSharedCoordinatorSSE(
      () => coordRefreshes.push(1),
      (ev) => coordLogs.push(ev),
    );
    const unsubCoord2 = subscribeSharedCoordinatorSSE(() => coordRefreshes.push(2));
    const unsubRaw = subscribeDeskEvent("update", (ev) => rawUpdatePayloads.push(String(ev.data)));

    try {
      await React.act(async () => {
        root.render(
          <QueryClientProvider client={client}>
            <DeskSyncProbe />
          </QueryClientProvider>,
        );
      });

      expect(created).toHaveLength(1);
      expect(created[0].url).toBe("/api/events");
      expect(getSharedDeskEventSubscriberCount()).toBe(4);

      await React.act(async () => {
        created[0].open();
      });
      expect(sseConnected).toBe(true);

      // Emit chief + coordinator log events on the single EventSource.
      created[0].emit("update", { kind: "coordinator_turn", rev: 10, task: "VRN-734" });
      created[0].emit("update", { kind: "coordinator_card", rev: 11, request: 7 });
      created[0].emit("coordinator_log", { dispatch_id: 55, lines: "agent step ok" });
      await new Promise((r) => setTimeout(r, 200));

      // Duplicate chiefListener subscription must NOT invoke chiefListener twice per event.
      expect(chiefEvents.map((e) => e.kind)).toEqual(["coordinator_turn", "coordinator_card"]);
      expect(coordLogs).toEqual([{ dispatchId: 55, lines: "agent step ok" }]);
      expect(rawUpdatePayloads).toHaveLength(2);

      // P0.1 leak test: calling unsubChief1 twice must be idempotent and keep unsubChief2 alive.
      unsubChief1();
      unsubChief1();
      expect(created[0].closed).toBe(false);

      created[0].emit("update", { kind: "autonomy", rev: 12 });
      await new Promise((r) => setTimeout(r, 200));
      expect(chiefEvents.map((e) => e.kind)).toEqual([
        "coordinator_turn",
        "coordinator_card",
        "autonomy",
      ]);

      // Calling unsubCoord1 twice must not steal unsubCoord2's subscription.
      unsubCoord1();
      unsubCoord1();
      expect(created[0].closed).toBe(false);

      // Tear down every remaining consumer -> single EventSource closes cleanly.
      unsubChief2();
      unsubCoord2();
      unsubRaw();
      expect(created[0].closed).toBe(false);

      await React.act(async () => {
        root.unmount();
      });
      expect(created[0].closed).toBe(true);
      expect(getSharedDeskEventSubscriberCount()).toBe(0);
    } finally {
      unsubChief1();
      unsubChief2();
      unsubCoord1();
      unsubCoord2();
      unsubRaw();
      client.clear();
      restore();
      env.cleanup();
    }
  });

  it("tears down a 401-closed EventSource on authRequired and reconnects cleanly after login even with sibling subscribers", async () => {
    const created: MockSharedEventSource[] = [];
    const env = createDomEnv();
    const restore = overrideGlobals({
      EventSource: class TrackingEventSource extends MockSharedEventSource {
        constructor(url: string) {
          super(url);
          created.push(this);
        }
      },
    });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const root = createRoot(env.container);
    let sseConnected = false;

    function DeskSyncProbe() {
      const sync = useDeskSync("live");
      sseConnected = sync.sseConnected;
      return null;
    }

    const chiefEvents: ChiefSSEEvent[] = [];
    const unsubChief = subscribeSharedChiefSSE((ev) => chiefEvents.push(ev));
    const unsubCoord = subscribeSharedCoordinatorSSE(() => {});

    try {
      await React.act(async () => {
        root.render(
          <QueryClientProvider client={client}>
            <DeskSyncProbe />
          </QueryClientProvider>,
        );
      });
      expect(created).toHaveLength(1);

      // Browser closes EventSource (readyState=2) on 401 and auth gate triggers.
      await React.act(async () => {
        created[0].readyState = 2;
        created[0].onerror?.(new Event("error"));
        notifyAuthRequired({ status: 401, url: "/api/events" });
      });
      expect(created[0].closed).toBe(true);
      expect(sseConnected).toBe(false);

      // User completes PAT/OAuth login -> hub must create a fresh EventSource and rebind listeners.
      await React.act(async () => {
        clearAuthRequired();
      });
      expect(created).toHaveLength(2);
      expect(created[1].closed).toBe(false);

      await React.act(async () => {
        created[1].open();
      });
      expect(sseConnected).toBe(true);

      created[1].emit("update", { kind: "coordinator_turn", rev: 42, task: "VRN-951" });
      await new Promise((r) => setTimeout(r, 200));
      expect(chiefEvents.map((e) => e.kind)).toEqual(["coordinator_turn"]);

      await React.act(async () => {
        root.unmount();
      });
    } finally {
      unsubChief();
      unsubCoord();
      client.clear();
      restore();
      env.cleanup();
    }
  });

  it("does not invalidate /api/state or /api/claims on chat, dispatch, or coordinator SSE events", async () => {
    const nonStateKinds = [
      "chat",
      "dispatch",
      "dispatches",
      "coordinator",
      "coordinator_log",
      "coordinator_turn",
      "coordinator_card",
      "coordinator_intake",
      "coordinator_journal",
      "autonomy",
      "intake_ready",
      "connected",
      "ping",
      "heartbeat",
    ];
    for (const kind of nonStateKinds) {
      expect(shouldInvalidateStateForSSEKind(kind)).toBe(false);
      expect(shouldInvalidateClaimsForSSEKind(kind)).toBe(false);
    }
    for (const mutating of ["decision", "mail", "progress", "review", "merge", "git", "pair_finish", "wave_spawn"]) {
      expect(shouldInvalidateStateForSSEKind(mutating)).toBe(true);
    }

    const source = new MockSharedEventSource("/api/events");
    let stateHits = 0;
    const stateRevs: Array<number | undefined> = [];
    let knowledgeHits = 0;
    let claimsHits = 0;
    const detach = attachDeskSSE(
      source,
      {
        invalidateState: (minRev) => {
          stateHits += 1;
          stateRevs.push(minRev);
        },
        invalidateKnowledge: () => {
          knowledgeHits += 1;
        },
        invalidateClaims: () => {
          claimsHits += 1;
        },
      },
      15,
    );

    try {
      source.open();
      for (const kind of nonStateKinds) {
        source.emit("update", kind === "connected" ? { kind } : { rev: 50, kind });
      }
      await new Promise((r) => setTimeout(r, 40));
      expect(stateHits).toBe(0);
      expect(knowledgeHits).toBe(0);
      expect(claimsHits).toBe(0);

      source.emit("update", { rev: 50, kind: "connected" });
      await new Promise((r) => setTimeout(r, 40));
      expect(stateHits).toBe(1);
      expect(stateRevs).toEqual([50]);
      expect(knowledgeHits).toBe(0);
      expect(claimsHits).toBe(0);

      source.emit("update", { rev: 51, kind: "decision" });
      await new Promise((r) => setTimeout(r, 40));
      expect(stateHits).toBe(2);
      expect(stateRevs).toEqual([50, 51]);
      expect(claimsHits).toBe(1);
    } finally {
      detach();
    }
  });
});
