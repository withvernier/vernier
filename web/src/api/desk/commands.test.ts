import { describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot } from "react-dom/client";
import type { Command, CommandRecord } from "@/api/generated/model";
import {
  executeDecideItemsBatch,
  executeDecideItemsBatchWithOutcome,
  isAbortError,
  makeCommand,
  pollBackgroundCommand,
  resolveMergeTaskKeys,
  type DeskMergeRequest,
} from "./commands";
import { runDecideItems, useDeskMutations } from "./use-desk-mutations";
import type { DeskInboxItem } from "./types";
import { buildReturnDiffComments } from "@/features/desk/sliding/use-desk-controls";
import type { StreamEntity } from "@/lib/stream-items";

const baseItem: DeskInboxItem = {
  id: "live-req-601",
  task: "VRN-310",
  part: "R1",
  title: "Inline diff comments",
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
  paths: ["internal/desk/work_submit.go"],
  timeline: [],
  liveRef: { taskId: "task-310", requestId: 601, partKey: "R1" },
};

describe("diff comments command payload", () => {
  it("attaches diff_comments to return action and omits them on approve", async () => {
    const sent: Command[] = [];
    const diffComments = [
      {
        file_path: "internal/desk/work_submit.go",
        line_number: 74,
        line_key: "internal/desk/work_submit.go:12",
        commit_sha: "abcdef1234567890",
        body: "Сохранить sha в БД",
      },
    ];

    await executeDecideItemsBatch({
      targets: [baseItem],
      verdict: "returned",
      reason: "См. замечания к diff",
      initialRev: 10,
      diffComments,
      postAction: async (cmd) => {
        sent.push(cmd);
        return { rev: 11 };
      },
      postMerge: async () => ({ rev: 11 }),
    });

    expect(sent).toHaveLength(1);
    expect(sent[0].Action).toBe("return");
    expect(sent[0].ID).toBe(601);
    expect(sent[0].diff_comments).toEqual(diffComments);

    await executeDecideItemsBatch({
      targets: [baseItem],
      verdict: "approved",
      initialRev: 11,
      diffComments,
      postAction: async (cmd) => {
        sent.push(cmd);
        return { rev: 12 };
      },
      postMerge: async () => ({ rev: 12 }),
    });

    expect(sent[1].Action).toBe("approve");
    expect(sent[1].diff_comments).toBeUndefined();
    expect(makeCommand({ Action: "return", Rev: 12, diff_comments: diffComments }).diff_comments).toEqual(diffComments);
  });

  it("extracts code remarks with explicit or fallback commit_sha and ignores text remarks", () => {
    const entity = {
      code: "VRN-310",
      history: [{ id: 601, key: "R1", decision: "", at: "сейчас", reason: "", commitSha: "1122334455667788" }],
    } as unknown as StreamEntity;

    const payload = buildReturnDiffComments(
      [
        { id: "t1", source: "text", anchor: "quote", note: "Текстовое замечание" },
        {
          id: "c1",
          source: "code",
          anchor: "internal/desk/work_submit.go:74",
          filePath: "internal/desk/work_submit.go",
          lineNum: 74,
          lineKey: "internal/desk/work_submit.go:12",
          commitSha: "abcdef1234567890",
          note: "Проверить guard",
        },
        {
          id: "c2",
          source: "code",
          anchor: "internal/agentcli/context.go:180",
          filePath: "internal/agentcli/context.go",
          lineNum: 180,
          note: "Отдать в context --since",
        },
      ],
      entity,
    );

    expect(payload).toEqual([
      {
        file_path: "internal/desk/work_submit.go",
        line_number: 74,
        line_key: "internal/desk/work_submit.go:12",
        commit_sha: "abcdef1234567890",
        body: "Проверить guard",
      },
      {
        file_path: "internal/agentcli/context.go",
        line_number: 180,
        line_key: undefined,
        commit_sha: "1122334455667788",
        body: "Отдать в context --since",
      },
    ]);
  });

  it("sends return_merge with Task/Part/ID/SHA/Repo/Body/Rev/diff_comments for merge cards and falls back to merge sha for diff remarks", async () => {
    const mergeItem: DeskInboxItem = {
      ...baseItem,
      id: "live-merge-deadbeef",
      task: "VRN-373",
      part: "R1",
      kind: "merge",
      level: "L4",
      liveRef: {
        taskId: "task-373",
        requestId: 682,
        partKey: "R1",
        merge: {
          repo: "vernier",
          target: "main",
          source: "coord/vrn-373-r1",
          sha: "deadbeef12345678",
          commits: ["deadbeef12345678"],
          tasks: ["VRN-373"],
        },
      },
    };
    const mergeEntity = {
      code: "VRN-373",
      history: [],
      inboxItem: mergeItem,
    } as unknown as StreamEntity;
    const diffComments = buildReturnDiffComments(
      [
        {
          id: "m1",
          source: "code",
          anchor: "internal/desk/work_apply.go:290",
          filePath: "internal/desk/work_apply.go",
          lineNum: 290,
          note: "Проверить конфликт слияния",
        },
      ],
      mergeEntity,
    );
    expect(diffComments).toEqual([
      {
        file_path: "internal/desk/work_apply.go",
        line_number: 290,
        line_key: undefined,
        commit_sha: "deadbeef12345678",
        body: "Проверить конфликт слияния",
      },
    ]);

    const sent: Command[] = [];
    let mergeCalls = 0;
    const rev = await executeDecideItemsBatch({
      targets: [mergeItem],
      verdict: "returned",
      reason: "Слияние L4 не прошло: fast-forward невозможен",
      initialRev: 90,
      diffComments,
      postAction: async (cmd) => {
        sent.push(cmd);
        return { rev: 91 };
      },
      postMerge: async () => {
        mergeCalls += 1;
        return { rev: 91 };
      },
    });

    expect(rev).toBe(91);
    expect(mergeCalls).toBe(0);
    expect(sent).toHaveLength(1);
    expect(sent[0].Action).toBe("return_merge");
    expect(sent[0].Task).toBe("task-373");
    expect(sent[0].Part).toBe("R1");
    expect(sent[0].ID).toBe(682);
    expect(sent[0].SHA).toBe("deadbeef12345678");
    expect(sent[0].Repo).toBe("vernier");
    expect(sent[0].Body).toBe("Слияние L4 не прошло: fast-forward невозможен");
    expect(sent[0].Rev).toBe(90);
    expect(sent[0].diff_comments).toEqual(diffComments);
  });
});

function makeMergeInboxItem(code: string, taskId: string, sha = "deadbeef12345678"): DeskInboxItem {
  return {
    ...baseItem,
    id: `live-merge-${code.toLowerCase()}`,
    task: code,
    part: "R1",
    kind: "merge",
    level: "L4",
    liveRef: {
      taskId,
      requestId: 700,
      partKey: "R1",
      merge: {
        repo: "vernier",
        target: "main",
        targetHead: "0000111122223333",
        source: `feat/${code.toLowerCase()}`,
        sha,
        commits: [sha],
        tasks: [code],
      },
    },
  };
}

describe("background merge polling and per-task progress", () => {
  it("sends background: true, polls GET /api/commands/{id} from running to succeeded, and resolves", async () => {
    const mergeItem = makeMergeInboxItem("VRN-771", "task-771");
    const sentMerges: DeskMergeRequest[] = [];
    const polledIds: string[] = [];
    const responses: CommandRecord[] = [
      { command_id: "cmd-bg-1", actor: "developer", operation: "git_merge", request_sha256: "h1", status: "running" },
      {
        command_id: "cmd-bg-1", actor: "developer", operation: "git_merge", request_sha256: "h1",
        status: "succeeded", result: { merged: true, verified: true, rev: 105 },
      },
    ];

    const rev = await executeDecideItemsBatch({
      targets: [mergeItem],
      verdict: "approved",
      initialRev: 100,
      cleanupWorktree: true,
      postAction: async () => ({ rev: 101 }),
      postMerge: async (req) => {
        sentMerges.push(req);
        return { command_id: "cmd-bg-1", status: "running" };
      },
      getCommandStatus: async (id) => {
        polledIds.push(id);
        return responses.shift()!;
      },
      pollIntervalMs: 5,
      pollTimeoutMs: 1000,
    });

    expect(rev).toBe(105);
    expect(sentMerges).toHaveLength(1);
    expect(sentMerges[0].background).toBe(true);
    expect(sentMerges[0].confirm_l4).toBe(true);
    expect(sentMerges[0].cleanup_worktree).toBe(true);
    expect(sentMerges[0].command_id).toBeTruthy();
    expect(polledIds).toEqual(["cmd-bg-1", "cmd-bg-1"]);
  });

  it("polls request command_id when QueueMerge returns pending: true without command_id in body", async () => {
    const mergeItem = makeMergeInboxItem("VRN-771", "task-771");
    let sentCommandId = "";
    const polledIds: string[] = [];
    let pollCount = 0;

    const rev = await executeDecideItemsBatch({
      targets: [mergeItem],
      verdict: "approved",
      initialRev: 40,
      postAction: async () => ({ rev: 41 }),
      postMerge: async (req) => {
        sentCommandId = req.command_id ?? "";
        return { merged: false, verified: false, pending: true };
      },
      getCommandStatus: async (id) => {
        polledIds.push(id);
        pollCount += 1;
        return pollCount === 1
          ? { command_id: id, actor: "developer", operation: "git_merge", request_sha256: "h", status: "reserved" }
          : { command_id: id, actor: "developer", operation: "git_merge", request_sha256: "h", status: "succeeded", result: { merged: true, verified: true, mode: "three_way" } };
      },
      pollIntervalMs: 5,
      pollTimeoutMs: 1000,
    });

    expect(sentCommandId).not.toBe("");
    expect(polledIds).toEqual([sentCommandId, sentCommandId]);
    expect(rev).toBe(41);
  });

  it("propagates honest server error when GET /api/commands/{id} reports failed or uncertain", async () => {
    const mergeItem = makeMergeInboxItem("VRN-771", "task-771");
    let mergeErrorMap: Record<string, string> = {};
    let refreshed = 0;
    const errors: Array<{ msg: string; desc?: string }> = [];

    const ok = await runDecideItems(
      {
        liveReady: true,
        rev: 50,
        defaultRepo: "vernier",
        invalidateAll: () => { refreshed += 1; },
        setDemoItems: () => {},
        setMergeErrorsByCode: (updater) => {
          mergeErrorMap = typeof updater === "function" ? updater(mergeErrorMap) : updater;
        },
        postAction: async () => ({ rev: 51 }),
        postMerge: async () => ({ command_id: "cmd-fail-1", status: "queued" }),
        getCommandStatus: async (id) => ({
          command_id: id, actor: "developer", operation: "git_merge", request_sha256: "h",
          status: "failed", error: "Ветка отстала от main: fast-forward невозможен",
        }),
        pollIntervalMs: 5,
        pollTimeoutMs: 1000,
        notify: {
          success: () => {},
          warning: () => {},
          error: (msg, opts) => errors.push({ msg, desc: opts?.description }),
        },
      },
      [mergeItem],
      "approved",
    );

    expect(ok).toBe(false);
    expect(refreshed).toBe(1);
    expect(mergeErrorMap["VRN-771"]).toBe("Ветка отстала от main: fast-forward невозможен");
    expect(errors).toHaveLength(1);
    expect(errors[0].desc).toBe("Ветка отстала от main: fast-forward невозможен");

    let uncertainErr: unknown;
    try {
      await pollBackgroundCommand({
        commandId: "cmd-uncertain-1",
        getCommandStatus: async (id) => ({
          command_id: id, actor: "developer", operation: "git_merge", request_sha256: "h",
          status: "uncertain", error: "Сервер перезапущен до подтверждения слияния.",
        }),
        intervalMs: 5,
        timeoutMs: 1000,
      });
    } catch (err) {
      uncertainErr = err;
    }
    expect(uncertainErr instanceof Error ? uncertainErr.message : "").toBe(
      "Сервер перезапущен до подтверждения слияния.",
    );
  });

  it("preserves backward compatibility for synchronous 200 merge response without command_id", async () => {
    const mergeItem = makeMergeInboxItem("VRN-771", "task-771");
    let pollCalls = 0;
    const sentMerges: DeskMergeRequest[] = [];

    const rev = await executeDecideItemsBatch({
      targets: [mergeItem],
      verdict: "approved",
      initialRev: 70,
      postAction: async () => ({ rev: 71 }),
      postMerge: async (req) => {
        sentMerges.push(req);
        return { merged: true, verified: true, rev: 72 };
      },
      getCommandStatus: async () => {
        pollCalls += 1;
        throw new Error("should not poll synchronous response");
      },
    });

    expect(rev).toBe(72);
    expect(pollCalls).toBe(0);
    expect(sentMerges[0].background).toBe(true);

    const syncRev = await executeDecideItemsBatch({
      targets: [mergeItem],
      verdict: "approved",
      initialRev: 72,
      backgroundMerge: false,
      postAction: async () => ({ rev: 73 }),
      postMerge: async (req) => {
        sentMerges.push(req);
        return { merged: true, verified: true };
      },
      getCommandStatus: async () => {
        pollCalls += 1;
        throw new Error("should not poll");
      },
    });
    expect(syncRev).toBe(73);
    expect(pollCalls).toBe(0);
    expect(sentMerges[1].background).toBe(false);
  });

  it("stops background command polling cleanly when AbortSignal fires", async () => {
    const controller = new AbortController();
    let polls = 0;
    const promise = pollBackgroundCommand({
      commandId: "cmd-abort-1",
      getCommandStatus: async (id) => {
        polls += 1;
        if (polls === 1) setTimeout(() => controller.abort(), 5);
        return { command_id: id, actor: "developer", operation: "git_merge", request_sha256: "h", status: "running" };
      },
      intervalMs: 200,
      timeoutMs: 5000,
      signal: controller.signal,
    });

    let caught: unknown;
    try {
      await promise;
    } catch (err) {
      caught = err;
    }
    expect(isAbortError(caught)).toBe(true);
    expect(polls).toBe(1);
    expect(resolveMergeTaskKeys([makeMergeInboxItem("VRN-771", "task-771"), baseItem])).toEqual(["VRN-771"]);
  });
});

function createBackgroundMergeFetchMock(commandAReady: Promise<void>) {
  const counters = { mergePosts: 0, actionPosts: 0 };
  const jsonRes = (body: unknown, status = 200) =>
    new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
  const mockFetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
    if (url === "/api/git/merge") {
      counters.mergePosts += 1;
      const body = JSON.parse(String(init?.body ?? "{}")) as DeskMergeRequest;
      expect(body.background).toBe(true);
      return jsonRes({ command_id: body.sha === "failsha" ? "cmd-fail-c" : "cmd-ok-a", status: "running" }, 202);
    }
    if (url === "/api/commands/cmd-ok-a") {
      await commandAReady;
      return jsonRes({
        command_id: "cmd-ok-a", actor: "developer", operation: "git_merge", request_sha256: "h",
        status: "succeeded", result: { merged: true, verified: true },
      });
    }
    if (url === "/api/commands/cmd-fail-c") {
      return jsonRes({
        command_id: "cmd-fail-c", actor: "developer", operation: "git_merge", request_sha256: "h",
        status: "failed", error: "Конфликт слияния в файле app.ts",
      });
    }
    if (url === "/api/action") {
      counters.actionPosts += 1;
      return jsonRes({ rev: 11 });
    }
    return jsonRes({});
  }) as typeof fetch;
  return { counters, mockFetch };
}

function BackgroundMergeHarness({
  invalidateAll,
  onLatest,
}: {
  invalidateAll: (minRev?: number) => void;
  onLatest: (value: ReturnType<typeof useDeskMutations>) => void;
}) {
  onLatest(useDeskMutations({
    mode: "live", liveReady: true, rev: 10, defaultRepo: "vernier",
    invalidateAll, demoItems: [], setDemoItems: () => {},
  }));
  return null;
}

describe("useDeskMutations per-task background merge tracking", () => {
  it("tracks per-task merging state without blocking other tasks and prevents duplicate merges", async () => {
    const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>");
    const saved = {
      window: globalThis.window, document: globalThis.document, navigator: globalThis.navigator,
      fetch: globalThis.fetch, IS_REACT_ACT_ENVIRONMENT: (globalThis as Record<string, unknown>).IS_REACT_ACT_ENVIRONMENT,
    };
    let releaseCommandA!: () => void;
    const commandAReady = new Promise<void>((resolve) => { releaseCommandA = resolve; });
    const { counters, mockFetch } = createBackgroundMergeFetchMock(commandAReady);
    Object.assign(globalThis, {
      window: dom.window, document: dom.window.document, navigator: dom.window.navigator,
      fetch: mockFetch, IS_REACT_ACT_ENVIRONMENT: true,
    });

    const invalidateAllCalls: Array<number | undefined> = [];
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    let latest!: ReturnType<typeof useDeskMutations>;

    const root = createRoot(dom.window.document.getElementById("root")!);
    try {
      await React.act(async () => {
        root.render(React.createElement(
          QueryClientProvider,
          { client: queryClient },
          React.createElement(BackgroundMergeHarness, {
            invalidateAll: (minRev) => { invalidateAllCalls.push(minRev); },
            onLatest: (value) => { latest = value; },
          }),
        ));
      });
      const mergeA = makeMergeInboxItem("VRN-771", "task-771", "oksha");
      const mergeC = makeMergeInboxItem("VRN-773", "task-773", "failsha");
      let mergeAPromise!: Promise<boolean>;

      await React.act(async () => {
        mergeAPromise = latest.decideItems([mergeA], "approved");
        await Promise.resolve();
      });
      expect(latest.isTaskMerging("VRN-771")).toBe(true);
      expect(latest.mergingTaskKeys.has("VRN-771")).toBe(true);
      expect(latest.isTaskMerging("VRN-772")).toBe(false);
      expect(latest.isMutating).toBe(false);

      expect(await latest.decideItems([mergeA], "approved")).toBe(false);
      expect(counters.mergePosts).toBe(1);

      let reviewOk = false;
      await React.act(async () => { reviewOk = await latest.decideItems([baseItem], "approved"); });
      expect(reviewOk).toBe(true);
      expect(counters.actionPosts).toBe(1);
      expect(latest.isTaskMerging("VRN-771")).toBe(true);

      let mergeAOk = false;
      await React.act(async () => { releaseCommandA(); mergeAOk = await mergeAPromise; });
      expect(mergeAOk).toBe(true);
      expect(latest.isTaskMerging("VRN-771")).toBe(false);
      expect(latest.mergingTaskKeys.size).toBe(0);
      expect(invalidateAllCalls).toContain(undefined);

      let mergeCOk = true;
      await React.act(async () => { mergeCOk = await latest.decideItems([mergeC], "approved"); });
      expect(mergeCOk).toBe(false);
      expect(latest.isTaskMerging("VRN-773")).toBe(false);
      expect(latest.mergeErrorsByCode["VRN-773"]).toBe("Конфликт слияния в файле app.ts");
    } finally {
      await React.act(async () => { root.unmount(); });
      queryClient.clear();
      Object.assign(globalThis, saved);
    }
  });

  it("propagates updated targetHead across sequential fallback merges on the same repo/target", async () => {
    const itemA = makeMergeInboxItem("VRN-801", "task-801", "sha-a");
    const itemB = makeMergeInboxItem("VRN-802", "task-802", "sha-b");
    const sentHeads: string[] = [];
    const outcome = await executeDecideItemsBatchWithOutcome({
      targets: [itemA, itemB],
      verdict: "approved",
      initialRev: 50,
      postAction: async () => ({ rev: 51 }),
      postMerge: async (req) => {
        sentHeads.push(req.targetHead ?? "");
        return sentHeads.length === 1
          ? { merged: true, verified: true, rev: 51, targetHead: "1111222233334444" }
          : { merged: true, verified: true, rev: 52, targetHead: "5555666677778888" };
      },
    });
    expect(outcome.rev).toBe(52);
    expect(outcome.verified).toBe(true);
    expect(sentHeads).toEqual(["0000111122223333", "1111222233334444"]);
  });
  it("handles undefined merge.repo and merge.target without throwing or leaking targetHead", async () => {
    const partial = (merge: Record<string, unknown>) => ({ ...baseItem, level: "L4", liveRef: { merge } }) as unknown as DeskInboxItem;
    const sentHeads: Array<string | undefined> = [];
    const outcome = await executeDecideItemsBatchWithOutcome({
      targets: [partial({ repo: "vernier", targetHead: "h1" }), partial({ repo: "vernier", targetHead: "h2" }), partial({ target: "main", targetHead: "h3" }), partial({})],
      verdict: "approved", initialRev: 60, postAction: async () => ({ rev: 61 }),
      postMerge: async (req) => { sentHeads.push(req.targetHead); return { merged: true, rev: 60 + sentHeads.length, targetHead: `next-${sentHeads.length}` }; },
    });
    expect([outcome.rev, sentHeads]).toEqual([64, ["h1", "h2", "h3", undefined]]);
  });
});
