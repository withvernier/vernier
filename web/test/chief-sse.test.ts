import { afterEach, describe, expect, it } from "bun:test";
import type { DeskEventSourceLike } from "@/api/desk/sse";
import {
  attachChiefCoordinatorSSE,
  type ChiefSSEEvent,
  getChiefUnreadCount,
  incrementChiefUnread,
  markChiefRead,
  parseChiefSSEPayload,
  subscribeChiefUnread,
  subscribeSharedChiefSSE,
} from "@/features/coordinator/chief-sse";

class FakeEventSource implements DeskEventSourceLike {
  readonly listeners = new Map<string, Set<(ev: Event) => void>>();
  onopen: ((ev: Event) => void) | null = null;
  onmessage: ((ev: MessageEvent) => void) | null = null;
  onerror: ((ev: Event) => void) | null = null;
  closed = false;

  addEventListener(type: string, listener: EventListenerOrEventListenerObject): void {
    const fn = typeof listener === "function" ? listener : (ev: Event) => listener.handleEvent(ev);
    let set = this.listeners.get(type);
    if (!set) {
      set = new Set();
      this.listeners.set(type, set);
    }
    set.add(fn);
  }

  removeEventListener(type: string, listener: EventListenerOrEventListenerObject): void {
    const fn = typeof listener === "function" ? listener : null;
    if (!fn) return;
    this.listeners.get(type)?.delete(fn);
  }

  emit(type: string, payload: unknown): void {
    const data = typeof payload === "string" ? payload : JSON.stringify(payload);
    const ev = { data } as MessageEvent;
    for (const fn of this.listeners.get(type) ?? []) {
      fn(ev);
    }
  }

  emitMessage(payload: unknown): void {
    const data = typeof payload === "string" ? payload : JSON.stringify(payload);
    this.onmessage?.({ data } as MessageEvent);
  }

  close(): void {
    this.closed = true;
  }
}

afterEach(() => {
  markChiefRead();
});

describe("parseChiefSSEPayload", () => {
  it("parses supported event kinds with optional fields and normalizes case", () => {
    expect(
      parseChiefSSEPayload(
        JSON.stringify({ kind: "  COORDINATOR_TURN ", rev: 12, task: "VRN-718", request: 4 }),
      ),
    ).toEqual({
      kind: "coordinator_turn",
      rev: 12,
      task: "VRN-718",
      request: 4,
    });

    expect(parseChiefSSEPayload(JSON.stringify({ kind: "coordinator_card", rev: 7 }))).toEqual({
      kind: "coordinator_card",
      rev: 7,
      task: undefined,
      request: undefined,
    });
    expect(parseChiefSSEPayload(JSON.stringify({ kind: "coordinator_intake" }))).toEqual({
      kind: "coordinator_intake",
      rev: undefined,
      task: undefined,
      request: undefined,
    });
    expect(parseChiefSSEPayload(JSON.stringify({ kind: "autonomy", rev: 3 }))).toEqual({
      kind: "autonomy",
      rev: 3,
      task: undefined,
      request: undefined,
    });
  });

  it("rejects empty, non-string, malformed JSON, and unknown event kinds", () => {
    expect(parseChiefSSEPayload(null)).toBeNull();
    expect(parseChiefSSEPayload(42)).toBeNull();
    expect(parseChiefSSEPayload("   ")).toBeNull();
    expect(parseChiefSSEPayload("{bad json")).toBeNull();
    expect(parseChiefSSEPayload(JSON.stringify({ kind: "coordinator" }))).toBeNull();
    expect(parseChiefSSEPayload(JSON.stringify({ kind: "task_updated" }))).toBeNull();
    expect(parseChiefSSEPayload(JSON.stringify({ rev: 1 }))).toBeNull();
  });
});

describe("attachChiefCoordinatorSSE", () => {
  it("delivers all distinct event kinds arriving within the same debounce window", async () => {
    const source = new FakeEventSource();
    const received: ChiefSSEEvent[] = [];
    const detach = attachChiefCoordinatorSSE(source, (ev) => received.push(ev), 25);

    try {
      source.emit("update", { kind: "coordinator_turn", rev: 1, task: "VRN-1" });
      source.emit("coordinator_card", { kind: "coordinator_card", rev: 2, request: 9 });
      source.emit("coordinator_intake", { kind: "coordinator_intake", rev: 3 });
      source.emit("autonomy", { kind: "autonomy", rev: 4 });

      expect(received).toEqual([]);
      await new Promise((resolve) => setTimeout(resolve, 60));

      expect(received).toEqual([
        { kind: "coordinator_turn", rev: 1, task: "VRN-1", request: undefined },
        { kind: "coordinator_card", rev: 2, task: undefined, request: 9 },
        { kind: "coordinator_intake", rev: 3, task: undefined, request: undefined },
        { kind: "autonomy", rev: 4, task: undefined, request: undefined },
      ]);
    } finally {
      detach();
    }
  });

  it("coalesces bursts of the same event kind while keeping distinct kinds intact", async () => {
    const source = new FakeEventSource();
    const received: ChiefSSEEvent[] = [];
    const detach = attachChiefCoordinatorSSE(source, (ev) => received.push(ev), 25);

    try {
      source.emit("update", { kind: "coordinator_turn", rev: 10, task: "VRN-10" });
      source.emit("update", { kind: "coordinator_card", rev: 11 });
      source.emit("update", { kind: "coordinator_turn", rev: 12, task: "VRN-12" });
      source.emitMessage({ kind: "coordinator_card", rev: 13, request: 5 });

      await new Promise((resolve) => setTimeout(resolve, 60));

      expect(received).toEqual([
        { kind: "coordinator_turn", rev: 12, task: "VRN-12", request: undefined },
        { kind: "coordinator_card", rev: 13, task: undefined, request: 5 },
      ]);
    } finally {
      detach();
    }
  });

  it("flushes synchronously when debounceMs is zero and ignores invalid payloads", () => {
    const source = new FakeEventSource();
    const received: ChiefSSEEvent[] = [];
    const detach = attachChiefCoordinatorSSE(source, (ev) => received.push(ev), 0);

    try {
      source.emit("update", "not-json");
      source.emit("update", { kind: "unknown_kind" });
      source.emit("update", { kind: "autonomy", rev: 5 });
      expect(received).toEqual([{ kind: "autonomy", rev: 5, task: undefined, request: undefined }]);
    } finally {
      detach();
    }
  });

  it("cancels pending debounce timer and tears down listeners on cleanup", async () => {
    const source = new FakeEventSource();
    const received: ChiefSSEEvent[] = [];
    const detach = attachChiefCoordinatorSSE(source, (ev) => received.push(ev), 30);

    source.emit("update", { kind: "coordinator_turn", rev: 21 });
    source.emit("update", { kind: "autonomy", rev: 22 });
    detach();

    expect(source.closed).toBe(true);
    expect(source.onmessage).toBeNull();
    for (const set of source.listeners.values()) {
      expect(set.size).toBe(0);
    }

    await new Promise((resolve) => setTimeout(resolve, 60));
    expect(received).toEqual([]);
  });

  it("stops remaining batch delivery if listener detaches during flush", async () => {
    const source = new FakeEventSource();
    const received: ChiefSSEEvent[] = [];
    let detach: () => void = () => {};
    detach = attachChiefCoordinatorSSE(
      source,
      (ev) => {
        received.push(ev);
        detach();
      },
      20,
    );

    source.emit("update", { kind: "coordinator_turn", rev: 1 });
    source.emit("update", { kind: "coordinator_card", rev: 2 });

    await new Promise((resolve) => setTimeout(resolve, 50));
    expect(received).toHaveLength(1);
    expect(received[0]?.kind).toBe("coordinator_turn");
    expect(source.closed).toBe(true);
  });
});

describe("chief unread store and shared SSE subscription", () => {
  it("tracks unread counts and notifies subscribers on changes", () => {
    markChiefRead();
    expect(getChiefUnreadCount()).toBe(0);
    let notifications = 0;
    const unsub = subscribeChiefUnread(() => {
      notifications += 1;
    });
    try {
      incrementChiefUnread(2);
      expect(getChiefUnreadCount()).toBe(2);
      incrementChiefUnread();
      expect(getChiefUnreadCount()).toBe(3);
      markChiefRead();
      expect(getChiefUnreadCount()).toBe(0);
      expect(notifications).toBe(3);
    } finally {
      unsub();
    }
  });

  it("shares a single EventSource across subscribers and closes when the last unsubscribes", async () => {
    const created: FakeEventSource[] = [];
    const originalEventSource = globalThis.EventSource;
    class MockEventSource extends FakeEventSource {
      constructor(_url: string) {
        super();
        created.push(this);
      }
    }
    (globalThis as unknown as { EventSource: unknown }).EventSource = MockEventSource;

    const a: ChiefSSEEvent[] = [];
    const b: ChiefSSEEvent[] = [];
    const unsubA = subscribeSharedChiefSSE((ev) => a.push(ev));
    const unsubB = subscribeSharedChiefSSE((ev) => b.push(ev));

    try {
      expect(created).toHaveLength(1);
      created[0].emit("update", { kind: "coordinator_turn", rev: 1 });
      created[0].emit("update", { kind: "autonomy", rev: 2 });
      created[0].emit("update", { kind: "coordinator_card", rev: 3 });

      await new Promise((resolve) => setTimeout(resolve, 210));

      expect(a.map((e) => e.kind)).toEqual(["coordinator_turn", "autonomy", "coordinator_card"]);
      expect(b.map((e) => e.kind)).toEqual(["coordinator_turn", "autonomy", "coordinator_card"]);
      // Unread increments for coordinator_turn and coordinator_card, not autonomy
      expect(getChiefUnreadCount()).toBe(2);

      unsubA();
      expect(created[0].closed).toBe(false);
      unsubB();
      expect(created[0].closed).toBe(true);
    } finally {
      unsubA();
      unsubB();
      (globalThis as unknown as { EventSource: unknown }).EventSource = originalEventSource;
    }
  });
});
