import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryObserver } from "@tanstack/react-query";
import { executeDeskDecision } from "@/api/desk/decision-refresh";
import {
  attachDeskSSE,
  type DeskEventSourceLike,
  getLiveFallbackPollMs,
  invalidateDeskState,
} from "@/api/desk/sse";
import { getGetDaySummaryQueryKey, getGetStateQueryKey } from "@/api/generated/desk";
import type { StateSnapshot } from "@/api/generated/model";
import { DeskApiError } from "@/api/mutator";
import { mapSnapshotToLiveItems } from "@/api/use-desk-data";

const originalFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = originalFetch;
});

function wait(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

function makeSource(): DeskEventSourceLike {
  return {
    onopen: null,
    onerror: null,
    onmessage: null,
    addEventListener() {},
    removeEventListener() {},
    close() {},
  };
}

describe("desk SSE sync and 409 decision retry", () => {
  it("F6: triggers state invalidation when connected carries a valid rev and skips when rev is absent", async () => {
    const source = makeSource();
    const stateRevs: Array<number | undefined> = [];
    let knowledgeHits = 0;
    let claimsHits = 0;
    let poll: number | false = 5000;

    const detach = attachDeskSSE(
      source,
      {
        invalidateState: (rev) => stateRevs.push(rev),
        invalidateKnowledge: () => {
          knowledgeHits += 1;
        },
        invalidateClaims: () => {
          claimsHits += 1;
        },
        onConnectionChange: (connected) => {
          poll = getLiveFallbackPollMs("live", connected);
        },
      },
      5,
    );

    try {
      source.onopen?.(new Event("open"));
      expect(poll).toBe(false);

      // Handshake without rev does not trigger a spurious refetch.
      source.onmessage?.({
        data: JSON.stringify({ kind: "connected", ts: "2026-12-21T00:00:00Z" }),
      } as MessageEvent);
      await wait(20);
      expect(stateRevs).toEqual([]);
      expect(knowledgeHits).toBe(0);
      expect(claimsHits).toBe(0);

      // Handshake with rev=43 must forward minRev=43 so a stale rev=42 snapshot refreshes.
      source.onmessage?.({
        data: JSON.stringify({ kind: "connected", rev: 43, ts: "2026-12-21T00:00:01Z" }),
      } as MessageEvent);
      await wait(20);
      expect(stateRevs).toEqual([43]);
      expect(knowledgeHits).toBe(0);
      expect(claimsHits).toBe(0);
      expect(poll).toBe(false);

      // Subsequent mutating event continues forwarding rev normally.
      source.onmessage?.({
        data: JSON.stringify({ kind: "decision", rev: 44, ts: "2026-12-21T00:00:02Z" }),
      } as MessageEvent);
      await wait(20);
      expect(stateRevs).toEqual([43, 44]);
      expect(claimsHits).toBe(1);
    } finally {
      detach();
    }
  });

  it("F7: invalidates stale detail and daySummary caches independently when state.rev already meets targetRev", async () => {
    const client = new QueryClient();
    const stateKey = getGetStateQueryKey();
    const detailKey = ["/api/tasks/VRN-1"] as const;
    const letterKey = ["/api/letters/7"] as const;
    const dayKey = getGetDaySummaryQueryKey();

    client.setQueryData(stateKey, { data: { rev: 43 } });
    client.setQueryData(detailKey, { rev: 42 });
    client.setQueryData(letterKey, { rev: 43 });
    client.setQueryData(dayKey, { rev: 42 });

    let stateFetches = 0;
    const stateObserver = new QueryObserver(client, {
      queryKey: stateKey,
      staleTime: Infinity,
      queryFn: async () => {
        stateFetches += 1;
        return {
          project: "repo",
          scope: "local",
          repos: {},
          merges: [],
          unblocks: {},
          data: { rev: 44 },
        } as StateSnapshot;
      },
    });
    const stop = stateObserver.subscribe(() => {});

    try {

      // state is already at 43, letter detail is at 43, but task detail and daySummary lag at 42.
      await invalidateDeskState(client, 43);
      expect(stateFetches).toBe(0);
      expect(client.getQueryState(stateKey)?.isInvalidated).toBe(false);
      expect(client.getQueryState(detailKey)?.isInvalidated).toBe(true);
      expect(client.getQueryState(dayKey)?.isInvalidated).toBe(true);
      expect(client.getQueryState(letterKey)?.isInvalidated).toBe(false);

      // Once detail and daySummary catch up to rev=43, repeating rev=43 invalidates nothing.
      client.setQueryData(detailKey, { rev: 43 });
      client.setQueryData(dayKey, { rev: 43 });
      await invalidateDeskState(client, 43);
      expect(stateFetches).toBe(0);
      expect(client.getQueryState(detailKey)?.isInvalidated).toBe(false);
      expect(client.getQueryState(dayKey)?.isInvalidated).toBe(false);
      expect(client.getQueryState(letterKey)?.isInvalidated).toBe(false);

      // Advancing to rev=44 invalidates all lagging caches and fetches state.
      await invalidateDeskState(client, 44);
      expect(stateFetches).toBe(1);
      expect(client.getQueryState(detailKey)?.isInvalidated).toBe(true);
      expect(client.getQueryState(dayKey)?.isInvalidated).toBe(true);
      expect(client.getQueryState(letterKey)?.isInvalidated).toBe(true);
    } finally {
      stop();
      client.clear();
    }
  });

  it("F8: treats absent spec and explicit spec:null as equal on 409 retry while blocking real spec changes", async () => {
    const stale = "Карточка изменилась.";
    const task = {
      id: "task",
      number: 7,
      title: "Plan",
      kind: "work",
      state: "plan_review",
      updated_rev: 42,
      request: 21,
      history: [
        {
          id: 21,
          plan: 1,
          body: "Reviewed plan",
          decision: "",
          at: "2026-03-15T09:00:00Z",
        },
      ],
    };
    const snap = {
      project: "repo",
      scope: "local",
      repos: {},
      merges: [],
      unblocks: {},
      data: { rev: 42, tasks: [task], letters: [] },
    } as unknown as StateSnapshot;

    const cases: Array<{
      extra: Record<string, unknown>;
      expectedCalls: number;
      expectedResult: number | string;
    }> = [
      { extra: {}, expectedCalls: 2, expectedResult: 46 },
      { extra: { spec: null }, expectedCalls: 2, expectedResult: 46 },
      { extra: { spec: undefined }, expectedCalls: 2, expectedResult: 46 },
      { extra: { spec: "unchanged" }, expectedCalls: 1, expectedResult: stale },
    ];

    for (const { extra, expectedCalls, expectedResult } of cases) {
      const fresh = structuredClone(snap) as {
        data: { rev: number; tasks: Array<{ history: Array<Record<string, unknown>> }> };
      };
      fresh.data.rev = 45;
      Object.assign(fresh.data.tasks[0].history[0], extra);
      globalThis.fetch = (async () => Response.json(fresh)) as unknown as typeof fetch;

      let calls = 0;
      const result = await executeDeskDecision(
        {
          targets: mapSnapshotToLiveItems(snap).items,
          initialRev: 42,
          defaultRepo: "repo",
          verdict: "approved",
          postAction: async () => {
            calls += 1;
            if (calls === 1) throw new DeskApiError(409, stale);
            return { rev: 46 };
          },
          postMerge: async () => {
            throw new Error("unexpected merge");
          },
        },
        snap,
      ).catch((err: Error) => err.message);

      expect(calls).toBe(expectedCalls);
      expect(result).toBe(expectedResult);
    }
  });
});
