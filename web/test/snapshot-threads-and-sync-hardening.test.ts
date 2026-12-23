import { describe, expect, it } from "bun:test";
import { QueryClient, QueryObserver } from "@tanstack/react-query";
import { mapResultRisk } from "@/api/desk/snapshot-provenance";
import { mapThreadLetter } from "@/api/desk/snapshot-threads";
import { mapSnapshotToLiveItems } from "@/api/desk/snapshot";
import { invalidateDeskState } from "@/api/desk/sse-state-sync";
import type { RawLetter, RawTask } from "@/api/desk/types";
import { getGetStateQueryKey, getGetTaskDetailQueryKey } from "@/api/generated/desk";
import { getLocale, setLocale } from "@/lib/i18n";
import { buildStreamEntities } from "@/lib/stream-entities";

function letter(id: number, overrides: Partial<RawLetter> = {}): RawLetter {
  return {
    id,
    title: `Letter ${id}`,
    body: `Body ${id}`,
    sender: "Operator",
    status: "accepted",
    task: null,
    thread: "shared-thread",
    created_at: "2026-12-17T00:00:00Z",
    ...overrides,
  };
}

function snapshot(letters: RawLetter[], tasks: RawTask[] = []) {
  return mapSnapshotToLiveItems({
    data: { letters, tasks },
    merges: [],
    unblocks: {},
    project: "project",
    repos: {},
    scope: "local",
  });
}

const question = { options: ["Continue", "Pause"], answer: null };
const change = { part: "R1", before: "v1", change: "v2", verdict: null };

describe("snapshot thread actions", () => {
  it("uses the newest unanswered questionnaire even when a later one is answered", () => {
    const { items: [item] } = snapshot([
      letter(13, { options: ["Older"] }),
      letter(14, question),
      letter(15, { options: ["Done"], answer: "Done" }),
    ]);

    expect(item.status).toBe("pending");
    expect(item.unread).toBe(true);
    expect(item.kind).toBe("question");
    expect(item.liveRef?.letterId).toBe(14);
    expect(item.liveRef?.options).toEqual(question.options);
    expect(item.liveRef?.answer).toBeNull();
  });

  it("targets an unresolved critical change when the questionnaire has been answered", () => {
    const { items: [item] } = snapshot([
      letter(14, { ...question, answer: "Continue" }),
      letter(15, { critical: change }),
    ]);

    expect(item.status).toBe("pending");
    expect(item.kind).toBe("review");
    expect(item.level).toBe("L3");
    expect(item.part).toBe("R1");
    expect(item.liveRef?.letterId).toBe(15);
    expect(item.liveRef?.critical).toEqual(change);
    expect(item.liveRef?.options).toBeUndefined();
  });

  it("uses the open critical change even when a later change has a verdict", () => {
    const { items: [item] } = snapshot([
      letter(14, { critical: change }),
      letter(15, { critical: { ...change, part: "R2", verdict: "approved" } }),
    ]);

    expect(item.status).toBe("pending");
    expect(item.kind).toBe("review");
    expect(item.part).toBe("R1");
    expect(item.liveRef?.letterId).toBe(14);
    expect(item.liveRef?.critical).toEqual(change);
  });

  it("keeps the card controls on one letter when both kinds of action are open", () => {
    const { items: [item] } = snapshot([
      letter(14, question),
      letter(15, { critical: change }),
    ]);

    expect(item.status).toBe("pending");
    expect(item.kind).toBe("question");
    expect(item.liveRef?.letterId).toBe(14);
    expect(item.liveRef?.options).toEqual(question.options);
    expect(item.liveRef?.critical).toBeNull();
  });

  it("preserves both controls when the questionnaire and change share a letter", () => {
    const { items: [item] } = snapshot([letter(14, { ...question, critical: change })]);

    expect(item.liveRef?.letterId).toBe(14);
    expect(item.liveRef?.options).toEqual(question.options);
    expect(item.liveRef?.critical).toEqual(change);
  });

  it("keeps a dismissed unanswered question out of the waiting queue", () => {
    const { items: [item] } = snapshot([
      letter(14, { ...question, status: "dismissed" }),
    ]);

    expect(item.status).toBe("dismissed");
    expect(item.unread).toBe(false);
    expect(item.threadLetters?.[0].options).toEqual(question.options);
  });

  for (const obsolete of [
    { status: "obsolete" },
    { status: "OBSOLETE", obsolete: false },
    { status: "open", obsolete: true },
  ]) {
    it(`marks the thread and letter obsolete for ${JSON.stringify(obsolete)}`, () => {
      const { items: [item] } = snapshot([letter(14, { ...question, ...obsolete })]);

      expect(item.obsolete).toBe(true);
      expect(item.status).toBe("approved");
      expect(item.unread).toBe(false);
      expect(item.threadLetters?.[0].obsolete).toBe(true);
      expect(item.liveRef?.options).toBeUndefined();
    });
  }

  it("recognizes an obsolete status when mapping onto a cached letter", () => {
    const previous = mapThreadLetter(letter(14, question));
    const mapped = mapThreadLetter(letter(14, { status: "obsolete" }), { existing: previous });

    expect(mapped.obsolete).toBe(true);
    expect(mapped.options).toEqual(question.options);
  });

  it("updates a status-derived obsolete flag when fresher detail changes the status", () => {
    const existing = mapThreadLetter(letter(14, { status: "obsolete" }));

    expect(mapThreadLetter(letter(14), { existing }).obsolete).toBe(false);
  });

  for (const linkedId of [14, 15, 16]) {
    it(`attaches the entire thread to the task linked from letter ${linkedId}`, () => {
      const task = { id: "task-7", number: 7, title: "Work", kind: "work", state: "in_work" };
      const letters = [14, 15, 16].map((id) =>
        letter(id, { task: id === linkedId ? task.id : null }),
      );
      const { items, reviews, tasks } = snapshot(letters, [task]);
      const entities = buildStreamEntities(tasks, items, reviews);

      expect(entities.map(({ code }) => code)).toEqual(["VRN-7"]);
      expect(entities[0].letters.map(({ id }) => id)).toEqual([14, 15, 16]);
    });
  }
});

it("localizes fallback risk labels and preserves a supplied label", () => {
  const previous = getLocale();
  const options = { persist: false, notifyBridge: false };
  try {
    setLocale("en", options);
    expect(["low", "medium", "high"].map((tier) => mapResultRisk({ tier })?.label))
      .toEqual(["Low risk", "Medium risk", "High risk"]);
    expect(mapResultRisk({ tier: "HIGH" })?.label).toBe("High risk");
    expect(mapResultRisk({ tier: "unknown" })?.label).toBeUndefined();
    setLocale("es", options);
    expect(mapResultRisk({ tier: "medium" })?.label).toBe("Riesgo medio");
    setLocale("ru", options);
    expect(mapResultRisk({ tier: "high" })?.label).toBe("Высокий риск");
    expect(mapResultRisk({ tier: "high", label: "Custom" })?.label).toBe("Custom");
  } finally {
    setLocale(previous, options);
  }
});

describe("SSE refresh for the full group summary", () => {
  const groupKey = getGetStateQueryKey({
    mode: "summary",
    closed_limit: 1000,
    include_sources: false,
  });
  const stateKey = getGetStateQueryKey();
  const detailKey = getGetTaskDetailQueryKey("VRN-7");

  for (const rev of [10, undefined]) {
    it(`invalidates inactive snapshots and detail on ${rev ?? "an unconditional refresh"}`, async () => {
      const client = new QueryClient();
      const keys = [stateKey, groupKey, detailKey];
      client.setQueryData(stateKey, { data: { rev: 9 } });
      client.setQueryData(groupKey, { data: { rev: 9 } });
      client.setQueryData(detailKey, { rev: 9 });

      try {
        await invalidateDeskState(client, 9);
        expect(keys.map((key) => client.getQueryState(key)?.isInvalidated))
          .toEqual([false, false, false]);

        await invalidateDeskState(client, rev);
        expect(keys.map((key) => client.getQueryState(key)?.isInvalidated))
          .toEqual([true, true, true]);
      } finally {
        client.clear();
      }
    });
  }

  it("lets a mounted group summary catch up independently of the base snapshot", async () => {
    const client = new QueryClient();
    client.setQueryData(stateKey, { data: { rev: 10 } });
    let finishInitial!: (data: { data: { rev: number } }) => void;
    const initial = new Promise<{ data: { rev: number } }>((resolve) => {
      finishInitial = resolve;
    });
    let requests = 0;
    const stop = new QueryObserver(client, {
      queryKey: groupKey,
      queryFn: () => ++requests === 1 ? initial : Promise.resolve({ data: { rev: 10 } }),
      staleTime: 60_000,
    }).subscribe(() => {});

    try {
      const refreshed = invalidateDeskState(client, 10);
      expect(requests).toBe(1);
      finishInitial({ data: { rev: 9 } });
      await refreshed;

      expect(requests).toBe(2);
      expect(client.getQueryData(groupKey)).toEqual({ data: { rev: 10 } });
      expect(client.getQueryState(stateKey)?.isInvalidated).toBe(false);
    } finally {
      stop();
      client.clear();
    }
  });
});
