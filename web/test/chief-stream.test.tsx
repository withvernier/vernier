import { afterEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import type { DeskEventSourceLike } from "@/api/desk/sse";
import {
  AgentChatOverlayView,
  isScrollNearBottom,
} from "@/features/coordinator/agent-chat-overlay";
import {
  ChiefLiveTurnBubble,
  healStreamingMarkdown,
} from "@/features/coordinator/chief-live-turn-bubble";
import { buildChatEntriesFromTurns } from "@/features/coordinator/use-chief-chat-history";
import {
  attachChiefStreamSSE,
  buildChiefStreamUrl,
  cancelChiefTurn,
  createInitialChiefStreamState,
  markTurnCancelling,
  reconcileSettledTurns,
  reduceChiefStreamState,
  type ChiefLiveTurnState,
  type ChiefStreamEvent,
} from "@/features/coordinator/use-chief-stream";
import { getLocale, setLocale } from "@/lib/i18n";
import { makeChiefStatus, makeRunners } from "./coordinator-ui-fixtures";

const originalFetch = globalThis.fetch;
const initialLocale = getLocale();

afterEach(() => {
  globalThis.fetch = originalFetch;
  setLocale(initialLocale, { persist: false, notifyBridge: false });
});

class FakeStreamSource implements DeskEventSourceLike {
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

  emitNamed(type: string, payload: unknown): void {
    const ev = {
      type,
      data: typeof payload === "string" ? payload : JSON.stringify(payload),
    } as unknown as MessageEvent;
    for (const listener of this.listeners.get(type) ?? []) {
      if (typeof listener === "function") listener(ev);
      else listener.handleEvent(ev);
    }
  }
}

function makeLiveTurn(
  overrides: Partial<ChiefLiveTurnState> = {},
): ChiefLiveTurnState {
  return {
    turnId: 22,
    sessionId: 7,
    profileId: "claude",
    phase: "streaming",
    status: "running",
    steps: [
      {
        id: "thinking-2",
        kind: "thinking",
        status: "done",
        summary: "Checking active queue and recent dispatches",
        seq: 2,
      },
      {
        id: "tool-3",
        kind: "tool",
        status: "done",
        toolName: "vrn_brief",
        summary: "Loaded 6 tasks and 1 active run",
        seq: 3,
      },
      {
        id: "tool-5",
        kind: "tool",
        status: "error",
        toolName: "vrn_check",
        summary: "exit=1",
        seq: 5,
      },
    ],
    streamedText: "### Queue overview\n\nAll **VRN-570** checks are ready.",
    usage: {
      inputTokens: 4200,
      outputTokens: 380,
      model: "claude-sonnet-4",
    },
    startedAtMs: Date.parse("2026-12-19T01:00:00Z"),
    lastSeq: 7,
    ...overrides,
  };
}

describe("Chief Coordinator SSE stream client and reducer", () => {
  it("builds stream URLs with optional turn_id and after_seq", () => {
    expect(buildChiefStreamUrl()).toBe("/api/coordinator/chief/stream");
    expect(buildChiefStreamUrl({ turnId: 22 })).toBe(
      "/api/coordinator/chief/stream?turn_id=22",
    );
    expect(buildChiefStreamUrl({ afterSeq: 9 })).toBe(
      "/api/coordinator/chief/stream?after_seq=9",
    );
    expect(buildChiefStreamUrl({ turnId: 22, afterSeq: 9 })).toBe(
      "/api/coordinator/chief/stream?turn_id=22&after_seq=9",
    );
  });

  it("attaches to named SSE frames, invokes lifecycle hooks, and cleans up on detach", () => {
    const source = new FakeStreamSource();
    const events: ChiefStreamEvent[] = [];
    let opens = 0;
    let errors = 0;

    const detach = attachChiefStreamSSE(source, {
      onEvent: (ev) => events.push(ev),
      onOpen: () => {
        opens += 1;
      },
      onError: () => {
        errors += 1;
      },
    });

    source.onopen?.(new Event("open"));
    source.emitNamed("connected", { type: "connected", turn_id: 22 });
    source.emitNamed("turn_start", { type: "turn_start", seq: 1, turn_id: 22, session_id: 7 });
    source.emitNamed("text_delta", { type: "text_delta", seq: 2, turn_id: 22, delta: "Hi" });
    source.emitNamed("turn_end", { type: "turn_end", seq: 3, turn_id: 22, status: "completed" });
    source.onerror?.(new Event("error"));

    expect(opens).toBe(1);
    expect(errors).toBe(1);
    expect(events.map((e) => e.type)).toEqual([
      "connected",
      "turn_start",
      "text_delta",
      "turn_end",
    ]);

    detach();
    expect(source.closed).toBe(true);
    expect(source.onmessage).toBeNull();
  });

  it("reduces turn lifecycle, coalesces thinking, pairs tools, deduplicates seq, and prevents replay duplication", () => {
    let state = createInitialChiefStreamState();
    const apply = (ev: ChiefStreamEvent) => {
      state = reduceChiefStreamState(state, ev, 1_700_000_000_000);
    };

    apply({ type: "connected", turn_id: 0 });
    expect(state.connected).toBe(true);

    apply({ type: "turn_start", seq: 1, turn_id: 22, session_id: 7, profile_id: "claude" });
    expect(state.activeTurnId).toBe(22);
    expect(state.turns[22]?.phase).toBe("thinking");

    // Coalesce consecutive thinking deltas into one step
    apply({ type: "step", seq: 2, turn_id: 22, kind: "thinking", delta: "Checking ", summary: "Checking" });
    apply({ type: "step", seq: 3, turn_id: 22, kind: "thinking", delta: "queue...", summary: "queue..." });
    expect(state.turns[22]?.steps).toHaveLength(1);
    expect(state.turns[22]?.steps[0]?.summary).toBe("Checking queue...");

    // Tool start closes thinking and enters tools phase; tool end pairs and flags error
    apply({ type: "step", seq: 4, turn_id: 22, kind: "tool_start", tool_name: "vrn_brief", summary: "brief" });
    expect(state.turns[22]?.phase).toBe("tools");
    expect(state.turns[22]?.steps[0]?.status).toBe("done");
    expect(state.turns[22]?.steps[1]?.status).toBe("running");

    apply({ type: "step", seq: 5, turn_id: 22, kind: "tool_end", tool_name: "vrn_brief", summary: "ok", is_error: false });
    expect(state.turns[22]?.steps[1]?.status).toBe("done");
    expect(state.turns[22]?.steps[1]?.summary).toBe("ok");

    // Text deltas accumulate and duplicate seq frames are ignored
    apply({ type: "text_delta", seq: 6, turn_id: 22, delta: "Hello " });
    apply({ type: "text_delta", seq: 7, turn_id: 22, delta: "world" });
    apply({ type: "text_delta", seq: 6, turn_id: 22, delta: "Hello " });
    apply({ type: "text_delta", seq: 7, turn_id: 22, delta: "world" });
    expect(state.turns[22]?.streamedText).toBe("Hello world");
    expect(state.turns[22]?.phase).toBe("streaming");

    // Reconnect replay with coalesced prefix does not duplicate existing text
    apply({ type: "connected", turn_id: 22 });
    apply({ type: "turn_start", seq: 1, turn_id: 22 });
    apply({ type: "text_delta", seq: 8, turn_id: 22, delta: "Hello world!" });
    expect(state.turns[22]?.streamedText).toBe("Hello world!");

    // Usage and cards_generating
    apply({ type: "usage", seq: 9, turn_id: 22, input_tokens: 1500, output_tokens: 200, model: "claude-sonnet-4" });
    expect(state.turns[22]?.usage).toEqual({
      inputTokens: 1500,
      outputTokens: 200,
      model: "claude-sonnet-4",
    });

    apply({ type: "step", seq: 10, turn_id: 22, kind: "cards_generating", summary: "Generating action cards..." });
    expect(state.turns[22]?.phase).toBe("cards_generating");

    // Cancel preserves partial streamed text on turn_end
    state = markTurnCancelling(state, 22);
    expect(state.turns[22]?.phase).toBe("cancelling");

    apply({ type: "turn_end", seq: 11, turn_id: 22, status: "cancelled", error_message: "context canceled" });
    expect(state.activeTurnId).toBeNull();
    expect(state.turns[22]?.phase).toBe("done");
    expect(state.turns[22]?.status).toBe("cancelled");
    expect(state.turns[22]?.streamedText).toBe("Hello world!");
  });

  it("reconciles settled turns from polling fallback when SSE is absent", () => {
    let state = createInitialChiefStreamState();
    state = reduceChiefStreamState(state, { type: "turn_start", seq: 1, turn_id: 30 });
    expect(state.activeTurnId).toBe(30);

    state = reconcileSettledTurns(state, [{ id: 30, status: "completed" }]);
    expect(state.activeTurnId).toBeNull();
    expect(state.turns[30]?.phase).toBe("done");
    expect(state.turns[30]?.status).toBe("completed");
  });

  it("calls POST /api/coordinator/chief/turns/{id}/cancel via deskFetch with X-VRN-Desk header", async () => {
    const calls: Array<{ url: string; method: string; deskHeader: string | null }> = [];
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const headers = new Headers(init?.headers);
      calls.push({
        url: String(input),
        method: String(init?.method ?? "GET"),
        deskHeader: headers.get("X-VRN-Desk"),
      });
      return new Response(JSON.stringify({ cancelled: true, turn_id: 22 }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;

    const res = await cancelChiefTurn(22);
    expect(res).toEqual({ cancelled: true, turn_id: 22 });
    expect(calls).toEqual([
      {
        url: "/api/coordinator/chief/turns/22/cancel",
        method: "POST",
        deskHeader: "1",
      },
    ]);
  });
});

describe("Unified Live Turn Bubble, Cancelled Rendering, and Smart Scroll", () => {
  it("merges running DB turn and active stream into ONE live bubble with no duplicate spinner bar or Ход #N (running)", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const entries = buildChatEntriesFromTurns([
      {
        id: 22,
        session_id: 7,
        trigger_batch_id: "b22",
        trigger_kinds: ["operator"],
        trigger_rev: 50,
        input_digest: "d22",
        packet_bytes: 512,
        status: "running",
        started_at: "2026-12-19T01:00:00Z",
        operator_instruction: "Проверь текущую волну",
        turn_summary: "",
      },
    ]);

    const html = renderToStaticMarkup(
      React.createElement(AgentChatOverlayView, {
        chiefStatus: makeChiefStatus(),
        sessions: [makeChiefStatus().session!],
        selectedSessionId: null,
        onSelectSession: () => {},
        cards: [],
        chatEntries: entries,
        runners: makeRunners(),
        chiefProfile: "claude",
        onChangeChiefProfile: () => {},
        enabled: true,
        busyAction: "chief-wake",
        runningSinceMs: Date.parse("2026-12-19T01:00:00Z"),
        liveTurn: makeLiveTurn(),
        onWake: () => {},
        onCancelTurn: () => {},
        onResetSession: () => {},
        onDecideCard: () => {},
        onClose: () => {},
      }),
    );

    expect(html).toContain("Проверь текущую волну");
    expect(html).not.toContain("Ход #22 (running)");
    expect(html).not.toContain('data-agent-chat-running="true"');
    expect(html.match(/data-chief-live-bubble="true"/g)).toHaveLength(1);
    expect(html).toContain('data-chief-live-turn="22"');
    expect(html).toContain('data-chief-live-usage="true"');
    expect(html).toContain("claude-sonnet-4");
    expect(html).toContain('data-chief-live-stop="true"');
    expect(html).toContain("Остановить");
    expect(html).toContain('data-chief-live-steps="true"');
    expect(html).toContain('data-slot="markdown-prose"');
    expect(html).toContain("Queue overview");
    expect(html).toContain('data-chief-live-caret="true"');
  });

  it("renders expanded step trail, calm pre-text status, and disabled cancelling button cleanly", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const expandedHtml = renderToStaticMarkup(
      React.createElement(ChiefLiveTurnBubble, {
        liveTurn: makeLiveTurn({
          phase: "cards_generating",
          steps: [
            ...makeLiveTurn().steps,
            {
              id: "cards-9",
              kind: "cards_generating",
              status: "running",
              summary: "Generating action cards...",
              seq: 9,
            },
          ],
        }),
        initialStepsOpen: true,
        onCancel: () => {},
      }),
    );
    expect(expandedHtml).toContain('aria-expanded="true"');
    expect(expandedHtml).toContain('data-chief-live-step="tool-3"');
    expect(expandedHtml).toContain('data-chief-live-step-status="error"');
    expect(expandedHtml).toContain("vrn_brief");
    expect(expandedHtml).toContain("Готовлю карточки действий...");

    const preTextCancellingHtml = renderToStaticMarkup(
      React.createElement(ChiefLiveTurnBubble, {
        liveTurn: makeLiveTurn({
          phase: "cancelling",
          steps: [],
          streamedText: "",
          usage: null,
        }),
        onCancel: () => {},
      }),
    );
    expect(preTextCancellingHtml).toContain('data-chief-live-status="true"');
    expect(preTextCancellingHtml).toContain("Останавливаю ход агента...");
    expect(preTextCancellingHtml).toContain("Останавливаю...");
    expect(preTextCancellingHtml).toContain("disabled");
  });

  it("renders cancelled turns calmly with neutral badge, preserving partial summary and hiding raw context canceled", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const entries = buildChatEntriesFromTurns([
      {
        id: 22,
        session_id: 7,
        trigger_batch_id: "b22",
        trigger_kinds: ["operator"],
        trigger_rev: 50,
        input_digest: "d22",
        packet_bytes: 512,
        status: "cancelled",
        started_at: "2026-12-19T01:00:00Z",
        ended_at: "2026-12-19T01:00:12Z",
        operator_instruction: "Разбери очередь",
        turn_summary: "",
        error_message: "context canceled",
      },
      {
        id: 23,
        session_id: 7,
        trigger_batch_id: "b23",
        trigger_kinds: ["operator"],
        trigger_rev: 51,
        input_digest: "d23",
        packet_bytes: 512,
        status: "cancelled",
        started_at: "2026-12-19T01:01:00Z",
        ended_at: "2026-12-19T01:01:04Z",
        operator_instruction: "Отмена до текста",
        turn_summary: "",
        error_message: "context canceled",
      },
    ]);

    const html = renderToStaticMarkup(
      React.createElement(AgentChatOverlayView, {
        chiefStatus: makeChiefStatus(),
        sessions: [makeChiefStatus().session!],
        selectedSessionId: null,
        onSelectSession: () => {},
        cards: [],
        chatEntries: entries,
        runners: makeRunners(),
        chiefProfile: "claude",
        onChangeChiefProfile: () => {},
        enabled: true,
        busyAction: null,
        liveTurns: {
          22: makeLiveTurn({
            turnId: 22,
            phase: "done",
            status: "cancelled",
            streamedText: "Частичный отчёт по задачам готов.",
          }),
        },
        onWake: () => {},
        onResetSession: () => {},
        onDecideCard: () => {},
        onClose: () => {},
      }),
    );

    expect(html.match(/data-agent-chat-cancelled-badge="true"/g)).toHaveLength(2);
    expect(html).toContain("остановлено");
    expect(html).toContain("Частичный отчёт по задачам готов.");
    expect(html).toContain("Ход остановлен оператором.");
    expect(html).not.toContain("context canceled");
    expect(html).not.toContain("border-danger-border");
  });

  // Keep the original regression ID. The active chat now owns this flow.
  it("embeds compact ChiefLiveTurnBubble inside CoordinatorChiefChat and respects near-bottom scroll threshold", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const html = renderToStaticMarkup(
      React.createElement(AgentChatOverlayView, {
        sessions: [makeChiefStatus().session!],
        selectedSessionId: null,
        onSelectSession: () => {},
        runners: [],
        onChangeChiefProfile: () => {},
        onClose: () => {},
        chiefProfile: "claude",
        chiefStatus: makeChiefStatus(),
        cards: [],
        chatEntries: buildChatEntriesFromTurns([
          {
            id: 25,
            session_id: 7,
            trigger_batch_id: "b25",
            trigger_kinds: ["operator"],
            trigger_rev: 52,
            input_digest: "d25",
            packet_bytes: 256,
            status: "running",
            started_at: "2026-12-19T01:02:00Z",
            operator_instruction: "Сводка",
            turn_summary: "",
          },
        ]),
        enabled: true,
        busyAction: "chief-wake",
        liveTurn: makeLiveTurn({ turnId: 25 }),
        onWake: () => {},
        onCancelTurn: () => {},
        onResetSession: () => {},
        onDecideCard: () => {},
      }),
    );

    expect(html.match(/data-chief-live-bubble="true"/g)).toHaveLength(1);
    expect(html).not.toContain("Ход #25 (running)");

    // Near-bottom threshold is strictly < 120px
    expect(
      isScrollNearBottom({ scrollHeight: 1000, scrollTop: 500, clientHeight: 400 }),
    ).toBe(true);
    expect(
      isScrollNearBottom({ scrollHeight: 1000, scrollTop: 480, clientHeight: 400 }),
    ).toBe(false);
    expect(
      isScrollNearBottom({ scrollHeight: 1000, scrollTop: 100, clientHeight: 400 }),
    ).toBe(false);
  });

  it("auto-closes unterminated code fences, bold spans, and links during streaming while leaving completed turns untouched", () => {
    expect(healStreamingMarkdown("```ts\nconst x = 1;")).toBe("```ts\nconst x = 1;\n```");
    expect(healStreamingMarkdown("Status: **in progress")).toBe("Status: **in progress**");
    expect(healStreamingMarkdown("See [docs](https://example.test/guide")).toBe(
      "See [docs](streamdown:incomplete-link)",
    );
    expect(healStreamingMarkdown("```ts\nconst x = 1;\n```")).toBe("```ts\nconst x = 1;\n```");

    const streamingBoldHtml = renderToStaticMarkup(
      React.createElement(ChiefLiveTurnBubble, {
        liveTurn: makeLiveTurn({
          phase: "streaming",
          streamedText: "Checking **VRN-730",
        }),
      }),
    );
    expect(streamingBoldHtml).toContain("<strong>VRN-730</strong>");
    expect(streamingBoldHtml).not.toContain("**VRN-730");

    const streamingLinkHtml = renderToStaticMarkup(
      React.createElement(ChiefLiveTurnBubble, {
        liveTurn: makeLiveTurn({
          phase: "streaming",
          streamedText: "Open [spec](https://example.test/spec",
        }),
      }),
    );
    expect(streamingLinkHtml).toContain(">spec</a>");
    expect(streamingLinkHtml).not.toContain("[spec](https://");

    const streamingFenceHtml = renderToStaticMarkup(
      React.createElement(ChiefLiveTurnBubble, {
        liveTurn: makeLiveTurn({
          phase: "streaming",
          streamedText: "Example:\n```go\nfunc main() {}",
        }),
      }),
    );
    expect(streamingFenceHtml).toContain('data-slot="markdown-code-block"');
    expect(streamingFenceHtml).toContain('class="language-go"');
    expect(streamingFenceHtml).toContain("func main() {}");

    // Completed turns (phase === "done") must NOT apply remend healing.
    const completedHtml = renderToStaticMarkup(
      React.createElement(ChiefLiveTurnBubble, {
        liveTurn: makeLiveTurn({
          phase: "done",
          status: "completed",
          streamedText: "Literal **unclosed marker",
        }),
      }),
    );
    expect(completedHtml).toContain("Literal **unclosed marker");
    expect(completedHtml).not.toContain("<strong>unclosed marker</strong>");
  });
});
