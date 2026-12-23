import { describe, expect, it } from "bun:test";
import { mapSnapshotToLiveItems } from "@/api/desk/snapshot";
import type { RawDeskData, RawReview, RawTask } from "@/api/desk/types";
import type { Integration } from "@/api/generated/model/integration";
import { currentProof } from "@/features/task-timeline/review-proof";
import { buildStreamEntities } from "@/lib/stream-entities";

const appSha = "a".repeat(40);
const libSha = "b".repeat(40);
const baseSha = "c".repeat(40);
const reviewTime = "2026-12-20T09:00:00Z";

function task(overrides: Partial<RawTask> & { plan?: number } = {}) {
  return {
    id: "task-7", number: 7, title: "Build parser", kind: "work", state: "open",
    ...overrides,
  };
}

function review(overrides: Partial<RawReview> = {}): RawReview {
  return {
    id: 9, plan: 1, key: "R1", body: "Parser proof", ref: appSha,
    at: reviewTime, decision: "approve", reason: "",
    ...overrides,
  };
}

function integration(overrides: Partial<Integration> = {}): Integration {
  return {
    repo: "app", source: "work/parser", target: "main", sha: appSha,
    tasks: ["VRN-7"], commits: [appSha], canMerge: true, ...overrides,
  };
}

function project(data: RawDeskData, merges: Integration[] = [], taskPrefix?: string) {
  return mapSnapshotToLiveItems({
    project: "app", scope: "local", repos: {}, unblocks: {}, data, merges, task_prefix: taskPrefix,
  });
}

function entities({ tasks, items, reviews }: ReturnType<typeof project>) {
  return buildStreamEntities(tasks, items, reviews);
}

describe("work snapshot projection", () => {
  it("finds pair mode by the configured task code or UUID and preserves the default prefix", () => {
    for (const [prefix, code] of [[undefined, "VRN-7"], [" app ", "APP-7"]] as const) {
      for (const runKey of [{ task: code }, { task_id: "task-7" }, { task: "VRN-7" }]) {
        const mapped = project({
          tasks: [task({ request: 8, history: [review({ id: 8, key: null, decision: "" })] })],
          runs: [{ ...runKey, session_mode: "pair" }],
        }, [], prefix);
        expect(mapped.tasks[0]?.code).toBe(code);
        expect(mapped.tasks[0]?.sessionMode).toBe("pair");
        expect(mapped.reviews[0]?.code).toBe(code);
        expect(mapped.reviews[0]?.state).toBe("pending");
        expect(mapped.items[0]?.task).toBe(code);
        expect(mapped.items[0]?.sessionMode).toBe("pair");
      }
    }
  });

  it("projects a custom-prefix task, its integration and its thread as a single stream card", () => {
    for (const mergeLabel of ["APP-7", "VRN-7"]) {
      const mapped = project({
        tasks: [task({
          parts: [{ key: "R1", text: "Parser", request: 9, commits: { app: appSha } }],
          history: [review()],
        })],
        letters: [{
          id: 1, task: "task-7", title: "Parser", body: "Context", sender: "Reviewer",
          status: "open", created_at: reviewTime,
        }],
      }, [integration({ tasks: [mergeLabel] })], "APP");
      expect(mapped.items.map((item) => item.task)).toEqual(["APP-7", "APP-7"]);
      expect(mapped.items[0]?.liveRef?.taskId).toBe("task-7");
      expect(mapped.items[0]?.liveRef?.requestId).toBe(9);
      expect(mapped.reviews[0]?.code).toBe("APP-7 · R1");
      expect(entities(mapped).map((entity) => entity.code)).toEqual(["APP-7"]);
    }
  });

  it("prefers named task and checkout branches and falls back to the run branch", () => {
    const runs = [{ id: 1, part: "R1", branch: " work/parser ", base: baseSha, root: "" }];
    const submission = {
      runs, parts: [{ key: "R1", text: "Parser", request: 9, state: "review" }],
      history: [review({ decision: "" })],
    };
    const fromRun = project({ tasks: [task(submission)] });
    expect(fromRun.tasks[0]?.branch).toBe("work/parser");
    expect(fromRun.reviews[0]?.branch).toBe("work/parser");
    expect(fromRun.items[0]?.branch).toBe("work/parser");

    const explicit = project({ tasks: [task({
      ...submission, branch: " task/parser ",
      history: [review({ decision: "", checkout: { branch: " review/parser ", base: baseSha, run: 1 } })],
    })] });
    expect(explicit.tasks[0]?.branch).toBe("task/parser");
    expect(explicit.reviews[0]?.branch).toBe("review/parser");
    expect(explicit.items[0]?.branch).toBe("review/parser");
  });

  it("leaves a branchless task and its review without a branch when only foreign merges are present", () => {
    const foreign = [
      integration({ tasks: ["APP-8"], target: "release" }),
      integration({ tasks: ["APP-8"], target: "main" }),
    ];
    for (const merges of [foreign, [...foreign].reverse()]) {
      const mapped = project({ tasks: [task({ history: [review()] })] }, merges, "APP");
      expect(mapped.tasks[0]?.branch).toBe("");
      expect(mapped.reviews[0]?.branch).toBe("");
    }
  });

  it("uses the associated merge target when the task and its runs have no branch", () => {
    const mapped = project({
      tasks: [task({
        runs: [{ id: 1, part: "R1", branch: "", base: baseSha, root: "" }],
        history: [review()],
      })],
    }, [
      integration({ tasks: ["APP-8"], target: "release/other" }),
      integration({ tasks: ["APP-7"], target: "release/parser" }),
    ], "APP");
    expect(mapped.tasks[0]?.branch).toBe("release/parser");
    expect(mapped.reviews[0]?.branch).toBe("release/parser");
  });

  it("selects the latest real instant across closure, history and letters", () => {
    const letterTime = "2026-12-20T09:00:00.500Z";
    const mapped = project({
      tasks: [task({ closed_at: "2026-12-20T11:00:00+03:00", history: [review()] })],
      letters: [{
        id: 1, task: "task-7", title: "Parser", body: "Context", sender: "Reviewer",
        status: "open", created_at: letterTime,
      }],
    });
    expect(mapped.tasks[0]?.lastActivityAt).toBe(letterTime);
  });

  it("keeps check evidence for the same repository and attempt in either commit-map order", () => {
    const checkout = { branch: "work/parser", base: baseSha, run: 42 };
    const check = { source: "auto", check_key: "unit", passed: true, exit_code: 0, duration_ms: 10 };
    for (const commits of [{ "aaa-lib": libSha, app: appSha }, { app: appSha, "aaa-lib": libSha }]) {
      for (const repo of ["app", undefined]) {
        const mapped = project({ tasks: [task({
          repo,
          parts: [{
            key: "R1", text: "Parser", state: "accepted", request: 9, commits,
            test_guard: { request: 9, code_sha: appSha, passed: true },
            check_outcomes: [
              { ...check, run: 42, code_sha: appSha },
              { ...check, check_key: "old-run", run: 41, code_sha: appSha },
              { ...check, check_key: "other-commit", run: 42, code_sha: libSha },
            ],
          }],
          history: [review({ checkout, commits }), review({
            id: 6, checkout: { ...checkout, run: 7 }, commits,
          })],
        })] }, [integration()]);
        const [current, old] = mapped.tasks[0].history;
        expect(current.repo).toBe("app");
        expect(current.commitSha).toBe(appSha);
        expect(current.guardPassed).toBe(true);
        expect(current.checkOutcomes).toEqual([check]);
        expect(old.guardPassed).toBeUndefined();
        expect(old.checkOutcomes).toEqual([]);
        const proof = currentProof(entities(mapped)[0]);
        expect(proof.requestId).toBe(9);
        expect(proof.guardPassed).toBe(true);
        expect(proof.outcomes).toEqual([check]);
      }
    }
  });

  it("uses the checked commit when a review has no task repository or test guard", () => {
    const check = { source: "auto", check_key: "unit", passed: true, exit_code: 0, duration_ms: 10 };
    for (const commits of [{ "aaa-lib": libSha, app: appSha }, { app: appSha, "aaa-lib": libSha }]) {
      const mapped = project({ tasks: [task({
        parts: [{
          key: "R1", text: "Parser", request: 9, commits,
          check_outcomes: [{ ...check, run: 42, code_sha: appSha }],
        }],
        history: [review({
          commits, checkout: { branch: "work/parser", base: baseSha, run: 42 },
        })],
      })] }, [integration()]);
      expect(mapped.tasks[0]?.history[0]?.repo).toBe("app");
      expect(currentProof(entities(mapped)[0]).outcomes).toEqual([check]);
    }
  });

  it("keeps a task without history a work card when another task gains an approved review", () => {
    for (const closedStatus of [undefined, "done"]) {
      const emptyTask = task({ closed_status: closedStatus });
      const alone = project({ tasks: [emptyTask] });
      const together = project({ tasks: [
        emptyTask, task({ id: "task-8", number: 8, history: [review()] }),
      ] });

      expect(alone.reviews).toEqual([]);
      for (const mapped of [alone, together]) {
        const card = entities(mapped).find((entity) => entity.code === "VRN-7");
        expect(card?.kind).toBe("work");
        expect(card?.hasDiff).toBe(false);
      }
    }
  });

  it("archives old-plan, stale and resubmit requests while keeping current plan and part reviews pending", () => {
    const mapped = project({ tasks: [task({
      plan: 2, request: 50,
      parts: [
        { key: "R1", text: "Old plan", request: 51, state: "review" },
        { key: "R2", text: "Stale", request: 52, state: "stale" },
        { key: "R3", text: "Resubmit", request: 53, state: "resubmit" },
        { key: "R4", text: "Current", request: 54, state: "review" },
      ],
      history: [
        review({ id: 50, plan: 2, key: null, decision: "" }),
        review({ id: 51, plan: 1, key: "R1", decision: "" }),
        review({ id: 52, plan: 2, key: "R2", decision: "" }),
        review({ id: 53, plan: 2, key: "R3", decision: "" }),
        review({ id: 54, plan: 2, key: "R4", decision: "" }),
      ],
    })] });
    expect(mapped.items.map((item) => item.liveRef?.requestId)).toEqual([54, 50]);
    expect(mapped.reviews.map(({ requestId, state }) => [requestId, state])).toEqual([
      [54, "pending"], [50, "pending"], [53, "archived"], [52, "archived"], [51, "archived"],
    ]);
  });
});

describe("merge snapshot projection", () => {
  it("distinguishes integrations with the same SHA across repositories, source branches and targets", () => {
    const merges = [
      integration({ tasks: [] }),
      integration({ tasks: [], repo: "lib" }),
      integration({ tasks: [], source: "work/lexer" }),
      integration({ tasks: [], target: "release" }),
    ];
    const mapped = project({}, merges);
    const ids = mapped.items.map((item) => item.id);
    expect(new Set(ids).size).toBe(4);
    expect(project({}, [...merges].reverse()).items.map((item) => item.id)).toEqual([...ids].reverse());
    expect(entities(mapped)).toHaveLength(4);
  });

  it("binds parts only to an exact repository and SHA listed by the integration", () => {
    const parts: NonNullable<RawTask["parts"]> = [
      { key: "R1", text: "Parser", state: "accepted", request: 9, commits: { app: appSha }, paths: ["parser.go"] },
      { key: "R2", text: "Color", state: "accepted", request: 10, commits: { lib: appSha }, paths: ["color.go"] },
    ];
    for (const ordered of [parts, [...parts].reverse()]) {
      const mapped = project({ tasks: [task({ parts: ordered })] }, [
        integration({ sha: libSha, commits: [appSha, libSha] }),
      ]);
      expect(mapped.items[0]?.part).toBe("R1");
      expect(mapped.items[0]?.paths).toEqual(["parser.go"]);
      expect(mapped.items[0]?.liveRef?.partKey).toBe("R1");
      expect(mapped.items[0]?.liveRef?.requestId).toBe(9);
    }
    const unmatched = project({ tasks: [task({
      parts: [parts[1]], history: [review({ id: 10, key: "R2", commits: { lib: appSha } })],
    })] }, [integration()]).items[0];
    expect(unmatched.liveRef?.taskId).toBe("task-7");
    expect(unmatched.part).toBeUndefined();
    expect(unmatched.liveRef?.requestId).toBeUndefined();
    expect(unmatched.paths).toEqual([]);
  });

  it("uses blocked copy everywhere until the integration can merge", () => {
    const [blocked, explained, ready] = project({}, [
      integration({ canMerge: false }),
      integration({ canMerge: false, mergeBlocked: "Busy" }),
      integration(),
    ]).items;
    for (const [item, reason] of [[blocked, "Ожидает синхронизации ветки"], [explained, "Busy"]] as const) {
      expect(item.riskReason).toBe(reason);
      expect(item.body[0]).toContain(reason);
      expect(item.liveRef?.markdownBody).toContain(reason);
      expect(item.time).not.toBe("готово");
    }
    expect(ready.body[0]).toContain("готова к слиянию");
    expect(ready.liveRef?.markdownBody).toContain("Готово к слиянию");
  });
});
