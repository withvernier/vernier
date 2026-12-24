import { afterEach, beforeEach, describe, expect, it } from "bun:test";
import { mock } from "node:test";
import { attachChiefCoordinatorSSE } from "./chief-sse";
import { createSSECoalescer } from "./sse-coalesce";
import { attachCoordinatorSSE } from "./use-coordinator";

class TestEventSource extends EventTarget {
  onopen = null;
  onerror = null;
  onmessage = null;
  closed = false;

  emit(kind: string, fields: Record<string, unknown> = {}, type = "update") {
    this.dispatchEvent(new MessageEvent(type, { data: JSON.stringify({ kind, ...fields }) }));
  }

  close() {
    this.closed = true;
  }
}

function deferredRefresh() {
  let resolve!: () => void;
  let reject!: (reason: Error) => void;
  const promise = new Promise<void>((complete, fail) => {
    resolve = complete;
    reject = fail;
  });
  return { promise, resolve, reject };
}

beforeEach(() => mock.timers.enable({ apis: ["setTimeout"] }));
afterEach(() => mock.timers.reset());

describe("SSE refresh scheduling", () => {
  it("flushes once 100 ms after the final event in a short burst", () => {
    let refreshes = 0;
    const coalescer = createSSECoalescer(() => refreshes++);

    coalescer.schedule();
    mock.timers.tick(60);
    coalescer.schedule();
    mock.timers.tick(99);
    expect(refreshes).toBe(0);
    mock.timers.tick(1);
    expect(refreshes).toBe(1);
    mock.timers.tick(250);
    expect(refreshes).toBe(1);
  });

  it("flushes by 250 ms on each burst of a continuous stream", () => {
    let refreshes = 0;
    const coalescer = createSSECoalescer(() => refreshes++);

    for (let batch = 0; batch < 2; batch++) {
      coalescer.schedule();
      for (let event = 0; event < 6; event++) {
        mock.timers.tick(40);
        coalescer.schedule();
      }
      mock.timers.tick(9);
      expect(refreshes).toBe(batch);
      mock.timers.tick(1);
      expect(refreshes).toBe(batch + 1);
    }
  });

  it("runs one overdue follow-up after a rejected refresh settles", async () => {
    const first = deferredRefresh();
    let refreshes = 0;
    const coalescer = createSSECoalescer(() => {
      refreshes++;
      if (refreshes === 1) return first.promise;
    });

    coalescer.schedule();
    mock.timers.tick(100);
    expect(refreshes).toBe(1);

    for (let event = 0; event < 10; event++) {
      coalescer.schedule();
      mock.timers.tick(30);
    }
    expect(refreshes).toBe(1);
    first.reject(new Error("Refresh failed"));
    await Promise.resolve();
    expect(refreshes).toBe(2);
    mock.timers.tick(250);
    expect(refreshes).toBe(2);
  });

  it("keeps the debounce deadline when a refresh settles before it", async () => {
    const first = deferredRefresh();
    let refreshes = 0;
    const coalescer = createSSECoalescer(() => {
      refreshes++;
      if (refreshes === 1) return first.promise;
    });

    coalescer.schedule();
    mock.timers.tick(100);
    coalescer.schedule();
    mock.timers.tick(50);
    first.resolve();
    await Promise.resolve();
    mock.timers.tick(49);
    expect(refreshes).toBe(1);
    mock.timers.tick(1);
    expect(refreshes).toBe(2);
  });

  it("discards an overdue follow-up when disposed during a refresh", async () => {
    const first = deferredRefresh();
    let refreshes = 0;
    const coalescer = createSSECoalescer(() => {
      refreshes++;
      return first.promise;
    });

    coalescer.schedule();
    mock.timers.tick(100);
    coalescer.schedule();
    mock.timers.tick(100);
    coalescer.dispose();
    first.resolve();
    await Promise.resolve();
    coalescer.schedule();
    mock.timers.tick(250);
    expect(refreshes).toBe(1);
  });
});

describe("coordinator SSE refreshes", () => {
  it("bounds Fleet invalidation under sustained updates and delivers logs immediately", () => {
    const source = new TestEventSource();
    const logs: string[] = [];
    let refreshes = 0;
    const detach = attachCoordinatorSSE(source, {
      onStatusInvalidate: () => refreshes++,
      onLogChunk: (event) => logs.push(event.lines),
    });

    source.emit("coordinator");
    for (let event = 0; event < 6; event++) {
      mock.timers.tick(40);
      source.emit("runner");
    }
    source.emit("coordinator_log", { dispatch_id: 1, line: "started" }, "coordinator_log");
    expect(logs).toEqual(["started"]);
    expect(refreshes).toBe(0);
    mock.timers.tick(10);
    expect(refreshes).toBe(1);

    source.emit("revision");
    detach();
    mock.timers.tick(250);
    expect(refreshes).toBe(1);
    expect(source.closed).toBe(true);
  });

  it("keeps the latest Chief event of each kind while a delivery is in flight", async () => {
    const source = new TestEventSource();
    const first = deferredRefresh();
    const received: Array<number | undefined> = [];
    const detach = attachChiefCoordinatorSSE(source, (event) => {
      received.push(event.rev);
      if (event.rev === 1) return first.promise;
    });

    source.emit("coordinator_turn", { rev: 1 });
    mock.timers.tick(100);
    source.emit("coordinator_card", { rev: 2 });
    source.emit("coordinator_turn", { rev: 3 });
    for (let rev = 4; rev <= 9; rev++) {
      mock.timers.tick(40);
      source.emit("coordinator_card", { rev });
    }
    mock.timers.tick(10);
    expect(received).toEqual([1]);

    first.resolve();
    await new Promise<void>((resolve) => setImmediate(resolve));
    expect(received).toEqual([1, 9, 3]);
    detach();
  });
});
