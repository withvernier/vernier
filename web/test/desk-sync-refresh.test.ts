import { expect, it } from "bun:test";
import { QueryClient, QueryClientProvider, QueryObserver } from "@tanstack/react-query";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  getGetClaimsQueryKey,
  getGetDaySummaryQueryKey,
  getGetKnowledgeQueryKey,
  getGetStateQueryKey,
} from "@/api/generated/desk";
import type { StateSnapshot } from "@/api/generated/model";
import {
  attachDeskSSE,
  createStateRefresh,
  invalidateDeskState,
  useDeskSync,
  type DeskEventSourceLike,
} from "@/api/desk/sse";
import { runDecideItems } from "@/api/desk/use-desk-mutations";
import type { DeskInboxItem } from "@/api/desk/types";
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

it("deduplicates createStateRefresh by minRev when loaded or in-flight state already meets targetRev", async () => {
  const client = new QueryClient();
  const key = getGetStateQueryKey();
  client.setQueryData(key, snapshot(10));
  const requests: { finish: (data: StateSnapshot) => void }[] = [];
  const observer = new QueryObserver(client, {
    queryKey: key,
    staleTime: Infinity,
    queryFn: () => new Promise<StateSnapshot>((finish) => requests.push({ finish })),
  });
  const stop = observer.subscribe(() => {});
  try {
    const refreshState = createStateRefresh(client);

    // Already loaded at rev=10: same or older minRev skips fetching completely.
    await refreshState(10);
    await refreshState(9);
    expect(requests).toHaveLength(0);

    // Mutation triggers fetch for rev=11; SSE delivers rev=11 while fetch #1 is still in-flight.
    const mutationRefresh = refreshState(11);
    expect(requests).toHaveLength(1);
    const sseSameRev = refreshState(11);
    const sseOlderRev = refreshState(10);
    expect(requests).toHaveLength(1);

    requests[0].finish(snapshot(11));
    await Promise.all([mutationRefresh, sseSameRev, sseOlderRev]);
    // Fetch #1 already satisfied rev >= 11 -> no second GET /api/state is queued.
    expect(requests).toHaveLength(1);
    expect(client.getQueryData<StateSnapshot>(key)?.data).toEqual({ rev: 11 });

    // SSE arriving right after fetch #1 with rev=11 also skips fetching.
    await refreshState(11);
    expect(requests).toHaveLength(1);

    // Newer external SSE (rev=13) during a fetch that resolves to rev=12 MUST queue fetch #2.
    const fetchFor12 = refreshState(12);
    expect(requests).toHaveLength(2);
    const sseNewer = refreshState(13);
    requests[1].finish(snapshot(12));
    await fetchFor12;
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(requests).toHaveLength(3);

    requests[2].finish(snapshot(13));
    await sseNewer;
    expect(client.getQueryData<StateSnapshot>(key)?.data).toEqual({ rev: 13 });
  } finally {
    stop();
    client.clear();
  }
});

it("forwards max ev.rev from attachDeskSSE and forces unconditional refresh on reconnect", () => {
  const events = Object.assign(new EventTarget(), {
    onopen: null, onerror: null, onmessage: null, close() {},
  }) as DeskEventSourceLike & EventTarget;
  const timers = new Map<number, () => void>();
  let id = 0;
  const restore = overrideGlobals({
    setTimeout(flush: () => void) {
      timers.set(++id, flush);
      return id;
    },
    clearTimeout(key: number) { timers.delete(key); },
  });
  const stateRevs: Array<number | undefined> = [];
  const detach = attachDeskSSE(events, {
    invalidateState: (minRev) => stateRevs.push(minRev),
    invalidateKnowledge: () => {},
  });
  try {
    events.dispatchEvent(Object.assign(new Event("update"), { data: JSON.stringify({ kind: "decision", rev: 21 }) }));
    events.dispatchEvent(Object.assign(new Event("update"), { data: JSON.stringify({ kind: "progress", rev: 25 }) }));
    events.dispatchEvent(Object.assign(new Event("update"), { data: JSON.stringify({ kind: "mail", rev: 23 }) }));
    for (const flush of Array.from(timers.values())) flush();
    timers.clear();
    expect(stateRevs).toEqual([25]);

    events.onerror?.(new Event("error"));
    events.onopen?.(new Event("open"));
    expect(stateRevs).toEqual([25, undefined]);
  } finally {
    detach();
    restore();
  }
});

it("uses targeted state invalidation with minRev for regular decisions and full invalidation for merges", async () => {
  const client = new QueryClient();
  const stateKey = getGetStateQueryKey();
  const dayKey = getGetDaySummaryQueryKey();
  const knowledgeKey = getGetKnowledgeQueryKey();
  const claimsKey = getGetClaimsQueryKey();
  client.setQueryData(stateKey, snapshot(30));
  client.setQueryData(dayKey, { rev: 30 });
  client.setQueryData(knowledgeKey, { rev: 30 });
  client.setQueryData(claimsKey, { claims: [] });

  const stateInvalidations: Array<number | undefined> = [];
  const fullInvalidations: Array<number | undefined> = [];
  const noop = () => {};
  const notify = { success: noop, warning: noop, error: noop };
  const baseItem = {
    id: "item-1",
    task: "VRN-752",
    title: "Decision item",
    kind: "review",
    level: "L2",
    risk: "low",
    unread: true,
    status: "pending",
    author: "agent",
    time: "now",
    summary: "",
    body: [],
    messages: [],
    unblocks: [],
    paths: [],
    timeline: [],
    liveRef: { requestId: 101 },
  } as unknown as DeskInboxItem;

  const okRegular = await runDecideItems(
    {
      liveReady: true,
      rev: 30,
      defaultRepo: "vernier",
      invalidateAll: (minRev) => { fullInvalidations.push(minRev); },
      invalidateState: (minRev) => {
        stateInvalidations.push(minRev);
        return invalidateDeskState(client, minRev);
      },
      setDemoItems: noop,
      setMergeErrorsByCode: noop,
      postAction: async () => ({ rev: 31 }),
      postMerge: async () => ({ rev: 31 }),
      notify,
    },
    [baseItem],
    "approved",
  );
  expect(okRegular).toBe(true);
  expect(stateInvalidations).toEqual([31]);
  expect(fullInvalidations).toEqual([]);
  expect(client.getQueryState(stateKey)?.isInvalidated).toBe(true);
  expect(client.getQueryState(dayKey)?.isInvalidated).toBe(true);
  expect(client.getQueryState(knowledgeKey)?.isInvalidated).toBe(false);
  expect(client.getQueryState(claimsKey)?.isInvalidated).toBe(false);

  const mergeItem = {
    ...baseItem,
    id: "merge-1",
    kind: "merge",
    level: "L4",
    liveRef: {
      merge: { repo: "vernier", target: "main", source: "feat/x", sha: "a".repeat(40), commits: [], tasks: ["VRN-752"] },
    },
  } as unknown as DeskInboxItem;
  const okMerge = await runDecideItems(
    {
      liveReady: true,
      rev: 31,
      defaultRepo: "vernier",
      invalidateAll: (minRev) => { fullInvalidations.push(minRev); },
      invalidateState: (minRev) => { stateInvalidations.push(minRev); },
      setDemoItems: noop,
      setMergeErrorsByCode: noop,
      postAction: async () => ({ rev: 32 }),
      postMerge: async () => ({ rev: 32 }),
      notify,
    },
    [mergeItem],
    "approved",
  );
  expect(okMerge).toBe(true);
  expect(fullInvalidations).toEqual([32]);
  expect(stateInvalidations).toEqual([31]);
  client.clear();
});
