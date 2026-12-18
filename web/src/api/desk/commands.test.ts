import { describe, expect, it } from "bun:test";
import type { Command } from "@/api/generated/model";
import { executeDecideItemsBatch, makeCommand } from "./commands";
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
