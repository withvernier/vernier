import { describe, expect, it } from "bun:test";
import { QueryClient, QueryObserver } from "@tanstack/react-query";
import {
  getGetDaySummaryQueryKey,
  getGetLetterDetailQueryKey,
  getGetReviewDetailQueryKey,
  getGetStateQueryKey,
  getGetTaskAttentionQueryKey,
  getGetTaskDetailQueryKey,
} from "@/api/generated/desk";
import { reuseUnchangedEntities, type StreamEntity } from "@/lib/stream-items";
import { getSharedDeskEventSubscriberCount, type DeskEventSourceLike } from "./sse-hub";
import { isDeskActionabilityQueryKey } from "./sse-resilience";
import {
  acquireStandaloneDeskSSE,
  attachDeskSSE,
  invalidateDeskState,
  isDeskSSEConnected,
} from "./sse-state-sync";

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((res) => {
    resolve = res;
  });
  return { promise, resolve };
}

describe("invalidateDeskState in-flight rev catch-up", () => {
  it("refetches daySummary after an in-flight initial GET resolves with an older rev", async () => {
    const client = new QueryClient();
    const dayKey = getGetDaySummaryQueryKey();
    const first = deferred<{ rev: number }>();
    let attempts = 0;

    const observer = new QueryObserver(client, {
      queryKey: dayKey,
      staleTime: 10_000,
      retry: false,
      queryFn: async () => {
        attempts += 1;
        if (attempts === 1) return first.promise;
        return { rev: 43 };
      },
    });
    const stop = observer.subscribe(() => {});

    try {
      expect(attempts).toBe(1);
      expect(client.getQueryState(dayKey)?.fetchStatus).toBe("fetching");

      const pending = invalidateDeskState(client, 43);
      expect(attempts).toBe(1);

      first.resolve({ rev: 42 });
      await pending;

      expect(attempts).toBe(2);
      expect(client.getQueryData(dayKey)).toEqual({ rev: 43 });
      expect(client.getQueryState(dayKey)?.isInvalidated).toBe(false);
      expect(client.getQueryState(dayKey)?.fetchStatus).toBe("idle");
    } finally {
      stop();
      client.clear();
    }
  });

  it("refetches an active task detail query after an in-flight initial GET resolves with an older rev", async () => {
    const client = new QueryClient();
    const detailKey = getGetTaskDetailQueryKey("VRN-280");
    const first = deferred<{ rev: number }>();
    let attempts = 0;

    const observer = new QueryObserver(client, {
      queryKey: detailKey,
      staleTime: 10_000,
      retry: false,
      queryFn: async () => {
        attempts += 1;
        if (attempts === 1) return first.promise;
        return { rev: 44 };
      },
    });
    const stop = observer.subscribe(() => {});

    try {
      expect(attempts).toBe(1);

      // Coalesce multiple updates arriving while the initial GET is still in flight.
      const firstInvalidation = invalidateDeskState(client, 43);
      const secondInvalidation = invalidateDeskState(client, 44);
      expect(attempts).toBe(1);

      first.resolve({ rev: 42 });
      await Promise.all([firstInvalidation, secondInvalidation]);

      expect(attempts).toBe(2);
      expect(client.getQueryData(detailKey)).toEqual({ rev: 44 });
      expect(client.getQueryState(detailKey)?.isInvalidated).toBe(false);
      expect(client.getQueryState(detailKey)?.fetchStatus).toBe("idle");
    } finally {
      stop();
      client.clear();
    }
  });

  it("skips a second fetch when in-flight initial GETs already resolve at or above targetRev", async () => {
    const client = new QueryClient();
    const dayKey = getGetDaySummaryQueryKey();
    const detailKey = getGetTaskDetailQueryKey("VRN-280");
    const dayFirst = deferred<{ rev: number }>();
    const detailFirst = deferred<{ rev: number }>();
    let dayAttempts = 0;
    let detailAttempts = 0;

    const stopDay = new QueryObserver(client, {
      queryKey: dayKey,
      staleTime: 10_000,
      retry: false,
      queryFn: async () => {
        dayAttempts += 1;
        return dayAttempts === 1 ? dayFirst.promise : { rev: 44 };
      },
    }).subscribe(() => {});
    const stopDetail = new QueryObserver(client, {
      queryKey: detailKey,
      staleTime: 10_000,
      retry: false,
      queryFn: async () => {
        detailAttempts += 1;
        return detailAttempts === 1 ? detailFirst.promise : { rev: 44 };
      },
    }).subscribe(() => {});

    try {
      const pending = invalidateDeskState(client, 43);
      dayFirst.resolve({ rev: 43 });
      detailFirst.resolve({ rev: 43 });
      await pending;

      expect(dayAttempts).toBe(1);
      expect(detailAttempts).toBe(1);
      expect(client.getQueryData(dayKey)).toEqual({ rev: 43 });
      expect(client.getQueryData(detailKey)).toEqual({ rev: 43 });
    } finally {
      stopDay();
      stopDetail();
      client.clear();
    }
  });

  it("brings state, task detail, and daySummary to targetRev together and skips refetching unmounted details", async () => {
    const client = new QueryClient();
    const stateKey = getGetStateQueryKey();
    const detailKey = getGetTaskDetailQueryKey("VRN-280");
    const closedDetailKey = getGetTaskDetailQueryKey("VRN-999");
    const dayKey = getGetDaySummaryQueryKey();
    const gate = deferred<void>();
    const attempts = { state: 0, detail: 0, closed: 0, day: 0 };

    const stopState = new QueryObserver(client, {
      queryKey: stateKey,
      staleTime: 10_000,
      retry: false,
      queryFn: async () => {
        attempts.state += 1;
        if (attempts.state === 1) await gate.promise;
        return { data: { rev: attempts.state === 1 ? 42 : 43 } };
      },
    }).subscribe(() => {});
    const stopDetail = new QueryObserver(client, {
      queryKey: detailKey,
      staleTime: 10_000,
      retry: false,
      queryFn: async () => {
        attempts.detail += 1;
        if (attempts.detail === 1) await gate.promise;
        return { rev: attempts.detail === 1 ? 42 : 43 };
      },
    }).subscribe(() => {});
    const stopClosed = new QueryObserver(client, {
      queryKey: closedDetailKey,
      staleTime: 10_000,
      retry: false,
      queryFn: async () => {
        attempts.closed += 1;
        if (attempts.closed === 1) await gate.promise;
        return { rev: attempts.closed === 1 ? 42 : 43 };
      },
    }).subscribe(() => {});
    const stopDay = new QueryObserver(client, {
      queryKey: dayKey,
      staleTime: 10_000,
      retry: false,
      queryFn: async () => {
        attempts.day += 1;
        if (attempts.day === 1) await gate.promise;
        return { rev: attempts.day === 1 ? 42 : 43 };
      },
    }).subscribe(() => {});

    try {
      const pending = invalidateDeskState(client, 43);
      // Unmount one detail observer before its initial fetch resolves.
      stopClosed();
      gate.resolve();
      await pending;

      expect(attempts).toEqual({ state: 2, detail: 2, closed: 1, day: 2 });
      expect(client.getQueryData(stateKey)).toEqual({ data: { rev: 43 } });
      expect(client.getQueryData(detailKey)).toEqual({ rev: 43 });
      expect(client.getQueryData(dayKey)).toEqual({ rev: 43 });
      expect(client.getQueryState(closedDetailKey)?.isInvalidated).toBe(true);
    } finally {
      stopState();
      stopDetail();
      stopDay();
      client.clear();
    }
  });

  it("refetches /api/actionability after an in-flight GET resolves with an older rev and skips stale rev", async () => {
    const client = new QueryClient();
    const actionabilityKey = ["/p/example/api/actionability", "stream", { includeClosed: true }] as const;
    const first = deferred<{ rev: number; items: unknown[] }>();
    let attempts = 0;
    let aborted = 0;

    const stop = new QueryObserver(client, {
      queryKey: actionabilityKey,
      staleTime: 10_000,
      retry: false,
      queryFn: async ({ signal }) => {
        attempts += 1;
        signal.addEventListener("abort", () => {
          aborted += 1;
        });
        if (attempts === 1) return first.promise;
        return { rev: 52, items: [] };
      },
    }).subscribe(() => {});

    try {
      expect(attempts).toBe(1);
      const pending = invalidateDeskState(client, 52);
      expect(aborted).toBe(0);

      first.resolve({ rev: 51, items: [] });
      await pending;

      expect(aborted).toBe(0);
      expect(attempts).toBe(2);
      expect(client.getQueryData(actionabilityKey)).toEqual({ rev: 52, items: [] });

      // Stale rev must not trigger another refetch.
      await invalidateDeskState(client, 52);
      expect(attempts).toBe(2);
    } finally {
      stop();
      client.clear();
    }
  });

  it("matches actionability query keys across plain, project-scoped, and absolute URLs", () => {
    expect(isDeskActionabilityQueryKey(["/api/actionability", "stream"])).toBe(true);
    expect(isDeskActionabilityQueryKey(["/p/demo/api/actionability", "stream"])).toBe(true);
    expect(isDeskActionabilityQueryKey(["https://desk.example/p/demo/api/actionability"])).toBe(true);
    expect(isDeskActionabilityQueryKey(["/api/actionability?include_closed=true"])).toBe(true);
    expect(isDeskActionabilityQueryKey(["/api/actionability-extra"])).toBe(false);
    expect(isDeskActionabilityQueryKey(["/api/state"])).toBe(false);
    expect(isDeskActionabilityQueryKey([123])).toBe(false);
  });

  it("tracks desk SSE connectivity and yields standalone SSE while primary desk SSE is attached", () => {
    const client = new QueryClient();
    const listeners = new Map<string, Set<EventListenerOrEventListenerObject>>();
    const source: DeskEventSourceLike = {
      readyState: 1,
      onopen: null,
      onerror: null,
      onmessage: null,
      addEventListener(type, listener) {
        const set = listeners.get(type) ?? new Set();
        set.add(listener);
        listeners.set(type, set);
      },
      removeEventListener(type, listener) {
        listeners.get(type)?.delete(listener);
      },
      close() {},
    };

    const releaseStandalone = acquireStandaloneDeskSSE(client);
    expect(getSharedDeskEventSubscriberCount()).toBe(1);
    expect(isDeskSSEConnected()).toBe(false);

    const detachPrimary = attachDeskSSE(source, {
      invalidateState: () => {},
      invalidateKnowledge: () => {},
    });
    // Standalone fallback must detach immediately once primary desk SSE attaches.
    expect(getSharedDeskEventSubscriberCount()).toBe(0);

    source.onopen?.(new Event("open"));
    expect(isDeskSSEConnected()).toBe(true);

    source.onerror?.(new Event("error"));
    expect(isDeskSSEConnected()).toBe(false);

    detachPrimary();
    releaseStandalone();
    expect(getSharedDeskEventSubscriberCount()).toBe(0);
    expect(isDeskSSEConnected()).toBe(false);
    client.clear();
  });
});

function watchQuery<T>(
  client: QueryClient,
  queryKey: readonly unknown[],
  queryFn: () => Promise<T>,
): () => void {
  return new QueryObserver(client, {
    queryKey,
    staleTime: 10_000,
    retry: false,
    queryFn,
  }).subscribe(() => {});
}

function createFakeSSE(): DeskEventSourceLike & { emitUpdate: (payload: unknown) => void } {
  const listeners = new Map<string, Set<EventListenerOrEventListenerObject>>();
  return {
    readyState: 1,
    onopen: null,
    onerror: null,
    onmessage: null,
    addEventListener(type, listener) {
      const set = listeners.get(type) ?? new Set();
      set.add(listener);
      listeners.set(type, set);
    },
    removeEventListener(type, listener) {
      listeners.get(type)?.delete(listener);
    },
    close() {},
    emitUpdate(payload: unknown) {
      const ev = { type: "update", data: JSON.stringify(payload) } as unknown as MessageEvent;
      for (const listener of listeners.get("update") ?? []) {
        if (typeof listener === "function") listener(ev);
        else listener.handleEvent(ev);
      }
    },
  };
}

function makeClosedTestEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return {
    id: "VRN-400",
    code: "VRN-400",
    number: 400,
    title: "Closed task",
    kind: "work",
    level: "L2",
    risk: "low",
    riskReason: "",
    origin: "internal",
    isPending: false,
    state: "evidence_complete",
    closedStatus: "done",
    closedReason: null,
    verdict: "approve",
    unread: false,
    time: "2d",
    author: "agent",
    summary: "Done",
    branch: "feat/vrn-400",
    sha: "abc1234",
    parentTaskId: null,
    supersededBy: null,
    lastActivityAt: "2026-12-20T10:00:00Z",
    paths: ["web/src/a.ts"],
    unblocks: [],
    openspecChange: null,
    openspecFiles: [],
    parts: [{ key: "R1", text: "Part 1", state: "accepted", paths: ["web/src/a.ts"], requiredChecks: [] }],
    runs: [],
    inputChecks: [],
    history: [{ id: 10, key: "R1", decision: "approve", at: "2d", reason: "", commitSha: "abc1234" }],
    letters: [{
      id: 1,
      parent: null,
      sender: "agent",
      title: "Done",
      body: "Completed",
      createdAt: "2026-12-20T10:00:00Z",
      timeLabel: "2d",
      status: "resolved",
    }],
    timeline: [],
    markdownBody: "Completed",
    hasConversation: true,
    hasDiff: true,
    ...overrides,
  };
}

describe("targeted SSE detail invalidation by task_key", () => {
  it("invalidates only matching task detail queries when SSE carries task_key, including via 1-arg invalidateState", async () => {
    const client = new QueryClient();
    const source = createFakeSSE();
    const key999 = getGetTaskDetailQueryKey("VRN-999");
    let rev = 42;
    const hits = { state: 0, d280: 0, a280: 0, d999: 0 };
    const stops = [
      watchQuery(client, getGetStateQueryKey(), async () => ({ data: { rev: (hits.state += 1, rev) } })),
      watchQuery(client, getGetTaskDetailQueryKey("VRN-280"), async () => ({ rev: (hits.d280 += 1, rev) })),
      watchQuery(client, getGetTaskAttentionQueryKey("VRN-280"), async () => ({ rev: (hits.a280 += 1, rev) })),
      watchQuery(client, key999, async () => ({ rev: (hits.d999 += 1, rev) })),
    ];
    // Mirrors useDeskSync (sse.ts), which forwards only minRev to invalidateDeskState.
    const detach = attachDeskSSE(
      source,
      { invalidateState: (minRev) => { void invalidateDeskState(client, minRev); }, invalidateKnowledge: () => {} },
      10,
    );
    try {
      await new Promise((r) => setTimeout(r, 15));
      expect(hits).toEqual({ state: 1, d280: 1, a280: 1, d999: 1 });
      rev = 43;
      source.emitUpdate({ kind: "progress", rev: 43, task_key: "vrn-280" });
      await new Promise((r) => setTimeout(r, 35));
      expect(hits).toEqual({ state: 2, d280: 2, a280: 2, d999: 1 });
      expect(client.getQueryState(key999)?.isInvalidated).toBe(false);
    } finally {
      detach();
      for (const stop of stops) stop();
      client.clear();
    }
  });

  it("coalesces multiple task_keys in one debounce window and widens on unscoped event or reconnect", async () => {
    const client = new QueryClient();
    const source = createFakeSSE();
    let rev = 50;
    const hits = { d280: 0, d281: 0, d999: 0 };
    const stops = [
      watchQuery(client, getGetTaskDetailQueryKey("VRN-280"), async () => ({ rev: (hits.d280 += 1, rev) })),
      watchQuery(client, getGetTaskDetailQueryKey("VRN-281"), async () => ({ rev: (hits.d281 += 1, rev) })),
      watchQuery(client, getGetTaskDetailQueryKey("VRN-999"), async () => ({ rev: (hits.d999 += 1, rev) })),
    ];
    const detach = attachDeskSSE(
      source,
      { invalidateState: (minRev, opts) => { void invalidateDeskState(client, minRev, opts); }, invalidateKnowledge: () => {} },
      15,
    );
    try {
      await new Promise((r) => setTimeout(r, 15));
      expect(hits).toEqual({ d280: 1, d281: 1, d999: 1 });
      rev = 52;
      source.emitUpdate({ kind: "progress", rev: 51, task_key: "VRN-280" });
      source.emitUpdate({ kind: "mail", rev: 52, task: "VRN-281" });
      await new Promise((r) => setTimeout(r, 40));
      expect(hits).toEqual({ d280: 2, d281: 2, d999: 1 });

      rev = 54;
      source.emitUpdate({ kind: "progress", rev: 53, task_key: "VRN-280" });
      source.emitUpdate({ kind: "git", rev: 54 });
      await new Promise((r) => setTimeout(r, 40));
      expect(hits).toEqual({ d280: 3, d281: 3, d999: 2 });

      rev = 55;
      source.onerror?.(new Event("error"));
      source.onopen?.(new Event("open"));
      await new Promise((r) => setTimeout(r, 25));
      expect(hits).toEqual({ d280: 4, d281: 4, d999: 3 });
    } finally {
      detach();
      for (const stop of stops) stop();
      client.clear();
    }
  });

  it("resolves UUID task targets via cached state and scopes letter/review detail queries", async () => {
    const client = new QueryClient();
    const uuid280 = "487a434e-ab93-4907-9f48-80f43b723a1f";
    const uuid999 = "99999999-0000-4000-8000-000000000999";
    client.setQueryData(getGetStateQueryKey(), {
      data: { rev: 60, tasks: [{ id: uuid280, number: 280 }, { id: uuid999, number: 999 }] },
    });
    let rev = 60;
    const hits = { d280: 0, d999: 0, r101: 0, r202: 0, l50: 0, l51: 0 };
    const stops = [
      watchQuery(client, getGetTaskDetailQueryKey("VRN-280"), async () => ({ rev: (hits.d280 += 1, rev), task: { id: uuid280, number: 280 } })),
      watchQuery(client, getGetTaskDetailQueryKey("VRN-999"), async () => ({ rev: (hits.d999 += 1, rev), task: { id: uuid999, number: 999 } })),
      watchQuery(client, getGetReviewDetailQueryKey("101"), async () => ({ rev: (hits.r101 += 1, rev) })),
      watchQuery(client, getGetReviewDetailQueryKey("202"), async () => ({ rev: (hits.r202 += 1, rev) })),
      watchQuery(client, getGetLetterDetailQueryKey("50"), async () => ({ rev: (hits.l50 += 1, rev) })),
      watchQuery(client, getGetLetterDetailQueryKey("51"), async () => ({ rev: (hits.l51 += 1, rev) })),
    ];
    try {
      await new Promise((r) => setTimeout(r, 15));
      expect(hits).toEqual({ d280: 1, d999: 1, r101: 1, r202: 1, l50: 1, l51: 1 });
      rev = 61;
      await invalidateDeskState(client, 61, { taskKeys: [uuid280], requestIds: ["101"] });
      expect(hits).toEqual({ d280: 2, d999: 1, r101: 2, r202: 1, l50: 1, l51: 1 });
      rev = 62;
      await invalidateDeskState(client, 62, { taskKeys: ["VRN-280"], letterIds: ["50"] });
      expect(hits).toEqual({ d280: 3, d999: 1, r101: 2, r202: 1, l50: 2, l51: 1 });
    } finally {
      for (const stop of stops) stop();
      client.clear();
    }
  });
});

describe("reuseUnchangedEntities closed-task fast path", () => {
  it("short-circuits unchanged closed entities without recursing into deep nested taskItem", () => {
    let deepReads = 0;
    const prevClosed = makeClosedTestEntity();
    Object.defineProperty(prevClosed, "taskItem", {
      enumerable: true,
      configurable: true,
      get() {
        deepReads += 1;
        return { id: "t-400" };
      },
    });
    const merged = reuseUnchangedEntities([prevClosed], [makeClosedTestEntity()]);
    expect(merged[0]).toBe(prevClosed);
    expect(deepReads).toBe(0);

    // Reopening or mutating closed metadata must invalidate immediately.
    expect(reuseUnchangedEntities(merged, [makeClosedTestEntity({ closedStatus: null, state: "in_progress" })])[0]).not.toBe(prevClosed);
    expect(reuseUnchangedEntities(merged, [makeClosedTestEntity({ closedReason: "Superseded", supersededBy: "VRN-401" })])[0]).not.toBe(prevClosed);

    // Pending evidence_complete entities still run deep comparison for nested changes.
    const prevPending = makeClosedTestEntity({ closedStatus: null, isPending: true });
    const nextPending = makeClosedTestEntity({
      closedStatus: null,
      isPending: true,
      letters: [{ ...prevPending.letters[0], body: "Updated pending note" }],
    });
    const pendingMerged = reuseUnchangedEntities([prevPending], [nextPending]);
    expect(pendingMerged[0]).not.toBe(prevPending);
    expect(pendingMerged[0].letters[0].body).toBe("Updated pending note");
  });
});
