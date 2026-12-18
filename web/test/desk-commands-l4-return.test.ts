import type * as React from "react";
import { describe, expect, test } from "bun:test";
import type { Command, DiffCommentInput, StateSnapshot } from "@/api/generated/model";
import { executeDecideItemsBatch } from "@/api/desk/commands";
import { mapSnapshotToLiveItems } from "@/api/desk/snapshot";
import { runDecideItems, type DeskToastNotifier } from "@/api/desk/use-desk-mutations";
import { DeskApiError } from "@/api/mutator";
import { submitReturnWithRemarks } from "@/features/desk/sliding/use-desk-controls";
import type { StreamEntity } from "@/lib/stream-items";

function makeReturnTestHarness(initialMergeError: string) {
  const mapped = mapSnapshotToLiveItems(makeMergeSnapshot());
  const mergeItem = mapped.items.find((i) => i.kind === "merge")!;
  const entity = {
    code: "VRN-299",
    isPending: true,
    closedStatus: null,
    inboxItem: mergeItem,
    history: [],
  } as unknown as StreamEntity;

  const state = {
    mergeErrors: { "VRN-299": initialMergeError } as Record<string, string>,
    invalidations: 0,
    toasts: [] as Array<{ kind: string; title: string; description?: string }>,
  };
  const notify: DeskToastNotifier = {
    success: (title, opts) => state.toasts.push({ kind: "success", title, description: opts?.description }),
    warning: (title, opts) => state.toasts.push({ kind: "warning", title, description: opts?.description }),
    error: (title, opts) => state.toasts.push({ kind: "error", title, description: opts?.description }),
  };
  const setMergeErrorsByCode: React.Dispatch<React.SetStateAction<Record<string, string>>> = (updater) => {
    state.mergeErrors = typeof updater === "function" ? updater(state.mergeErrors) : updater;
  };
  const setDemoItems: React.Dispatch<React.SetStateAction<typeof mapped.items>> = () => {};

  const makeOnDecide = (
    rev: number,
    postAction: (cmd: Command) => Promise<unknown>,
  ) => (
    items: typeof mapped.items,
    verdict: "approved" | "returned",
    reason?: string,
    options?: { cleanupWorktree?: boolean; diffComments?: DiffCommentInput[] },
  ) =>
    runDecideItems(
      {
        liveReady: true,
        rev,
        defaultRepo: "vernier",
        invalidateAll: () => {
          state.invalidations += 1;
        },
        setDemoItems,
        setMergeErrorsByCode,
        postAction,
        postMerge: async () => ({}),
        notify,
      },
      items,
      verdict,
      reason,
      options,
    );

  return { entity, state, makeOnDecide };
}

function makeMergeSnapshot(): StateSnapshot {
  return {
    project: "vernier",
    merges: [
      {
        repo: "vernier",
        target: "main",
        source: "feat/vrn-299-r1-agy-e2e",
        sha: "52e7f42abcdef1234567890",
        commits: ["52e7f42abcdef1234567890"],
        tasks: ["VRN-299"],
        canMerge: true,
      },
    ],
    data: {
      rev: 42,
      tasks: [
        {
          id: "task-299",
          number: 299,
          title: "P1 · Восстановить браузерные проверки",
          kind: "work",
          state: "merge_due",
          parts: [
            {
              key: "R1",
              text: "Обновить e2e",
              state: "accepted",
              request: 384,
              commits: { vernier: "52e7f42abcdef1234567890" },
              paths: ["e2e/mail.spec.ts"],
            },
          ],
          history: [
            { id: 384, key: "R1", decision: "approve", at: "2026-12-16T08:00:00Z" },
          ],
        },
      ],
      letters: [],
    },
  } as unknown as StateSnapshot;
}

describe("L4 merge return action", () => {
  test("attaches accepted part requestId to merge inbox item and sends return command", async () => {
    const mapped = mapSnapshotToLiveItems(makeMergeSnapshot());
    const mergeItem = mapped.items.find((i) => i.kind === "merge");
    expect(mergeItem).toBeDefined();
    expect(mergeItem?.liveRef?.requestId).toBe(384);
    expect(mergeItem?.liveRef?.taskId).toBe("task-299");
    expect(mergeItem?.part).toBe("R1");

    const sentActions: Command[] = [];
    const sentMerges: unknown[] = [];
    const nextRev = await executeDecideItemsBatch({
      targets: [mergeItem!],
      verdict: "returned",
      reason: "Вернуть тесты responsive boundaries и discussion R2 and back",
      initialRev: 42,
      postAction: async (cmd) => {
        sentActions.push(cmd);
        return { rev: 43 };
      },
      postMerge: async (req) => {
        sentMerges.push(req);
        return { rev: 43 };
      },
    });

    expect(nextRev).toBe(43);
    expect(sentMerges.length).toBe(0);
    expect(sentActions.length).toBe(1);
    expect(sentActions[0].Action).toBe("return_merge");
    expect(sentActions[0].Task).toBe("task-299");
    expect(sentActions[0].Part).toBe("R1");
    expect(sentActions[0].ID).toBe(384);
    expect(sentActions[0].SHA).toBe("52e7f42abcdef1234567890");
    expect(sentActions[0].Repo).toBe("vernier");
    expect(sentActions[0].Rev).toBe(42);
    expect(sentActions[0].Body).toContain("responsive boundaries");
  });

  test("dispatches return_merge by task/sha/repo even when requestId is absent", async () => {
    const sentActions: Command[] = [];
    const diffComments = [
      {
        file_path: "web/src/api/desk/commands.ts",
        line_number: 112,
        commit_sha: "abcdef1234567890",
        body: "Уточнить fallback repo",
      },
    ];
    const nextRev = await executeDecideItemsBatch({
      targets: [
        {
          id: "live-merge-abcdef1",
          task: "VRN-373",
          part: "R2",
          title: "Слияние feat/vrn-373 -> main",
          kind: "merge",
          level: "L4",
          risk: "low",
          riskReason: "",
          branch: "feat/vrn-373",
          unread: true,
          status: "pending",
          author: "Git · main",
          time: "готово",
          summary: "",
          body: [],
          messages: [],
          unblocks: [],
          paths: [],
          timeline: [],
          liveRef: {
            merge: {
              repo: "",
              target: "main",
              source: "feat/vrn-373",
              sha: "abcdef1234567890",
              commits: ["abcdef1234567890"],
              tasks: ["VRN-373"],
            },
          },
        },
      ],
      verdict: "returned",
      reason: "Слияние L4 не прошло: conflict",
      initialRev: 70,
      defaultRepo: "vernier",
      diffComments,
      postAction: async (cmd) => {
        sentActions.push(cmd);
        return { rev: 71 };
      },
      postMerge: async () => ({ rev: 71 }),
    });

    expect(nextRev).toBe(71);
    expect(sentActions).toHaveLength(1);
    expect(sentActions[0].Action).toBe("return_merge");
    expect(sentActions[0].Task).toBe("VRN-373");
    expect(sentActions[0].Part).toBe("R2");
    expect(sentActions[0].ID).toBe(0);
    expect(sentActions[0].SHA).toBe("abcdef1234567890");
    expect(sentActions[0].Repo).toBe("vernier");
    expect(sentActions[0].diff_comments).toEqual(diffComments);
  });

  test("preserves merge error and keeps return dialog open on 409 and 400 failures", async () => {
    const { entity, state, makeOnDecide } = makeReturnTestHarness("conflict on main");
    let dialogClosed = false;

    const ok409 = await submitReturnWithRemarks({
      entity,
      remarks: [],
      reason: "Слияние L4 не прошло: conflict on main",
      onDecide: makeOnDecide(42, async () => {
        throw new DeskApiError(409, "Ревизия устарела");
      }),
      onSuccess: () => {
        dialogClosed = true;
      },
    });
    expect(ok409).toBe(false);
    expect(dialogClosed).toBe(false);
    expect(state.mergeErrors["VRN-299"]).toBe("conflict on main");
    expect(state.invalidations).toBe(1);
    expect(state.toasts[0]?.kind).toBe("warning");
    expect(state.toasts[0]?.description).toContain("Ревизия устарела");

    const ok400 = await submitReturnWithRemarks({
      entity,
      remarks: [],
      reason: "",
      onDecide: makeOnDecide(42, async () => {
        throw new DeskApiError(400, "Укажите, что доработать");
      }),
      onSuccess: () => {
        dialogClosed = true;
      },
    });
    expect(ok400).toBe(false);
    expect(dialogClosed).toBe(false);
    expect(state.mergeErrors["VRN-299"]).toBe("conflict on main");
    expect(state.invalidations).toBe(2);
    expect(state.toasts[1]?.kind).toBe("error");
    expect(state.toasts[1]?.description).toBe("Укажите, что доработать");
  });

  test("clears merge error and closes return dialog only after return_merge succeeds", async () => {
    const { entity, state, makeOnDecide } = makeReturnTestHarness("conflict on main");
    let dialogClosed = false;
    const sent: Command[] = [];

    const ok = await submitReturnWithRemarks({
      entity,
      remarks: [],
      reason: "Слияние L4 не прошло: conflict on main",
      onDecide: makeOnDecide(43, async (cmd) => {
        sent.push(cmd);
        return { rev: 44 };
      }),
      onSuccess: () => {
        dialogClosed = true;
      },
    });

    expect(ok).toBe(true);
    expect(dialogClosed).toBe(true);
    expect(state.mergeErrors["VRN-299"]).toBeUndefined();
    expect(state.invalidations).toBe(1);
    expect(sent).toHaveLength(1);
    expect(sent[0].Action).toBe("return_merge");
    expect(sent[0].Body).toBe("Слияние L4 не прошло: conflict on main");
    expect(state.toasts[0]?.kind).toBe("success");
  });

  test("throws instead of silently no-oping when target has no requestId or letterId", async () => {
    let caught: unknown;
    try {
      await executeDecideItemsBatch({
        targets: [
          {
            id: "broken-merge",
            task: "VRN-999",
            title: "Broken merge",
            kind: "merge",
            level: "L4",
            risk: "low",
            riskReason: "",
            branch: "feat/x",
            unread: true,
            status: "pending",
            author: "Git",
            time: "now",
            summary: "",
            body: [],
            messages: [],
            unblocks: [],
            paths: [],
            timeline: [],
            liveRef: {},
          },
        ],
        verdict: "returned",
        reason: "Fix",
        initialRev: 1,
        postAction: async () => ({ rev: 2 }),
        postMerge: async () => ({ rev: 2 }),
      });
    } catch (err) {
      caught = err;
    }
    expect(caught).toBeInstanceOf(Error);
    expect((caught as Error).message).toContain("Не удалось определить целевой запрос");
  });
});
