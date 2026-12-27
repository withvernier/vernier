import { describe, expect, it } from "bun:test";
import type { Command, StateSnapshot } from "@/api/generated/model";
import { DeskApiError } from "@/api/mutator";
import { executeDecideItemsBatch } from "./commands";
import {
  extractCardConflictIdentityFromSnapshot,
  isConflictError,
  isSafeGlobalRevDrift,
  retryOnceOnGlobalRevDrift,
} from "./conflict-retry";
import type { DeskInboxItem } from "./types";

function makeReviewItem(overrides: Partial<DeskInboxItem> = {}): DeskInboxItem {
  return {
    id: "live-req-601",
    task: "VRN-1335",
    part: "R1",
    title: "Web UI Merge UX",
    kind: "review",
    level: "L2",
    risk: "low",
    riskReason: "Ожидает решения",
    unread: true,
    status: "pending",
    author: "Сдача R1",
    time: "сейчас",
    summary: "Сдача R1",
    body: ["Сдача R1"],
    messages: [],
    unblocks: [],
    paths: ["web/src/api/desk/commands.ts"],
    timeline: [],
    liveRef: { taskId: "task-1335", requestId: 601, partKey: "R1" },
    ...overrides,
  };
}

function makeMergeReturnItem(): DeskInboxItem {
  return makeReviewItem({
    id: "live-merge-1335",
    kind: "merge",
    level: "L4",
    liveRef: {
      taskId: "task-1335",
      requestId: 601,
      partKey: "R1",
      merge: {
        repo: "vernier",
        target: "main",
        targetHead: "0000111122223333",
        source: "work/vrn-1335-r1",
        sha: "deadbeef12345678",
        commits: ["deadbeef12345678"],
        tasks: ["VRN-1335"],
      },
    },
  });
}

function makeSnapshot(rev: number, tasks: Record<string, unknown>[]): StateSnapshot {
  return {
    project: "vernier",
    scope: "local",
    repos: {},
    merges: [],
    unblocks: {},
    data: { rev, tasks, letters: [] },
  } as unknown as StateSnapshot;
}

describe("VRN-1335 R2: conflict-retry identity extraction & fail-closed checks", () => {
  it("recognizes 409 DeskApiError and plain status=409 errors only", () => {
    expect(isConflictError(new DeskApiError(409, "stale rev"))).toBe(true);
    expect(isConflictError({ status: 409 })).toBe(true);
    expect(isConflictError(new DeskApiError(403, "forbidden"))).toBe(false);
    expect(isConflictError(new DeskApiError(500, "internal"))).toBe(false);
    expect(isConflictError(new Error("409"))).toBe(false);
    expect(isConflictError(null)).toBe(false);
  });

  it("extracts card identity from StateSnapshot and fails closed when task/part is missing or closed", () => {
    const item = makeReviewItem();
    const snap = makeSnapshot(100, [
      {
        id: "task-1335",
        number: 1335,
        title: "Web UI",
        kind: "work",
        state: "review_due",
        updated_rev: 88,
        parts: [{ key: "R1", text: "Part 1", request: 601 }],
      },
    ]);

    expect(extractCardConflictIdentityFromSnapshot(snap, item)).toEqual({
      rev: 100,
      identity: {
        taskId: "task-1335",
        partKey: "R1",
        requestId: 601,
        taskUpdatedRev: 88,
      },
    });

    const closedSnap = makeSnapshot(105, [
      {
        id: "task-1335",
        number: 1335,
        title: "Web UI",
        kind: "work",
        state: "done",
        closed_status: "cancelled",
        updated_rev: 88,
        parts: [{ key: "R1", text: "Part 1", request: 601 }],
      },
    ]);
    expect(extractCardConflictIdentityFromSnapshot(closedSnap, item)).toEqual({
      rev: 105,
      identity: null,
    });

    const missingPartSnap = makeSnapshot(105, [
      {
        id: "task-1335",
        number: 1335,
        title: "Web UI",
        kind: "work",
        state: "review_due",
        updated_rev: 88,
        parts: [{ key: "R2", text: "Part 2", request: 602 }],
      },
    ]);
    expect(extractCardConflictIdentityFromSnapshot(missingPartSnap, item)).toEqual({
      rev: 105,
      identity: null,
    });
  });

  it("allows retry ONLY when global rev advanced and requestId/taskUpdatedRev stayed unchanged", () => {
    const expected = {
      taskId: "task-1335",
      partKey: "R1",
      requestId: 601,
      taskUpdatedRev: 88,
    };

    expect(
      isSafeGlobalRevDrift(100, expected, {
        rev: 104,
        identity: { ...expected },
      }),
    ).toBe(true);

    // Same or older global rev -> fail-closed
    expect(
      isSafeGlobalRevDrift(100, expected, { rev: 100, identity: { ...expected } }),
    ).toBe(false);
    expect(
      isSafeGlobalRevDrift(100, expected, { rev: 99, identity: { ...expected } }),
    ).toBe(false);

    // requestId changed -> real card conflict -> fail-closed
    expect(
      isSafeGlobalRevDrift(100, expected, {
        rev: 104,
        identity: { ...expected, requestId: 602 },
      }),
    ).toBe(false);

    // taskUpdatedRev changed -> real card conflict -> fail-closed
    expect(
      isSafeGlobalRevDrift(100, expected, {
        rev: 104,
        identity: { ...expected, taskUpdatedRev: 104 },
      }),
    ).toBe(false);

    // Neither requestId nor taskUpdatedRev anchor -> fail-closed
    expect(
      isSafeGlobalRevDrift(
        100,
        { taskId: "task-1335", partKey: "R1" },
        { rev: 104, identity: { taskId: "task-1335", partKey: "R1" } },
      ),
    ).toBe(false);
  });

  it("retries strictly once on 409 global rev drift and fails closed on second 409, non-409, or fetcher failure", async () => {
    const expected = { taskId: "task-1335", partKey: "R1", requestId: 601, taskUpdatedRev: 88 };
    const seenRevs: number[] = [];
    let fetches = 0;

    const okResult = await retryOnceOnGlobalRevDrift({
      initialRev: 100,
      expectedIdentity: expected,
      fetchFreshState: async () => {
        fetches += 1;
        return { rev: 105, identity: { ...expected } };
      },
      execute: async (rev, attempt) => {
        seenRevs.push(rev);
        if (attempt === 1) throw new DeskApiError(409, "stale rev");
        return { rev: rev + 1 };
      },
    });
    expect(okResult).toEqual({ rev: 106 });
    expect(seenRevs).toEqual([100, 105]);
    expect(fetches).toBe(1);

    // Second 409 must NOT trigger a third attempt
    let attempts = 0;
    let fetchesSecond = 0;
    const secondConflict = new DeskApiError(409, "second conflict");
    const errSecond = await retryOnceOnGlobalRevDrift({
      initialRev: 100,
      expectedIdentity: expected,
      fetchFreshState: async () => {
        fetchesSecond += 1;
        return { rev: 105, identity: { ...expected } };
      },
      execute: async (_rev, attempt) => {
        attempts += 1;
        throw attempt === 1 ? new DeskApiError(409, "first conflict") : secondConflict;
      },
    }).catch((e) => e);
    expect(errSecond).toBe(secondConflict);
    expect(attempts).toBe(2);
    expect(fetchesSecond).toBe(1);

    // Non-409 error must NOT fetch fresh state or retry
    let nonConflictFetches = 0;
    const err500 = new DeskApiError(500, "db error");
    const caught500 = await retryOnceOnGlobalRevDrift({
      initialRev: 100,
      expectedIdentity: expected,
      fetchFreshState: async () => {
        nonConflictFetches += 1;
        return { rev: 105, identity: { ...expected } };
      },
      execute: async () => {
        throw err500;
      },
    }).catch((e) => e);
    expect(caught500).toBe(err500);
    expect(nonConflictFetches).toBe(0);

    // Fetcher failure must surface original 409 error
    const orig409 = new DeskApiError(409, "original conflict");
    let fetchFailAttempts = 0;
    const caughtOrig = await retryOnceOnGlobalRevDrift({
      initialRev: 100,
      expectedIdentity: expected,
      fetchFreshState: async () => {
        throw new Error("network down");
      },
      execute: async () => {
        fetchFailAttempts += 1;
        throw orig409;
      },
    }).catch((e) => e);
    expect(caughtOrig).toBe(orig409);
    expect(fetchFailAttempts).toBe(1);
  });
});

describe("VRN-1335 R2: executeDecideItemsBatch auto-retry on 409 global rev drift", () => {
  const baseTask = {
    id: "task-1335",
    number: 1335,
    title: "Web UI Merge UX",
    kind: "work",
    state: "review_due",
    updated_rev: 88,
    parts: [{ key: "R1", text: "Part 1", request: 601 }],
  };
  const unrelatedTask = {
    id: "task-9999",
    number: 9999,
    title: "Other task",
    kind: "work",
    state: "in_progress",
    updated_rev: 105,
    parts: [{ key: "R1", text: "Other", request: 999 }],
  };

  it("auto-retries L2 approve and return mutations once with fresh rev and new command_id when only global rev drifted", async () => {
    const item = makeReviewItem();
    const beforeSnap = makeSnapshot(100, [baseTask]);
    const afterSnap = makeSnapshot(105, [baseTask, unrelatedTask]);

    for (const verdict of ["approved", "returned"] as const) {
      const sent: Command[] = [];
      let fetches = 0;
      const nextRev = await executeDecideItemsBatch({
        targets: [item],
        verdict,
        reason: verdict === "returned" ? "Нужно поправить проверку" : undefined,
        initialRev: 100,
        postAction: async (cmd) => {
          sent.push(cmd);
          if (sent.length === 1) throw new DeskApiError(409, "stale rev");
          return { rev: cmd.Rev + 1 };
        },
        postMerge: async () => {
          throw new Error("unexpected merge");
        },
        conflictRetry: {
          snapshot: beforeSnap,
          fetchFreshState: async () => {
            fetches += 1;
            return afterSnap;
          },
        },
      });

      expect(nextRev).toBe(106);
      expect(fetches).toBe(1);
      expect(sent).toHaveLength(2);
      expect(sent[0].Action).toBe(verdict === "approved" ? "approve" : "return");
      expect(sent[0].Rev).toBe(100);
      expect(sent[1].Rev).toBe(105);
      expect(sent[0].command_id).not.toBe(sent[1].command_id);
    }
  });

  it("auto-retries return_merge once on global rev drift while failing closed on L4 merge approve", async () => {
    const mergeItem = makeMergeReturnItem();
    const beforeSnap = makeSnapshot(100, [{ ...baseTask, state: "merge_due" }]);
    const afterSnap = makeSnapshot(107, [{ ...baseTask, state: "merge_due" }, unrelatedTask]);

    const sentActions: Command[] = [];
    const nextRev = await executeDecideItemsBatch({
      targets: [mergeItem],
      verdict: "returned",
      reason: "Вернуть из merge_due",
      initialRev: 100,
      defaultRepo: "vernier",
      postAction: async (cmd) => {
        sentActions.push(cmd);
        if (sentActions.length === 1) throw new DeskApiError(409, "stale rev");
        return { rev: cmd.Rev + 1 };
      },
      postMerge: async () => {
        throw new Error("unexpected merge");
      },
      conflictRetry: {
        snapshot: beforeSnap,
        fetchFreshState: async () => afterSnap,
      },
    });
    expect(nextRev).toBe(108);
    expect(sentActions).toHaveLength(2);
    expect(sentActions[0].Action).toBe("return_merge");
    expect(sentActions[0].Rev).toBe(100);
    expect(sentActions[1].Rev).toBe(107);

    // L4 merge approve must NOT blindly retry on 409
    let mergeCalls = 0;
    let mergeFetches = 0;
    const mergeErr = new DeskApiError(409, "merge conflict");
    const caught = await executeDecideItemsBatch({
      targets: [mergeItem],
      verdict: "approved",
      initialRev: 100,
      postAction: async () => ({ rev: 101 }),
      postMerge: async () => {
        mergeCalls += 1;
        throw mergeErr;
      },
      conflictRetry: {
        snapshot: beforeSnap,
        fetchFreshState: async () => {
          mergeFetches += 1;
          return afterSnap;
        },
      },
    }).catch((e) => e);
    expect(caught).toBe(mergeErr);
    expect(mergeCalls).toBe(1);
    expect(mergeFetches).toBe(0);
  });

  it("fails closed and surfaces original 409 when target card request_id or updated_rev changed", async () => {
    const item = makeReviewItem();
    const beforeSnap = makeSnapshot(100, [baseTask]);
    const changedSnapshots = [
      makeSnapshot(105, [{ ...baseTask, updated_rev: 105 }]),
      makeSnapshot(105, [
        { ...baseTask, parts: [{ key: "R1", text: "Part 1", request: 602 }] },
      ]),
    ];

    for (const freshSnap of changedSnapshots) {
      const sent: Command[] = [];
      const origErr = new DeskApiError(409, "Карточка изменилась.");
      const caught = await executeDecideItemsBatch({
        targets: [item],
        verdict: "returned",
        reason: "Доработать",
        initialRev: 100,
        postAction: async (cmd) => {
          sent.push(cmd);
          throw origErr;
        },
        postMerge: async () => ({ rev: 101 }),
        conflictRetry: {
          snapshot: beforeSnap,
          fetchFreshState: async () => freshSnap,
        },
      }).catch((e) => e);

      expect(caught).toBe(origErr);
      expect(sent).toHaveLength(1);
    }
  });
});
