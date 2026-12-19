import { describe, expect, it } from "bun:test";
import { attachDeskSSE, type DeskEventSourceLike } from "@/api/desk/sse";
import {
  applyNativeNotifyStatus,
  dispatchNativeCommand,
  type NativeCommandOptions,
} from "@/app/use-macos-bridge";
import {
  MacosBadgePayloadSchema,
  MacosMenuStatePayloadSchema,
  MacosNotifyControlActionSchema,
  MacosNotifyDismissPayloadSchema,
  MacosNotifyPayloadSchema,
  parseDeskSSEEvent,
  parseMacOSBridgeEvent,
  parseMacosNativeCommand,
  parseMacosNotifyStatus,
  safeParseWithSchema,
} from "@/lib/runtime-schemas";

class FakeEventSource implements DeskEventSourceLike {
  onopen: ((ev: Event) => unknown) | null = null;
  onerror: ((ev: Event) => unknown) | null = null;
  onmessage: ((ev: MessageEvent) => unknown) | null = null;
  listeners = new Map<string, Set<EventListenerOrEventListenerObject>>();
  closed = false;

  addEventListener(type: string, listener: EventListenerOrEventListenerObject) {
    let set = this.listeners.get(type);
    if (!set) {
      set = new Set();
      this.listeners.set(type, set);
    }
    set.add(listener);
  }

  removeEventListener(type: string, listener: EventListenerOrEventListenerObject) {
    this.listeners.get(type)?.delete(listener);
  }

  emitRaw(type: string, data: unknown) {
    const ev = { type, data } as unknown as MessageEvent;
    for (const listener of this.listeners.get(type) ?? []) {
      if (typeof listener === "function") listener(ev);
      else listener.handleEvent(ev);
    }
  }

  close() {
    this.closed = true;
  }
}

const wait = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));

describe("runtime-schemas: Desk SSE validation", () => {
  it("accepts valid SSE events, normalizes kind, and preserves forward-compatible fields", () => {
    const stateEv = parseDeskSSEEvent(
      JSON.stringify({
        rev: 42,
        kind: "  Coordinator ",
        task: "VRN-449",
        request: 7,
        ts: "2026-04-12T10:00:00Z",
        futureField: { version: 2 },
      }),
    );
    expect(stateEv.ok).toBe(true);
    if (stateEv.ok) {
      expect(stateEv.data.kind).toBe("coordinator");
      expect(stateEv.data.rev).toBe(42);
      expect((stateEv.data as Record<string, unknown>).futureField).toEqual({ version: 2 });
    }

    const heartbeat = parseDeskSSEEvent(JSON.stringify({ ts: "2026-04-12T10:00:15Z" }));
    expect(heartbeat.ok).toBe(true);
    if (heartbeat.ok) expect(heartbeat.data.kind).toBe("heartbeat");

    const ping = parseDeskSSEEvent({ kind: "PING", ts: "2026-04-12T10:00:30Z" });
    expect(ping.ok).toBe(true);
    if (ping.ok) expect(ping.data.kind).toBe("ping");
  });

  it("rejects malformed JSON, wrong types, missing required fields, and non-objects", () => {
    const invalidInputs: unknown[] = [
      "", "   ", "{not-json", "null", "[]", '"just-a-string"', "123",
      null, undefined, [], 42, {},
      { rev: 10 },
      { rev: 10, kind: "   " },
      { rev: "bad", kind: "state" },
      { rev: -1, kind: "state" },
      { rev: 1.5, kind: "state" },
      { rev: "bad", ts: "2026-04-12T10:00:00Z" },
      { rev: 12, kind: "mail", letter: "99" },
      { rev: 12, kind: "mail", request: -3 },
    ];
    for (const input of invalidInputs) {
      expect(parseDeskSSEEvent(input).ok).toBe(false);
    }
  });

  it("rejects prototype-pollution own keys in JSON and object payloads", () => {
    expect(
      parseDeskSSEEvent('{"rev":1,"kind":"mail","__proto__":{"polluted":true}}').ok,
    ).toBe(false);
    expect(
      parseDeskSSEEvent('{"rev":2,"kind":"state","meta":{"constructor":{"prototype":{"x":1}}}}').ok,
    ).toBe(false);
    expect(parseDeskSSEEvent({ rev: 3, kind: "git", prototype: {} }).ok).toBe(false);
  });

  it("drops malformed SSE frames safely in attachDeskSSE without breaking subsequent valid events", async () => {
    const source = new FakeEventSource();
    let stateCount = 0;
    let knowledgeCount = 0;

    const detach = attachDeskSSE(
      source,
      {
        invalidateState: () => { stateCount += 1; },
        invalidateKnowledge: () => { knowledgeCount += 1; },
      },
      20,
    );

    source.emitRaw("update", "{broken-json");
    source.emitRaw("update", JSON.stringify({ rev: "bad", kind: "state" }));
    source.emitRaw("update", JSON.stringify(null));
    source.emitRaw("update", JSON.stringify([]));
    source.emitRaw("update", '{"rev":9,"kind":"git","__proto__":{"polluted":true}}');
    source.emitRaw("update", JSON.stringify({ ts: "2026-04-12T10:00:00Z" }));
    await wait(45);
    expect(stateCount).toBe(0);
    expect(knowledgeCount).toBe(0);

    source.emitRaw("update", JSON.stringify({ rev: 11, kind: "git", extra: "ok" }));
    await wait(45);
    expect(stateCount).toBe(1);
    expect(knowledgeCount).toBe(1);

    detach();
  });
});

describe("runtime-schemas: WKWebView / macOS bridge validation", () => {
  it("validates native commands, notify status, unified bridge events, and outbound payloads", () => {
    expect(parseMacosNativeCommand("agent-workspace").ok).toBe(true);
    expect(parseMacosNativeCommand("agent-workspace:/tmp").ok).toBe(false);
    expect(parseMacosNativeCommand("refresh")).toEqual({ ok: true, data: "refresh" });
    expect(parseMacosNativeCommand("open:VRN-449")).toEqual({ ok: true, data: "open:VRN-449" });

    const status = parseMacosNotifyStatus({
      status: "granted",
      enabled: true,
      toastMessage: "OK",
      toastKind: "success",
      futureNativeFlag: 1,
    });
    expect(status.ok).toBe(true);
    if (status.ok) {
      expect(status.data.enabled).toBe(true);
      expect((status.data as Record<string, unknown>).futureNativeFlag).toBe(1);
    }

    expect(
      parseMacosNotifyStatus({ status: "denied", enabled: false, toastMessage: null }).ok,
    ).toBe(true);
    expect(parseMacOSBridgeEvent({ type: "command", payload: "coordinator" }).ok).toBe(true);
    expect(
      parseMacOSBridgeEvent({
        type: "notify-status",
        payload: { status: "granted", enabled: false },
      }).ok,
    ).toBe(true);

    expect(safeParseWithSchema(MacosBadgePayloadSchema, 3).ok).toBe(true);
    expect(safeParseWithSchema(MacosBadgePayloadSchema, -1).ok).toBe(false);
    expect(safeParseWithSchema(MacosNotifyControlActionSchema, "status").ok).toBe(true);
    expect(
      safeParseWithSchema(MacosNotifyPayloadSchema, {
        id: "k1", title: "VRN-449", body: "Body", code: "VRN-449",
      }).ok,
    ).toBe(true);
    expect(safeParseWithSchema(MacosNotifyDismissPayloadSchema, { ids: ["k1"] }).ok).toBe(true);
    expect(
      safeParseWithSchema(MacosMenuStatePayloadSchema, {
        project: "vernier",
        pending: [{ code: "VRN-449", title: "Zod", level: "L2" }],
        activeRuns: [{ code: "VRN-449", title: "Zod", part: "R2" }],
      }).ok,
    ).toBe(true);
  });

  it("rejects malformed macOS commands, notify status, and prototype keys", () => {
    const badCommands: unknown[] = [
      null, undefined, 123, {}, [], "", "unknown-action",
      "open:", "open:   ", "open:VRN-1\nrm", `open:${"A".repeat(129)}`,
    ];
    for (const cmd of badCommands) expect(parseMacosNativeCommand(cmd).ok).toBe(false);

    const badStatuses: unknown[] = [
      null, undefined, [], "granted", {},
      { status: "", enabled: true },
      { status: "granted", enabled: "yes" },
      { status: "granted" },
      { status: "granted", enabled: true, toastKind: "fatal" },
      { status: "granted", enabled: true, toastMessage: 42 },
      JSON.parse('{"status":"granted","enabled":true,"__proto__":{"a":1}}'),
      { status: "granted", enabled: true, constructor: "bad" },
    ];
    for (const payload of badStatuses) expect(parseMacosNotifyStatus(payload).ok).toBe(false);

    expect(parseMacOSBridgeEvent(null).ok).toBe(false);
    expect(parseMacOSBridgeEvent([]).ok).toBe(false);
    expect(parseMacOSBridgeEvent({ type: "unknown", payload: "refresh" }).ok).toBe(false);
  });

  it("wires dispatchNativeCommand and applyNativeNotifyStatus safely without throwing", () => {
    const opened: string[] = [];
    let refreshed = 0;
    const opts: NativeCommandOptions = {
      setKitOpen: () => {},
      setActiveOverlay: () => {},
      toggleOverlay: () => {},
      openPrimaryEntity: (code) => opened.push(code),
      openStreamSheet: () => {},
      setNewTaskOpen: () => {},
      setDark: () => {},
      refresh: () => { refreshed += 1; },
    };

    expect(dispatchNativeCommand(null, opts)).toBe(false);
    expect(dispatchNativeCommand("open:   ", opts)).toBe(false);
    expect(dispatchNativeCommand("bogus", opts)).toBe(false);
    expect(dispatchNativeCommand("open:VRN-449", opts)).toBe(true);
    expect(dispatchNativeCommand("refresh", opts)).toBe(true);
    expect(opened).toEqual(["VRN-449"]);
    expect(refreshed).toBe(1);

    const enabledHistory: boolean[] = [];
    const toasts: Array<{ kind: string; message: string }> = [];
    const callbacks = {
      setEnabled: (v: boolean) => enabledHistory.push(v),
      notifyToast: (kind: string, message: string) => toasts.push({ kind, message }),
    };

    expect(applyNativeNotifyStatus(null, callbacks)).toBe(false);
    expect(applyNativeNotifyStatus({ status: "granted", enabled: "nope" }, callbacks)).toBe(false);
    expect(
      applyNativeNotifyStatus(
        { status: "granted", enabled: true, toastMessage: "Enabled", toastKind: "success" },
        callbacks,
      ),
    ).toBe(true);
    expect(enabledHistory).toEqual([true]);
    expect(toasts).toEqual([{ kind: "success", message: "Enabled" }]);
  });
});
