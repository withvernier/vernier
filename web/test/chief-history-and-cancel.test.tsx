import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import * as React from "react";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import type { DeskEventSourceLike } from "@/api/desk/sse";
import { ChiefLiveTurnBubble } from "@/features/coordinator/chief-live-turn-bubble";
import type {
  CoordinatorActionCardView,
  CoordinatorSessionView,
  CoordinatorTurnWithInstruction,
} from "@/features/coordinator/types";
import {
  clearChiefChatHistoryCache,
  useChiefChatHistory,
  type UseChiefChatHistoryResult,
} from "@/features/coordinator/use-chief-chat-history";
import {
  useChiefCoordinator,
  type UseChiefCoordinatorResult,
} from "@/features/coordinator/use-chief-coordinator";
import { makeCard, makeChiefStatus } from "./coordinator-ui-fixtures";
import { overrideGlobals } from "./with-window";

interface Deferred<T> {
  promise: Promise<T>;
  resolve: (value: T) => void;
  reject: (err: unknown) => void;
}

function createDeferred<T>(): Deferred<T> {
  let resolve!: (value: T) => void;
  let reject!: (err: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function makeSession(id: number, summary: string, status = "archived"): CoordinatorSessionView {
  return {
    id,
    project_key: "local",
    profile_id: "claude",
    cli_session_id: `cli-sess-${id}`,
    status,
    turn_count: 1,
    tokens_in: 100,
    tokens_out: 50,
    compaction_summary: summary,
    created_at: `2026-12-20T0${id % 9}:00:00Z`,
    updated_at: `2026-12-20T0${id % 9}:05:00Z`,
  };
}

function makeTurn(
  id: number,
  sessionId: number,
  instruction: string,
  summary: string,
): CoordinatorTurnWithInstruction {
  return {
    id,
    session_id: sessionId,
    trigger_batch_id: `b-${id}`,
    trigger_kinds: ["operator"],
    trigger_rev: id,
    input_digest: `d-${id}`,
    packet_bytes: 256,
    status: "completed",
    started_at: "2026-12-20T10:00:00Z",
    ended_at: "2026-12-20T10:00:10Z",
    operator_instruction: instruction,
    turn_summary: summary,
  };
}

class FakeStreamEventSource implements DeskEventSourceLike {
  static instances: FakeStreamEventSource[] = [];

  readonly url: string;
  readonly listeners = new Map<string, Set<EventListenerOrEventListenerObject>>();
  onopen: ((ev: Event) => unknown) | null = null;
  onerror: ((ev: Event) => unknown) | null = null;
  onmessage: ((ev: MessageEvent) => unknown) | null = null;
  closed = false;

  constructor(url: string) {
    this.url = url;
    FakeStreamEventSource.instances.push(this);
  }

  addEventListener(type: string, listener: EventListenerOrEventListenerObject): void {
    const set = this.listeners.get(type) ?? new Set();
    set.add(listener);
    this.listeners.set(type, set);
  }

  removeEventListener(type: string, listener: EventListenerOrEventListenerObject): void {
    this.listeners.get(type)?.delete(listener);
  }

  emitNamed(type: string, payload: unknown): void {
    const ev = {
      type,
      data: typeof payload === "string" ? payload : JSON.stringify(payload),
    } as unknown as MessageEvent;
    for (const listener of Array.from(this.listeners.get(type) ?? [])) {
      if (typeof listener === "function") listener(ev);
      else listener.handleEvent(ev);
    }
  }

  close(): void {
    this.closed = true;
  }
}

function createDomEnv(extraGlobals: Record<string, unknown> = {}) {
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
    HTMLElement: dom.window.HTMLElement,
    Node: dom.window.Node,
    Element: dom.window.Element,
    Event: dom.window.Event,
    CustomEvent: dom.window.CustomEvent,
    MouseEvent: dom.window.MouseEvent,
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
    ...extraGlobals,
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

async function flushMicrotasks(rounds = 4): Promise<void> {
  for (let i = 0; i < rounds; i += 1) {
    await Promise.resolve();
  }
}

const originalFetch = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = originalFetch;
  FakeStreamEventSource.instances = [];
  clearChiefChatHistoryCache();
});

describe("Chief history race guards, archived card isolation, and cancel retry", () => {
  it("F3: ignores stale session A response arriving after session B and prevents A from clearing B loading state", async () => {
    const env = createDomEnv();
    const sessionA = makeSession(10, "Session A summary");
    const sessionB = makeSession(20, "Session B summary");
    const activeSession = makeSession(7, "Active session", "active");
    const cardA: CoordinatorActionCardView = makeCard({ id: 101, title: "Card from A" });
    const cardB: CoordinatorActionCardView = makeCard({ id: 202, title: "Card from B" });

    const turnsADeferred = createDeferred<Response>();
    const turnsBDeferred = createDeferred<Response>();
    let signalA: AbortSignal | undefined;
    let signalB: AbortSignal | undefined;

    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.includes("/api/coordinator/chief/sessions")) {
        return jsonResponse({
          sessions: [activeSession, sessionA, sessionB],
          active_session_id: 7,
        });
      }
      if (url.includes("session_id=10")) {
        signalA = init?.signal ?? undefined;
        return turnsADeferred.promise;
      }
      if (url.includes("session_id=20")) {
        signalB = init?.signal ?? undefined;
        return turnsBDeferred.promise;
      }
      return jsonResponse({
        session: activeSession,
        turns: [makeTurn(1, 7, "Active Q", "Active A")],
        cards: [],
      });
    }) as unknown as typeof fetch;

    let latest: UseChiefChatHistoryResult | null = null;
    function Harness({ enabled }: { enabled: boolean }) {
      latest = useChiefChatHistory(enabled, 7);
      return null;
    }

    let root: Root | null = null;
    try {
      root = createRoot(env.container);
      await act(async () => {
        root!.render(React.createElement(Harness, { enabled: true }));
        await flushMicrotasks();
      });
      expect(latest!.historySession?.id).toBe(7);

      // Select session A -> clears previous session immediately and starts loading A
      await act(async () => {
        latest!.setSelectedSessionId(10);
        await flushMicrotasks();
      });
      expect(latest!.selectedSessionId).toBe(10);
      expect(latest!.historySession).toBeNull();
      expect(latest!.historyEntries).toEqual([]);
      expect(latest!.historyCards).toEqual([]);
      expect(latest!.historyLoading).toBe(true);
      expect(signalA).toBeDefined();
      expect(signalA!.aborted).toBe(false);

      // Switch A -> B before A responds: A's signal must be aborted, B starts loading
      await act(async () => {
        latest!.setSelectedSessionId(20);
        await flushMicrotasks();
      });
      expect(latest!.selectedSessionId).toBe(20);
      expect(signalA!.aborted).toBe(true);
      expect(signalB).toBeDefined();
      expect(signalB!.aborted).toBe(false);
      expect(latest!.historyLoading).toBe(true);

      // Response B arrives first -> state updates to B
      await act(async () => {
        turnsBDeferred.resolve(
          jsonResponse({
            session: sessionB,
            turns: [makeTurn(200, 20, "Ask B", "Answer B")],
            cards: [cardB],
          }),
        );
        await flushMicrotasks();
      });
      expect(latest!.historyLoading).toBe(false);
      expect(latest!.historySession?.id).toBe(20);
      expect(latest!.historyEntries.map((e) => e.text)).toEqual(["Ask B", "Answer B"]);
      expect(latest!.historyCards.map((c) => c.id)).toEqual([202]);

      // Stale response A resolves AFTER B -> must NOT overwrite session/turns/cards
      await act(async () => {
        turnsADeferred.resolve(
          jsonResponse({
            session: sessionA,
            turns: [makeTurn(100, 10, "Ask A", "Answer A")],
            cards: [cardA],
          }),
        );
        await flushMicrotasks();
      });
      expect(latest!.historySession?.id).toBe(20);
      expect(latest!.historyEntries.map((e) => e.text)).toEqual(["Ask B", "Answer B"]);
      expect(latest!.historyCards.map((c) => c.id)).toEqual([202]);

      // Now test stale A settling WHILE uncached B2 is still pending -> must NOT flip historyLoading to false
      clearChiefChatHistoryCache();
      const turnsA2 = createDeferred<Response>();
      const turnsB2 = createDeferred<Response>();
      globalThis.fetch = (async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.includes("/api/coordinator/chief/sessions")) {
          return jsonResponse({
            sessions: [activeSession, sessionA, sessionB],
            active_session_id: 7,
          });
        }
        if (url.includes("session_id=10")) return turnsA2.promise;
        if (url.includes("session_id=20")) return turnsB2.promise;
        return jsonResponse({ session: activeSession, turns: [], cards: [] });
      }) as unknown as typeof fetch;

      await act(async () => {
        latest!.setSelectedSessionId(10);
        await flushMicrotasks();
      });
      // Immediately cleared so B does not flash while A loads
      expect(latest!.historySession).toBeNull();
      expect(latest!.historyEntries).toEqual([]);
      expect(latest!.historyCards).toEqual([]);
      expect(latest!.historyLoading).toBe(true);

      await act(async () => {
        latest!.setSelectedSessionId(20);
        await flushMicrotasks();
      });
      expect(latest!.historyLoading).toBe(true);

      // A2 settles first while B2 is still loading -> must NOT clear B2's loading flag or overwrite data
      await act(async () => {
        turnsA2.resolve(
          jsonResponse({
            session: sessionA,
            turns: [makeTurn(101, 10, "Late A2", "Late A2 summary")],
            cards: [cardA],
          }),
        );
        await flushMicrotasks();
      });
      expect(latest!.historyLoading).toBe(true);
      expect(latest!.historySession).toBeNull();
      expect(latest!.historyEntries).toEqual([]);
      expect(latest!.historyCards).toEqual([]);

      // Finally B2 resolves -> loads B cleanly
      await act(async () => {
        turnsB2.resolve(
          jsonResponse({
            session: sessionB,
            turns: [makeTurn(201, 20, "Fresh B2", "Fresh B2 summary")],
            cards: [cardB],
          }),
        );
        await flushMicrotasks();
      });
      expect(latest!.historyLoading).toBe(false);
      expect(latest!.historySession?.id).toBe(20);
      expect(latest!.historyCards.map((c) => c.id)).toEqual([202]);

      // Disabling clears all history state
      await act(async () => {
        root!.render(React.createElement(Harness, { enabled: false }));
        await flushMicrotasks();
      });
      expect(latest!.historySession).toBeNull();
      expect(latest!.historyEntries).toEqual([]);
      expect(latest!.historyCards).toEqual([]);
      expect(latest!.sessions).toEqual([]);
    } finally {
      if (root) {
        await act(async () => {
          root!.unmount();
        });
      }
      env.cleanup();
    }
  });

  it("F4: archived session with 0 cards never falls back to active session live cards", async () => {
    const env = createDomEnv({ EventSource: FakeStreamEventSource });
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    const activeStatus = makeChiefStatus();
    const liveCard = makeCard({ id: 11, title: "Active live card" });
    const archivedSession = makeSession(5, "Old archived session");

    globalThis.fetch = (async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes("/api/coordinator/chief/status")) {
        return jsonResponse(activeStatus);
      }
      if (url.includes("/api/coordinator/cards")) {
        return jsonResponse({ cards: [liveCard], state_digest: "digest-live" });
      }
      if (url.includes("/api/coordinator/intake")) {
        return jsonResponse({ jobs: [] });
      }
      if (url.includes("/api/coordinator/chief/sessions")) {
        return jsonResponse({
          sessions: [activeStatus.session!, archivedSession],
          active_session_id: 7,
        });
      }
      if (url.includes("/api/coordinator/chief/turns") && url.includes("session_id=5")) {
        return jsonResponse({
          session: archivedSession,
          turns: [makeTurn(50, 5, "Archived prompt", "Archived answer")],
          cards: [],
        });
      }
      if (url.includes("/api/coordinator/chief/turns")) {
        return jsonResponse({
          session: activeStatus.session!,
          turns: [makeTurn(3, 7, "Live prompt", "Live answer")],
          cards: [liveCard],
        });
      }
      return jsonResponse({});
    }) as unknown as typeof fetch;

    let latest: UseChiefCoordinatorResult | null = null;
    function Harness() {
      latest = useChiefCoordinator(true, { streamEnabled: false });
      return null;
    }

    let root: Root | null = null;
    try {
      root = createRoot(env.container);
      await act(async () => {
        root!.render(
          React.createElement(
            QueryClientProvider,
            { client: queryClient },
            React.createElement(Harness),
          ),
        );
        await flushMicrotasks(8);
      });

      // Active session shows its live cards
      expect(latest!.chiefStatus?.session?.id).toBe(7);
      expect(latest!.cards.map((c) => c.id)).toEqual([11]);

      // Switch to archived session #5 with 0 cards -> cards must be strictly []
      await act(async () => {
        latest!.setSelectedSessionId(5);
        await flushMicrotasks(8);
      });
      expect(latest!.selectedSessionId).toBe(5);
      expect(latest!.historySession?.id).toBe(5);
      expect(latest!.cards).toEqual([]);

      // Switch back to active session -> live cards return
      await act(async () => {
        latest!.setSelectedSessionId(null);
        await flushMicrotasks(8);
      });
      expect(latest!.cards.map((c) => c.id)).toEqual([11]);
    } finally {
      if (root) {
        await act(async () => {
          root!.unmount();
        });
      }
      queryClient.clear();
      env.cleanup();
    }
  });

  it("F7: failed cancelChiefTurn restores phase from cancelling, re-enables Stop button, and allows retry", async () => {
    const env = createDomEnv({ EventSource: FakeStreamEventSource });
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    const activeStatus = makeChiefStatus();
    let cancelAttempts = 0;
    const firstCancelDeferred = createDeferred<Response>();

    globalThis.fetch = (async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes("/api/coordinator/chief/turns/42/cancel")) {
        cancelAttempts += 1;
        if (cancelAttempts === 1) {
          return firstCancelDeferred.promise;
        }
        return jsonResponse({ cancelled: true, turn_id: 42 }, 200);
      }
      if (url.includes("/api/coordinator/chief/status")) {
        return jsonResponse(activeStatus);
      }
      if (url.includes("/api/coordinator/cards")) {
        return jsonResponse({ cards: [], state_digest: "digest-live" });
      }
      if (url.includes("/api/coordinator/intake")) {
        return jsonResponse({ jobs: [] });
      }
      if (url.includes("/api/coordinator/chief/sessions")) {
        return jsonResponse({
          sessions: [activeStatus.session!],
          active_session_id: 7,
        });
      }
      if (url.includes("/api/coordinator/chief/turns")) {
        return jsonResponse({ session: activeStatus.session!, turns: [], cards: [] });
      }
      return jsonResponse({});
    }) as unknown as typeof fetch;

    let latest: UseChiefCoordinatorResult | null = null;
    function Harness() {
      latest = useChiefCoordinator(true, { streamEnabled: true });
      return latest.liveTurn
        ? React.createElement(ChiefLiveTurnBubble, {
            liveTurn: latest.liveTurn,
            onCancel: latest.cancelTurn,
          })
        : null;
    }

    let root: Root | null = null;
    try {
      root = createRoot(env.container);
      await act(async () => {
        root!.render(
          React.createElement(
            QueryClientProvider,
            { client: queryClient },
            React.createElement(Harness),
          ),
        );
        await flushMicrotasks(6);
      });

      const streamSource = FakeStreamEventSource.instances.find((inst) =>
        inst.url.includes("/api/coordinator/chief/stream"),
      );
      expect(streamSource).toBeDefined();

      // Start streaming turn #42
      await act(async () => {
        streamSource!.emitNamed("turn_start", {
          type: "turn_start",
          seq: 1,
          turn_id: 42,
          session_id: 7,
        });
        streamSource!.emitNamed("text_delta", {
          type: "text_delta",
          seq: 2,
          turn_id: 42,
          delta: "Working on response...",
        });
        await flushMicrotasks();
      });

      expect(latest!.liveTurn?.phase).toBe("streaming");
      const getStopBtn = () =>
        env.container.querySelector<HTMLButtonElement>('[data-chief-live-stop="true"]');
      expect(getStopBtn()).not.toBeNull();
      expect(getStopBtn()!.disabled).toBe(false);

      // Click Stop (1st attempt) -> enters cancelling and disables Stop button while pending
      await act(async () => {
        getStopBtn()!.click();
        await flushMicrotasks();
      });
      expect(cancelAttempts).toBe(1);
      expect(latest!.liveTurn?.phase).toBe("cancelling");
      expect(getStopBtn()!.disabled).toBe(true);

      // 1st cancel request rejects -> phase rolls back to "streaming" and Stop button is clickable again
      await act(async () => {
        firstCancelDeferred.reject(new Error("temporary network failure"));
        await flushMicrotasks(6);
      });
      expect(latest!.liveTurn?.phase).toBe("streaming");
      expect(getStopBtn()!.disabled).toBe(false);

      // Retry via clicking the re-enabled Stop button (2nd attempt) -> succeeds
      await act(async () => {
        getStopBtn()!.click();
        await flushMicrotasks(6);
      });
      expect(cancelAttempts).toBe(2);
      expect(latest!.liveTurn?.phase).toBe("cancelling");
    } finally {
      if (root) {
        await act(async () => {
          root!.unmount();
        });
      }
      queryClient.clear();
      env.cleanup();
    }
  });
});
