import { expect, it } from "bun:test";
import { QueryClient, QueryClientProvider, QueryObserver } from "@tanstack/react-query";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { getGetStateQueryKey } from "@/api/generated/desk";
import type { StateSnapshot } from "@/api/generated/model";
import { attachDeskSSE, useDeskSync, type DeskEventSourceLike } from "@/api/desk/sse";
import { overrideGlobals } from "./with-window";

it("bounds a continuous SSE burst by its first event and cancels pending work on detach", () => {
  const events = Object.assign(new EventTarget(), {
    onopen: null, onerror: null, onmessage: null, close() {},
  }) as DeskEventSourceLike & EventTarget;
  let now = 0;
  let id = 0;
  const timers = new Map<number, { at: number; flush: () => void }>();
  const restore = overrideGlobals({
    setTimeout(flush: () => void, ms: number) {
      timers.set(++id, { at: now + ms, flush });
      return id;
    },
    clearTimeout(key: number) { timers.delete(key); },
  });
  const calls: string[] = [];
  const detach = attachDeskSSE(events, {
    invalidateState: () => calls.push("state"),
    invalidateKnowledge: () => calls.push("knowledge"),
    invalidateClaims: () => calls.push("claims"),
  });
  const emit = (kind: string) => events.dispatchEvent(
    Object.assign(new Event("update"), { data: JSON.stringify({ kind, rev: now }) }),
  );
  try {
    for (now = 0; now < 450; now += 50) {
      for (const [key, timer] of timers) {
        if (timer.at > now) continue;
        timers.delete(key);
        timer.flush();
      }
      emit(now === 150 ? "git" : "progress");
    }
    expect(calls).toEqual(["state", "knowledge", "claims", "state"]);
    expect(timers.size).toBe(1);
    events.onerror?.(new Event("error"));
    events.onopen?.(new Event("open"));
    expect(calls.slice(4)).toEqual(["state", "knowledge", "claims"]);
    expect(timers.size).toBe(0);
    emit("decision");
    expect(timers.size).toBe(1);
  } finally {
    detach();
    restore();
  }
  expect(timers.size).toBe(0);
  expect(events.onmessage).toBeNull();
});

function snapshot(rev: number): StateSnapshot {
  return { data: { rev }, project: "demo", scope: "project", repos: {}, unblocks: {}, merges: [] };
}

function syncFor(client: QueryClient) {
  let sync!: ReturnType<typeof useDeskSync>;
  function Probe() {
    sync = useDeskSync("live");
    return null;
  }
  renderToStaticMarkup(createElement(QueryClientProvider, { client }, createElement(Probe)));
  return sync;
}

it("joins an active state fetch and awaits the next snapshot without waiting for later waves", async () => {
  const client = new QueryClient();
  const key = getGetStateQueryKey();
  client.setQueryData(key, snapshot(1));
  const requests: { signal: AbortSignal; finish: (data: StateSnapshot) => void }[] = [];
  const observer = new QueryObserver(client, {
    queryKey: key,
    staleTime: Infinity,
    queryFn: ({ signal }) => new Promise<StateSnapshot>((finish) => requests.push({ signal, finish })),
  });
  const stop = observer.subscribe(() => {});
  try {
    const { invalidateAll } = syncFor(client);
    const initial = observer.refetch();
    let done = false;
    const action = invalidateAll().then(() => { done = true; });
    const burst = Array.from({ length: 10 }, () => invalidateAll());
    expect(requests).toHaveLength(1);
    expect(requests[0].signal.aborted).toBe(false);

    requests[0].finish(snapshot(2));
    await initial;
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(done).toBe(false);
    expect(client.getQueryData<StateSnapshot>(key)?.data).toEqual({ rev: 2 });
    expect(requests).toHaveLength(2);

    const later = invalidateAll();
    requests[1].finish(snapshot(3));
    await Promise.all([action, ...burst]);
    expect(done).toBe(true);
    expect(client.getQueryData<StateSnapshot>(key)?.data).toEqual({ rev: 3 });
    expect(requests).toHaveLength(3);

    requests[2].finish(snapshot(4));
    await later;
    expect(client.getQueryData<StateSnapshot>(key)?.data).toEqual({ rev: 4 });
    expect(requests.every(({ signal }) => !signal.aborted)).toBe(true);
  } finally {
    stop();
    client.clear();
  }
});
