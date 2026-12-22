import { describe, expect, it } from "bun:test";
import type { Command, Integration, MergeBatchRequest } from "@/api/generated/model";
import {
  buildTaskMergeBatchRequest,
  canUseAtomicMergeBatch,
  executeDecideItemsBatch,
  type DeskMergeRequest,
} from "./commands";
import { runDecideItems, type DeskToastNotifier } from "./decide-runner";
import type { DeskInboxItem } from "./types";

const TARGET_HEAD = "1111111111111111111111111111111111111111";

function makePartMergeItem(
  part: string,
  sha: string,
  overrides: Partial<Integration> = {},
): DeskInboxItem {
  const source = overrides.source ?? `feat/vrn-970-${part.toLowerCase()}`;
  const merge: Integration = {
    repo: "vernier",
    target: "main",
    targetHead: TARGET_HEAD,
    source,
    sha,
    commits: [sha],
    tasks: ["VRN-970"],
    canMerge: true,
    updateCheckout: true,
    ...overrides,
  };
  return {
    id: `live-merge-vrn-970-${part.toLowerCase()}`,
    task: "VRN-970",
    part,
    title: `Слияние VRN-970 ${part}`,
    kind: "merge",
    level: "L4",
    risk: "low",
    riskReason: "Готово к слиянию",
    branch: source,
    unread: true,
    status: "pending",
    author: "Git · main",
    time: "готово",
    summary: `Слияние ${part}`,
    body: [`Слияние ${part}`],
    messages: [],
    unblocks: [],
    paths: [],
    timeline: [],
    liveRef: {
      taskId: "task-970",
      requestId: 900 + Number(part.replace(/\D/g, "") || "1"),
      partKey: part,
      merge,
    },
  };
}

describe("atomic merge-batch in executeDecideItemsBatch and runDecideItems", () => {
  it("uses postMergeBatch once for 2 and 3 compatible task parts with confirm_l4, cleanup_worktree, items, and rev update", async () => {
    const r1 = makePartMergeItem("R1", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", {
      syncHead: "1010101010101010101010101010101010101010",
    });
    const r2 = makePartMergeItem("R2", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb");
    const r3 = makePartMergeItem("R3", "cccccccccccccccccccccccccccccccccccccccc", {
      syncHead: "3030303030303030303030303030303030303030",
    });

    for (const targets of [
      [r1, r2],
      [r1, r2, r3],
    ]) {
      expect(canUseAtomicMergeBatch(targets, "approved")).toBe(true);
      const batchCalls: MergeBatchRequest[] = [];
      const singleCalls: DeskMergeRequest[] = [];

      const nextRev = await executeDecideItemsBatch({
        targets,
        verdict: "approved",
        initialRev: 40,
        cleanupWorktree: true,
        postAction: async () => ({ rev: 41 }),
        postMerge: async (req) => {
          singleCalls.push(req);
          return { merged: true, rev: 41 };
        },
        postMergeBatch: async (req) => {
          batchCalls.push(req);
          return { merged: true, verified: true, mergedCount: targets.length, rev: 45 };
        },
      });

      expect(nextRev).toBe(45);
      expect(singleCalls).toHaveLength(0);
      expect(batchCalls).toHaveLength(1);

      const sent = batchCalls[0];
      expect(sent.command_id).toBeTruthy();
      expect(sent.rev).toBe(40);
      expect(sent.repo).toBe("vernier");
      expect(sent.target).toBe("main");
      expect(sent.targetHead).toBe(TARGET_HEAD);
      expect(sent.updateCheckout).toBe(true);
      expect(sent.confirm_l4).toBe(true);
      expect(sent.cleanup_worktree).toBe(true);
      expect(sent.items).toEqual(
        targets.map((item) => {
          const merge = item.liveRef!.merge!;
          return {
            source: merge.source!,
            sha: merge.sha,
            ...(merge.syncHead ? { syncHead: merge.syncHead } : {}),
          };
        }),
      );
    }

    const built = buildTaskMergeBatchRequest({
      targets: [r1, r2],
      rev: 12,
      cleanupWorktree: false,
      commandId: "cmd-fixed-1",
    });
    expect(built.command_id).toBe("cmd-fixed-1");
    expect(built.cleanup_worktree).toBe(false);
    expect(built.items).toHaveLength(2);
  });

  it("uses postMerge (not postMergeBatch) when only 1 merge target is provided", async () => {
    const r1 = makePartMergeItem("R1", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa");
    expect(canUseAtomicMergeBatch([r1], "approved")).toBe(false);

    const batchCalls: MergeBatchRequest[] = [];
    const singleCalls: DeskMergeRequest[] = [];

    const nextRev = await executeDecideItemsBatch({
      targets: [r1],
      verdict: "approved",
      initialRev: 10,
      cleanupWorktree: true,
      postAction: async () => ({ rev: 11 }),
      postMerge: async (req) => {
        singleCalls.push(req);
        return { merged: true, verified: true, rev: 11 };
      },
      postMergeBatch: async (req) => {
        batchCalls.push(req);
        return { merged: true, verified: true, rev: 12 };
      },
    });

    expect(nextRev).toBe(11);
    expect(singleCalls).toHaveLength(1);
    expect(batchCalls).toHaveLength(0);
    expect(singleCalls[0].source).toBe("feat/vrn-970-r1");
  });

  it("falls back to sequential loop for mismatched targetHead, warnings, conflicts, blocked, duplicate sources, or returned verdict", async () => {
    const baseR1 = makePartMergeItem("R1", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa");
    const diffHeadR2 = makePartMergeItem("R2", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", {
      targetHead: "2222222222222222222222222222222222222222",
    });
    const warnedR2 = makePartMergeItem("R2", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", {
      warnings: ["Ветка требует проверки"],
    });
    const conflictedR2 = makePartMergeItem("R2", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", {
      conflicts: ["web/src/app.tsx"],
    });
    const blockedR2 = makePartMergeItem("R2", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", {
      mergeBlocked: "Открыт активный запуск",
    });
    const cantMergeR2 = makePartMergeItem("R2", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", {
      canMerge: false,
    });
    const duplicateSourceR2 = makePartMergeItem("R2", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", {
      source: "feat/vrn-970-r1",
    });
    const diffCheckoutR2 = makePartMergeItem("R2", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", {
      updateCheckout: false,
    });

    expect(canUseAtomicMergeBatch([baseR1, diffHeadR2], "approved")).toBe(false);
    expect(canUseAtomicMergeBatch([baseR1, warnedR2], "approved")).toBe(false);
    expect(canUseAtomicMergeBatch([baseR1, conflictedR2], "approved")).toBe(false);
    expect(canUseAtomicMergeBatch([baseR1, blockedR2], "approved")).toBe(false);
    expect(canUseAtomicMergeBatch([baseR1, cantMergeR2], "approved")).toBe(false);
    expect(canUseAtomicMergeBatch([baseR1, duplicateSourceR2], "approved")).toBe(false);
    expect(canUseAtomicMergeBatch([baseR1, diffCheckoutR2], "approved")).toBe(false);

    // 1) Mismatched targetHead -> sequential postMerge
    const singleCalls1: DeskMergeRequest[] = [];
    let batchCount1 = 0;
    const rev1 = await executeDecideItemsBatch({
      targets: [baseR1, diffHeadR2],
      verdict: "approved",
      initialRev: 20,
      postAction: async () => ({ rev: 21 }),
      postMerge: async (req) => {
        singleCalls1.push(req);
        return { merged: true, verified: true, rev: (req.rev ?? 20) + 1 };
      },
      postMergeBatch: async () => {
        batchCount1 += 1;
        return { merged: true };
      },
    });
    expect(rev1).toBe(22);
    expect(batchCount1).toBe(0);
    expect(singleCalls1).toHaveLength(2);

    // 2) Warnings present -> sequential postMerge
    const singleCalls2: DeskMergeRequest[] = [];
    let batchCount2 = 0;
    const rev2 = await executeDecideItemsBatch({
      targets: [baseR1, warnedR2],
      verdict: "approved",
      initialRev: 30,
      postAction: async () => ({ rev: 31 }),
      postMerge: async (req) => {
        singleCalls2.push(req);
        return { merged: true, verified: true, rev: (req.rev ?? 30) + 1 };
      },
      postMergeBatch: async () => {
        batchCount2 += 1;
        return { merged: true };
      },
    });
    expect(rev2).toBe(32);
    expect(batchCount2).toBe(0);
    expect(singleCalls2).toHaveLength(2);

    // 3) Verdict === "returned" -> sequential return_merge actions, never postMergeBatch
    const r2Compatible = makePartMergeItem("R2", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb");
    expect(canUseAtomicMergeBatch([baseR1, r2Compatible], "returned")).toBe(false);
    const actions: Command[] = [];
    let batchCount3 = 0;
    const rev3 = await executeDecideItemsBatch({
      targets: [baseR1, r2Compatible],
      verdict: "returned",
      reason: "Нужна доработка",
      initialRev: 50,
      postAction: async (cmd) => {
        actions.push(cmd);
        return { rev: cmd.Rev + 1 };
      },
      postMerge: async () => ({ merged: true }),
      postMergeBatch: async () => {
        batchCount3 += 1;
        return { merged: true };
      },
    });
    expect(rev3).toBe(52);
    expect(batchCount3).toBe(0);
    expect(actions).toHaveLength(2);
    expect(actions.every((a) => a.Action === "return_merge")).toBe(true);
  });

  it("runDecideItems uses postMergeBatch for 2 compatible merge targets, clears mergeErrorsByCode, calls invalidateAll(nextRev), and shows success toast", async () => {
    const r1 = makePartMergeItem("R1", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa");
    const r2 = makePartMergeItem("R2", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb");

    let mergeErrorsByCode: Record<string, string> = {
      "VRN-970": "Предыдущая ошибка слияния",
      "VRN-100": "Ошибка другой задачи",
    };
    const invalidations: Array<number | undefined> = [];
    const toasts: Array<{ kind: string; message: string; description?: string }> = [];
    const notify: DeskToastNotifier = {
      success: (message, opts) => toasts.push({ kind: "success", message, description: opts?.description }),
      warning: (message, opts) => toasts.push({ kind: "warning", message, description: opts?.description }),
      error: (message, opts) => toasts.push({ kind: "error", message, description: opts?.description }),
    };

    const batchCalls: MergeBatchRequest[] = [];
    let singleCalls = 0;

    const ok = await runDecideItems(
      {
        liveReady: true,
        rev: 60,
        defaultRepo: "vernier",
        invalidateAll: (minRev) => {
          invalidations.push(minRev);
        },
        setDemoItems: () => {},
        setMergeErrorsByCode: (updater) => {
          mergeErrorsByCode = typeof updater === "function" ? updater(mergeErrorsByCode) : updater;
        },
        postAction: async () => ({ rev: 61 }),
        postMerge: async () => {
          singleCalls += 1;
          return { merged: true, rev: 61 };
        },
        postMergeBatch: async (req) => {
          batchCalls.push(req);
          return { merged: true, verified: true, mergedCount: 2, rev: 64 };
        },
        notify,
      },
      [r1, r2],
      "approved",
      undefined,
      { cleanupWorktree: true },
    );

    expect(ok).toBe(true);
    expect(singleCalls).toBe(0);
    expect(batchCalls).toHaveLength(1);
    expect(batchCalls[0].cleanup_worktree).toBe(true);
    expect(batchCalls[0].confirm_l4).toBe(true);
    expect(batchCalls[0].items).toHaveLength(2);
    expect(mergeErrorsByCode["VRN-970"]).toBeUndefined();
    expect(mergeErrorsByCode["VRN-100"]).toBe("Ошибка другой задачи");
    expect(invalidations).toEqual([64]);
    expect(toasts).toHaveLength(1);
    expect(toasts[0].kind).toBe("success");
    expect(toasts[0].message).toContain("2");
  });
});
