import { describe, expect, it } from "bun:test";
import { QueryClient, QueryObserver } from "@tanstack/react-query";
import {
  getGetDaySummaryQueryKey,
  getGetStateQueryKey,
  getGetTaskDetailQueryKey,
} from "@/api/generated/desk";
import { invalidateDeskState } from "./sse-state-sync";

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
});
