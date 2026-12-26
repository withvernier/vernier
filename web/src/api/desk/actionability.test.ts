import { afterEach, expect, it } from "bun:test";
import { ZodError } from "zod";
import {
  fetchActionability,
  formatActionabilityScheduleBlocker,
  getActionabilityReasonCode,
  getActionabilityScheduleBlocker,
  isActionabilityMergeBlocked,
  isOperatorActionability,
  type TaskActionability,
} from "./actionability";

const task = {
  task_id: "migration",
  lifecycle: "cancelled",
  phase: "done",
  group: "past",
  owner: { kind: "none" },
  reason: "cancelled",
  completion: {
    accepted: false,
    merge_verified: false,
    deployment_confirmed: false,
  },
};
const counts = { mine: 51, other: 1, past: 50, total: 102 };

const originalFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = originalFetch;
});

function mockResponse(body: unknown) {
  globalThis.fetch = (async () => Response.json(body)) as typeof fetch;
}

it("uses the Desk client, forwards page parameters and cancellation, and validates responses", async () => {
  const { signal } = new AbortController();
  const page = { items: [], counts, rev: 14 };
  globalThis.fetch = (async (input, init) => {
    expect(String(input)).toBe("/api/actionability?group=past&limit=5&offset=0");
    expect(init?.method).toBe("GET");
    expect(init?.cache).toBe("no-store");
    expect(init?.signal).toBe(signal);
    return Response.json(page);
  }) as typeof fetch;

  expect(await fetchActionability({ group: "past", limit: 5, offset: 0 }, signal))
    .toEqual(page);

  mockResponse({ ...page, items: [{ ...task, group: "waiting" }] });
  const invalid = await fetchActionability().catch((error: unknown) => error);
  expect(invalid).toBeInstanceOf(ZodError);
  expect((invalid as ZodError).issues.map(({ path }) => path))
    .toEqual([["items", 0, "group"]]);
});

it("derives the total from an actionability server page with group counts", async () => {
  mockResponse({
    items: [task],
    counts: { mine: 51, other: 1, past: 50 },
    rev: 14,
  });

  expect(await fetchActionability({ group: "past", limit: 1 }))
    .toEqual({ items: [task], counts, rev: 14 });
});

it("accepts an empty actionability owner ID", async () => {
  const owner = { kind: "system", id: "" };
  mockResponse({ items: [{ ...task, owner }], counts, rev: 14 });

  const result = await fetchActionability();
  expect(result.items[0]?.owner).toEqual(owner);
});

it("forwards include_closed query parameter to /api/actionability", async () => {
  const urls: string[] = [];
  const page = { items: [task], counts, rev: 15 };
  globalThis.fetch = (async (input) => {
    urls.push(String(input));
    return Response.json(page);
  }) as typeof fetch;

  await fetchActionability({ include_closed: true, limit: 200 });
  await fetchActionability({ include_closed: false, limit: 50, offset: 50 });

  expect(urls).toEqual([
    "/api/actionability?include_closed=true&limit=200",
    "/api/actionability?include_closed=false&limit=50&offset=50",
  ]);
});

it("parses optional action_scope and detects merge_blocked reason and operator actionability", async () => {
  const operatorTask: TaskActionability = {
    task_id: "t-op",
    lifecycle: "open",
    phase: "plan_review",
    group: "mine",
    action_scope: "desk_operator",
    primary_action: "start",
    available_actions: ["start"],
    reason: "plan_review_pending",
  };
  const workerTask: TaskActionability = {
    task_id: "t-worker",
    lifecycle: "open",
    phase: "results_due",
    group: "mine",
    action_scope: "agent_worker",
    primary_action: "review_result",
    available_actions: ["review_result"],
    reason: "work_due",
  };
  const mergeBlockedTask: TaskActionability = {
    task_id: "t-merge-blocked",
    lifecycle: "open",
    phase: "merge_due",
    group: "mine",
    reason: { code: "merge_blocked" },
  };
  mockResponse({ items: [operatorTask, workerTask, mergeBlockedTask], counts, rev: 16 });

  const result = await fetchActionability();
  expect(result.items[0]?.action_scope).toBe("desk_operator");
  expect(result.items[1]?.action_scope).toBe("agent_worker");
  expect(result.items[2]?.action_scope).toBeUndefined();

  expect(isOperatorActionability(operatorTask)).toBe(true);
  expect(isOperatorActionability(workerTask)).toBe(false);
  expect(isOperatorActionability({ ...operatorTask, action_scope: undefined, primary_action: "start", available_actions: ["start"] })).toBe(false);
  expect(isOperatorActionability({ ...operatorTask, action_scope: undefined, primary_action: "start", available_actions: ["start", "merge"] })).toBe(true);
  expect(isOperatorActionability({ ...operatorTask, action_scope: undefined, primary_action: undefined, available_actions: undefined })).toBe(true);
  expect(isOperatorActionability({ ...operatorTask, group: "other" })).toBe(false);
  expect(isOperatorActionability({ ...operatorTask, lifecycle: "cancelled" })).toBe(false);

  expect(getActionabilityReasonCode(mergeBlockedTask)).toBe("merge_blocked");
  expect(isActionabilityMergeBlocked(mergeBlockedTask)).toBe(true);
  expect(isActionabilityMergeBlocked({ reason: "merge_blocked" })).toBe(true);
  expect(isActionabilityMergeBlocked({ reason: "work_due" })).toBe(false);
});

it("parses additive schedule blocker fields and classifies schedule blockers cleanly", async () => {
  const deadlockTask: TaskActionability = {
    task_id: "t-deadlock",
    lifecycle: "open",
    phase: "results_due",
    group: "other",
    reason: "schedule_deadlock",
    blocked_by_task: "VRN-202",
    blocked_by_part: "R1",
    blocked_hint: "Цикл ожидания между VRN-201 и VRN-202",
  };
  const pendingMergeTask: TaskActionability = {
    task_id: "t-pending",
    lifecycle: "open",
    phase: "results_due",
    group: "other",
    reason: { code: "schedule_pending_result" },
    blocked_by_task: "VRN-200",
    blocked_hint: "Часть R1 ждёт слияния VRN-200",
  };
  const pathConflictTask: TaskActionability = {
    task_id: "t-conflict",
    lifecycle: "open",
    phase: "results_due",
    group: "other",
    reason: "schedule_path_conflict",
    blocked_by_task: "VRN-205",
    blocked_by_part: "R2",
    blocked_hint: null,
  };
  mockResponse({
    items: [deadlockTask, pendingMergeTask, pathConflictTask],
    counts,
    rev: 17,
  });

  const page = await fetchActionability();
  expect(page.items[0]?.blocked_by_task).toBe("VRN-202");
  expect(page.items[0]?.blocked_by_part).toBe("R1");
  expect(page.items[0]?.blocked_hint).toBe(
    "Цикл ожидания между VRN-201 и VRN-202",
  );
  expect(page.items[2]?.blocked_hint).toBeNull();

  expect(getActionabilityScheduleBlocker(deadlockTask)).toEqual({
    kind: "deadlock",
    blockedByTask: "VRN-202",
    blockedByPart: "R1",
    hint: "Цикл ожидания между VRN-201 и VRN-202",
  });
  expect(getActionabilityScheduleBlocker(pendingMergeTask)).toEqual({
    kind: "pending_result",
    blockedByTask: "VRN-200",
    hint: "Часть R1 ждёт слияния VRN-200",
  });
  expect(getActionabilityScheduleBlocker(pathConflictTask)).toEqual({
    kind: "path_conflict",
    blockedByTask: "VRN-205",
    blockedByPart: "R2",
  });
  expect(
    getActionabilityScheduleBlocker({
      reason: "schedule_deadlock",
      blocked_by_task: "   ",
      blocked_by_part: "",
      blocked_hint: "  ",
    }),
  ).toEqual({ kind: "deadlock" });
  expect(getActionabilityScheduleBlocker({ reason: "merge_blocked" })).toBeNull();
  expect(getActionabilityScheduleBlocker({ reason: "work_due" })).toBeNull();
  expect(getActionabilityScheduleBlocker(null)).toBeNull();

  expect(formatActionabilityScheduleBlocker(deadlockTask, "ru")).toEqual({
    kind: "deadlock",
    code: "schedule_deadlock",
    tone: "danger",
    factLabel: "Циклическая блокировка",
    stopReason: "Цикл ожидания между VRN-201 и VRN-202",
  });
  expect(
    formatActionabilityScheduleBlocker(
      { reason: "schedule_deadlock", blocked_by_task: "VRN-202" },
      "en",
    ),
  ).toEqual({
    kind: "deadlock",
    code: "schedule_deadlock",
    tone: "danger",
    factLabel: "Deadlock",
    stopReason: "Mutual deadlock with VRN-202",
  });
  expect(
    formatActionabilityScheduleBlocker({ reason: "schedule_pending_result" }, "en"),
  ).toEqual({
    kind: "pending_result",
    code: "schedule_pending_result",
    tone: "warning",
    factLabel: "Waiting for merge",
    stopReason: null,
  });
  expect(formatActionabilityScheduleBlocker(pathConflictTask, "en")).toEqual({
    kind: "path_conflict",
    code: "schedule_path_conflict",
    tone: "info",
    factLabel: "Waiting on shared files",
    stopReason: "Shared files with VRN-205",
  });
});

it("excludes schedule-blocked and actionless blocked tasks from operator waiting queue while preserving merge_blocked", () => {
  const scheduleBlockedBase: TaskActionability = {
    task_id: "t-sched",
    lifecycle: "open",
    phase: "results_due",
    group: "mine",
    reason: "schedule_pending_result",
    blocked_by_task: "VRN-1223",
  };
  expect(isOperatorActionability(scheduleBlockedBase)).toBe(false);
  expect(
    isOperatorActionability({
      ...scheduleBlockedBase,
      action_scope: "desk_operator",
      primary_action: "review_result",
      available_actions: ["review_result"],
    }),
  ).toBe(false);
  expect(
    isOperatorActionability({
      ...scheduleBlockedBase,
      reason: "schedule_deadlock",
    }),
  ).toBe(false);
  expect(
    isOperatorActionability({
      ...scheduleBlockedBase,
      reason: "schedule_path_conflict",
    }),
  ).toBe(false);

  // Blocked phase with no primary action and no interactive Desk action must not enter waiting.
  expect(
    isOperatorActionability({
      task_id: "t-blocked-no-action",
      lifecycle: "open",
      phase: "blocked",
      group: "mine",
      reason: "waiting_dependency",
      available_actions: [],
    }),
  ).toBe(false);
  expect(
    isOperatorActionability({
      task_id: "t-blocked-exec-only",
      lifecycle: "open",
      phase: "blocked",
      group: "mine",
      reason: "waiting_dependency",
      available_actions: ["start"],
    }),
  ).toBe(false);

  // merge_blocked with explicit desk_operator scope or interactive merge action stays operator-actionable.
  expect(
    isOperatorActionability({
      task_id: "t-merge-blocked-scope",
      lifecycle: "open",
      phase: "blocked",
      group: "mine",
      action_scope: "desk_operator",
      reason: "merge_blocked",
    }),
  ).toBe(true);
  expect(
    isOperatorActionability({
      task_id: "t-merge-blocked-action",
      lifecycle: "open",
      phase: "blocked",
      group: "mine",
      available_actions: ["merge"],
      reason: { code: "merge_blocked" },
    }),
  ).toBe(true);
  expect(
    isOperatorActionability({
      task_id: "t-merge-blocked-due",
      lifecycle: "open",
      phase: "merge_due",
      group: "mine",
      reason: { code: "merge_blocked" },
    }),
  ).toBe(true);
});
