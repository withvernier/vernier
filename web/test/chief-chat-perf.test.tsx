import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import * as React from "react";
import { act } from "react";
import { createRoot } from "react-dom/client";
import type { DeskEventSourceLike } from "@/api/desk/sse";
import { DeskCommands } from "@/app/desk-commands";
import { TooltipProvider } from "@/components/ui/tooltip";
import { AgentChatOverlayView } from "@/features/coordinator/agent-chat-overlay";
import type {
  CoordinatorSessionView,
  CoordinatorTurnWithInstruction,
} from "@/features/coordinator/types";
import {
  buildChatEntriesFromTurns,
  clearChiefChatHistoryCache,
  getChiefChatHistoryCacheSize,
  MAX_CHIEF_HISTORY_CACHE_ENTRIES,
  useChiefChatHistory,
  type UseChiefChatHistoryResult,
} from "@/features/coordinator/use-chief-chat-history";
import {
  useChiefCoordinator,
  type UseChiefCoordinatorResult,
} from "@/features/coordinator/use-chief-coordinator";
import { makeChiefStatus, makeRunners } from "./coordinator-ui-fixtures";
import { overrideGlobals } from "./with-window";

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function makeSession(
  id: number,
  projectKey = "proj-a",
  status = "active",
): CoordinatorSessionView {
  return {
    id,
    project_key: projectKey,
    profile_id: "claude",
    cli_session_id: `cli-sess-${projectKey}-${id}`,
    status,
    turn_count: 60,
    tokens_in: 12000,
    tokens_out: 4500,
    compaction_summary: `Summary for ${projectKey}#${id}`,
    created_at: "2026-12-20T09:00:00Z",
    updated_at: "2026-12-20T10:00:00Z",
  };
}

function makeTurn(
  id: number,
  sessionId: number,
  label = "default",
): CoordinatorTurnWithInstruction {
  const sec = String(id % 60).padStart(2, "0");
  const min = String(Math.floor(id / 60) % 60).padStart(2, "0");
  return {
    id,
    session_id: sessionId,
    trigger_batch_id: `b-${id}`,
    trigger_kinds: ["operator_message"],
    trigger_rev: id,
    input_digest: `digest-${id}`,
    packet_bytes: 2048,
    status: "completed",
    started_at: `2026-12-20T10:${min}:${sec}Z`,
    ended_at: `2026-12-20T10:${min}:${sec}Z`,
    operator_instruction: `[${label}] Вопрос #${id} по VRN-${100 + id}`,
    turn_summary: `[${label}] Ответ #${id}: проверено состояние ветки.\n\n- Пункт 1: ok\n- Пункт 2: ok`,
  };
}

class FakeDeskEventSource implements DeskEventSourceLike {
  static instances: FakeDeskEventSource[] = [];
  readonly url: string;
  readonly listeners = new Map<string, Set<EventListenerOrEventListenerObject>>();
  onopen: ((ev: Event) => unknown) | null = null;
  onerror: ((ev: Event) => unknown) | null = null;
  onmessage: ((ev: MessageEvent) => unknown) | null = null;
  closed = false;

  constructor(url: string) {
    this.url = url;
    FakeDeskEventSource.instances.push(this);
  }

  addEventListener(type: string, listener: EventListenerOrEventListenerObject): void {
    const set = this.listeners.get(type) ?? new Set();
    set.add(listener);
    this.listeners.set(type, set);
  }

  removeEventListener(type: string, listener: EventListenerOrEventListenerObject): void {
    this.listeners.get(type)?.delete(listener);
  }

  emitUpdate(payload: unknown): void {
    const ev = {
      type: "update",
      data: typeof payload === "string" ? payload : JSON.stringify(payload),
    } as unknown as MessageEvent;
    for (const listener of Array.from(this.listeners.get("update") ?? [])) {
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
  if (!dom.window.HTMLElement.prototype.scrollIntoView) {
    dom.window.HTMLElement.prototype.scrollIntoView = () => {};
  }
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
  return {
    dom,
    container: dom.window.document.getElementById("root")!,
    cleanup() {
      restore();
      dom.window.close();
    },
  };
}

const sleep = (ms: number) => new Promise<void>((r) => setTimeout(r, ms));
const originalFetch = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = originalFetch;
  FakeDeskEventSource.instances = [];
  clearChiefChatHistoryCache();
});

describe("Chief chat performance, cache isolation, cursor pagination, and incremental SSE", () => {
  it("fires zero history/sessions/intake/runners requests from DeskCommands while chat is closed", async () => {
    const env = createDomEnv();
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const urls: string[] = [];
    globalThis.fetch = (async (input: RequestInfo | URL) => {
      const url = String(input);
      urls.push(url);
      if (url.includes("/api/coordinator/chief/status")) return jsonResponse(makeChiefStatus());
      if (url.includes("/api/coordinator/cards")) return jsonResponse({ cards: [], state_digest: "d" });
      if (url.includes("/api/coordinator/autonomy")) return jsonResponse({ control_level: "a1", recent_decisions: [] });
      return jsonResponse({ mode: "suggest", active_count: 0, dispatches: [], waiting: [], runners: [] });
    }) as unknown as typeof fetch;

    const root = createRoot(env.container);
    try {
      await act(async () => {
        root.render(
          React.createElement(
            QueryClientProvider,
            { client: qc },
            React.createElement(
              TooltipProvider,
              null,
              React.createElement(DeskCommands, {
                activeOverlay: null,
                toggleOverlay: () => {},
                openOverlay: () => {},
                activeRunsCount: 0,
                dark: false,
                notifyEnabled: false,
                toggleNotifications: async () => {},
                setShortcutsOpen: () => {},
              }),
            ),
          ),
        );
        await sleep(30);
      });
      const turnsCalls = urls.filter((u) => u.includes("/chief/turns")).length;
      const sessionsCalls = urls.filter((u) => u.includes("/chief/sessions")).length;
      const intakeCalls = urls.filter((u) => u.includes("/coordinator/intake")).length;
      const runnersCalls = urls.filter((u) => u.includes("/coordinator/runners")).length;
      console.log(
        `[AFTER] DeskCommands(chat closed): total=${urls.length} turns=${turnsCalls} sessions=${sessionsCalls} intake=${intakeCalls} runners=${runnersCalls}`,
      );
      expect(turnsCalls).toBe(0);
      expect(sessionsCalls).toBe(0);
      expect(intakeCalls).toBe(0);
      expect(runnersCalls).toBe(0);
    } finally {
      await qc.cancelQueries();
      await act(async () => { root.unmount(); });
      qc.clear();
      await sleep(0);
      env.cleanup();
    }
  });

  it("loads turns independently of slow sessions (<500ms) and reopens instantly from cache (<100ms) with SWR merge", async () => {
    const env = createDomEnv();
    const sess = makeSession(7);
    const turns30 = Array.from({ length: 30 }, (_, i) => makeTurn(i + 1, 7));
    let turnsFetchCount = 0;

    globalThis.fetch = (async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes("/chief/sessions")) {
        await sleep(180);
        return jsonResponse({ sessions: [sess], active_session_id: 7 });
      }
      if (url.includes("/chief/turns")) {
        turnsFetchCount += 1;
        await sleep(turnsFetchCount === 1 ? 15 : 120);
        const list = turnsFetchCount === 1 ? turns30 : [...turns30, makeTurn(31, 7)];
        return jsonResponse({ session: sess, turns: list, cards: [], has_more: false });
      }
      return jsonResponse({});
    }) as unknown as typeof fetch;

    let latest: UseChiefChatHistoryResult | null = null;
    function Harness({ enabled }: { enabled: boolean }) {
      latest = useChiefChatHistory(enabled, 7, 0, "proj-a");
      return null;
    }

    const root = createRoot(env.container);
    try {
      const tColdStart = performance.now();
      await act(async () => {
        root.render(React.createElement(Harness, { enabled: true }));
      });
      let firstHistoryMs = -1;
      for (let i = 0; i < 40; i += 1) {
        await act(async () => { await sleep(10); });
        if (latest!.historyEntries.length > 0) {
          firstHistoryMs = performance.now() - tColdStart;
          break;
        }
      }
      console.log(`[AFTER] Cold open (sessions=180ms, turns=15ms): firstHistoryVisibleMs=${firstHistoryMs.toFixed(1)}`);
      expect(firstHistoryMs).toBeGreaterThanOrEqual(0);
      expect(firstHistoryMs).toBeLessThan(120);
      expect(latest!.sessions.length).toBe(0);

      // Wait for sessions to resolve independently
      await act(async () => { await sleep(190); });
      expect(latest!.sessions.length).toBe(1);

      // Close and reopen -> instant cache hit (< 100ms), then background SWR merges turn #31
      await act(async () => {
        root.render(React.createElement(Harness, { enabled: false }));
      });
      const tReopenStart = performance.now();
      await act(async () => {
        root.render(React.createElement(Harness, { enabled: true }));
      });
      const reopenMs = performance.now() - tReopenStart;
      console.log(`[AFTER] Reopen chat (network=120ms): visibleMs=${reopenMs.toFixed(1)}`);
      expect(reopenMs).toBeLessThan(100);
      expect(latest!.historyLoading).toBe(false);
      expect(latest!.historyEntries.length).toBe(60);

      await act(async () => { await sleep(150); });
      expect(latest!.historyEntries.length).toBe(62);
    } finally {
      await act(async () => { root.unmount(); });
      env.cleanup();
    }
  });

  it("loads older turns via before_id without duplicates and preserves scroll position via scrollHeight delta", async () => {
    const env = createDomEnv();
    const sess = makeSession(7);
    const page1 = Array.from({ length: 30 }, (_, i) => makeTurn(i + 31, 7));
    const page2 = Array.from({ length: 30 }, (_, i) => makeTurn(i + 1, 7));
    const turnUrls: string[] = [];

    globalThis.fetch = (async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes("/chief/sessions")) {
        return jsonResponse({ sessions: [sess], active_session_id: 7 });
      }
      if (url.includes("/chief/turns")) {
        turnUrls.push(url);
        if (url.includes("before_id=31")) {
          return jsonResponse({ session: sess, turns: page2, cards: [], has_more: false });
        }
        return jsonResponse({ session: sess, turns: page1, cards: [], has_more: true, next_before_id: 31 });
      }
      return jsonResponse({});
    }) as unknown as typeof fetch;

    let latest: UseChiefChatHistoryResult | null = null;
    function Harness() {
      latest = useChiefChatHistory(true, 7, 0, "proj-a");
      return React.createElement(AgentChatOverlayView, {
        chiefStatus: makeChiefStatus(),
        sessions: latest.sessions,
        selectedSessionId: latest.selectedSessionId,
        onSelectSession: latest.setSelectedSessionId,
        cards: [],
        chatEntries: latest.historyEntries,
        runners: makeRunners(),
        chiefProfile: "claude",
        onChangeChiefProfile: () => {},
        enabled: true,
        busyAction: null,
        hasMoreHistory: latest.hasMore,
        loadingMoreHistory: latest.loadingMore,
        onLoadOlderHistory: latest.loadOlderTurns,
        onWake: () => {},
        onResetSession: () => {},
        onDecideCard: () => {},
        onClose: () => {},
      });
    }

    const root = createRoot(env.container);
    try {
      await act(async () => {
        root.render(React.createElement(Harness));
        await sleep(30);
      });
      expect(latest!.hasMore).toBe(true);
      expect(latest!.historyEntries.length).toBe(60);

      const scrollEl = env.container.querySelector<HTMLDivElement>('[data-agent-chat-scroll="true"]')!;
      let fakeHeight = 1000;
      Object.defineProperty(scrollEl, "scrollHeight", { configurable: true, get: () => fakeHeight });
      Object.defineProperty(scrollEl, "clientHeight", { configurable: true, value: 400 });
      scrollEl.scrollTop = 40;

      // Simulate scroll near top -> triggers before_id=31 and adjusts scrollTop by delta (+800)
      fakeHeight = 1000;
      const loadBtn = env.container.querySelector<HTMLButtonElement>('[data-agent-chat-load-older="true"] button')!;
      await act(async () => {
        loadBtn.click();
        fakeHeight = 1800;
        await sleep(30);
      });

      expect(turnUrls.some((u) => u.includes("before_id=31&limit=30"))).toBe(true);
      expect(latest!.hasMore).toBe(false);
      expect(latest!.historyEntries.length).toBe(120);
      const chiefIds = latest!.historyEntries
        .filter((e) => e.role === "chief")
        .map((e) => e.turn!.id);
      expect(new Set(chiefIds).size).toBe(60);
      expect(chiefIds[0]).toBe(1);
      expect(chiefIds[59]).toBe(60);
      expect(scrollEl.scrollTop).toBe(840);
    } finally {
      await act(async () => { root.unmount(); });
      env.cleanup();
    }
  });

  it("isolates cache by (projectKey, sessionId) and enforces bounded LRU eviction", async () => {
    const env = createDomEnv();
    globalThis.fetch = (async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes("/chief/sessions")) {
        return jsonResponse({ sessions: [], active_session_id: 7 });
      }
      const m = url.match(/session_id=(\d+)/);
      const sid = m ? Number(m[1]) : 7;
      return jsonResponse({
        session: makeSession(sid, currentProject),
        turns: [makeTurn(sid * 10, sid, currentProject)],
        cards: [],
        has_more: false,
      });
    }) as unknown as typeof fetch;

    let currentProject = "proj-alpha";
    let latest: UseChiefChatHistoryResult | null = null;
    function Harness({ projectKey }: { projectKey: string }) {
      latest = useChiefChatHistory(true, 7, 0, projectKey);
      return null;
    }

    const root = createRoot(env.container);
    try {
      await act(async () => {
        root.render(React.createElement(Harness, { projectKey: "proj-alpha" }));
        await sleep(25);
      });
      expect(latest!.historyEntries[0]?.text).toContain("[proj-alpha]");

      // Switch to different project with same session id #7 -> zero leakage from proj-alpha
      currentProject = "proj-beta";
      await act(async () => {
        root.render(React.createElement(Harness, { projectKey: "proj-beta" }));
        await sleep(25);
      });
      expect(latest!.historyEntries[0]?.text).toContain("[proj-beta]");
      expect(latest!.historyEntries.some((e) => e.text.includes("[proj-alpha]"))).toBe(false);

      // Populate > MAX_CHIEF_HISTORY_CACHE_ENTRIES sessions -> cache stays bounded
      for (let sid = 100; sid < 125; sid += 1) {
        await act(async () => {
          latest!.setSelectedSessionId(sid);
          await sleep(5);
        });
      }
      expect(getChiefChatHistoryCacheSize()).toBeLessThanOrEqual(MAX_CHIEF_HISTORY_CACHE_ENTRIES);
    } finally {
      await act(async () => { root.unmount(); });
      env.cleanup();
    }
  });

  it("applies incremental SSE turn updates via after_id and reconciles missed turns after reconnect", async () => {
    const env = createDomEnv({ EventSource: FakeDeskEventSource });
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const status = makeChiefStatus();
    const turnUrls: string[] = [];
    const initialTurns = Array.from({ length: 3 }, (_, i) => makeTurn(i + 1, 7));

    globalThis.fetch = (async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes("/chief/status")) return jsonResponse(status);
      if (url.includes("/coordinator/cards")) return jsonResponse({ cards: [], state_digest: "d" });
      if (url.includes("/chief/sessions")) return jsonResponse({ sessions: [status.session!], active_session_id: 7 });
      if (url.includes("/chief/turns")) {
        turnUrls.push(url);
        if (url.includes("after_id=3")) {
          return jsonResponse({ session: status.session!, turns: [makeTurn(4, 7)], cards: [], has_more: false });
        }
        if (url.includes("after_id=4")) {
          return jsonResponse({ session: status.session!, turns: [makeTurn(5, 7)], cards: [], has_more: false });
        }
        return jsonResponse({ session: status.session!, turns: initialTurns, cards: [], has_more: false });
      }
      return jsonResponse({});
    }) as unknown as typeof fetch;

    let latest: UseChiefCoordinatorResult | null = null;
    function Harness() {
      latest = useChiefCoordinator(true, { streamEnabled: false, loadHistory: true });
      return null;
    }

    const root = createRoot(env.container);
    try {
      await act(async () => {
        root.render(React.createElement(QueryClientProvider, { client: qc }, React.createElement(Harness)));
        await sleep(30);
      });
      const sse = FakeDeskEventSource.instances.find((inst) => inst.url.includes("/api/events"))!;
      expect(sse).toBeDefined();
      sse.onopen?.(new Event("open"));
      expect(latest!.chatEntries.filter((e) => e.role === "chief").map((e) => e.turn?.id)).toEqual([1, 2, 3]);

      // Incremental SSE coordinator_turn event -> fetches after_id=3
      await act(async () => {
        sse.emitUpdate({ kind: "coordinator_turn", rev: 50, request: 4 });
        await sleep(200);
      });
      expect(turnUrls.some((u) => u.includes("after_id=3&limit=30"))).toBe(true);
      expect(latest!.chatEntries.filter((e) => e.role === "chief").map((e) => e.turn?.id)).toEqual([1, 2, 3, 4]);

      // SSE disconnect + reconnect -> reconciles missed turn #5 via after_id=4
      await act(async () => {
        sse.onerror?.(new Event("error"));
        sse.onopen?.(new Event("open"));
        await sleep(40);
      });
      expect(turnUrls.some((u) => u.includes("after_id=4&limit=30"))).toBe(true);
      expect(latest!.chatEntries.filter((e) => e.role === "chief").map((e) => e.turn?.id)).toEqual([1, 2, 3, 4, 5]);
    } finally {
      await qc.cancelQueries();
      await act(async () => { root.unmount(); });
      qc.clear();
      await sleep(0);
      env.cleanup();
    }
  });

  it("renders 200 turns (400 entries) with content-visibility and keeps memoized draft keystrokes fast", async () => {
    const env = createDomEnv();
    const sess = makeSession(7);
    const entries400 = buildChatEntriesFromTurns(Array.from({ length: 200 }, (_, i) => makeTurn(i + 1, 7)));
    const baseProps = {
      chiefStatus: makeChiefStatus(),
      sessions: [sess],
      selectedSessionId: null,
      onSelectSession: () => {},
      cards: [],
      cardsStateDigest: "d1",
      chatEntries: entries400,
      runners: makeRunners(),
      chiefProfile: "claude",
      onChangeChiefProfile: () => {},
      enabled: true,
      busyAction: null,
      onWake: () => {},
      onResetSession: () => {},
      onDecideCard: () => {},
      onClose: () => {},
    };

    const root = createRoot(env.container);
    try {
      const tMountStart = performance.now();
      await act(async () => {
        root.render(React.createElement(AgentChatOverlayView, { ...baseProps, draft: "" }));
      });
      const mountMs = performance.now() - tMountStart;

      const firstMsg = env.container.querySelector('[data-agent-chat-entry="chief"]');
      expect(firstMsg?.className).toContain("[content-visibility:auto]");

      const tTypeStart = performance.now();
      for (let k = 1; k <= 5; k += 1) {
        await act(async () => {
          root.render(React.createElement(AgentChatOverlayView, { ...baseProps, draft: "hello".slice(0, k) }));
        });
      }
      const avgKeystrokeMs = (performance.now() - tTypeStart) / 5;
      console.log(
        `[AFTER] 200 turns (400 entries) render: initialMountMs=${mountMs.toFixed(1)} avgDraftKeystrokeMs=${avgKeystrokeMs.toFixed(1)}`,
      );
      expect(entries400.length).toBe(400);
      // 60ms ceiling keeps catching un-memoized 400-entry re-renders (>250ms) without flaking under parallel CPU load.
      expect(avgKeystrokeMs).toBeLessThan(60);
    } finally {
      await act(async () => { root.unmount(); });
      env.cleanup();
    }
  });
});
