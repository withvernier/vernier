import { describe, expect, it } from "bun:test";
import type { StateSnapshot } from "@/api/generated/model";
import { mapSnapshotToLiveItems } from "@/api/desk/snapshot";
import type { RawLetter, RawTask } from "@/api/desk/types";
import { buildStreamEntities } from "@/lib/stream-entities";
import { defaultReplyTarget } from "@/lib/thread-tree";

function makeTask(overrides: Partial<RawTask> = {}): RawTask {
  return {
    id: "ta",
    number: 12,
    kind: "work",
    state: "needs_plan",
    title: "План",
    ...overrides,
  };
}

function makeLetter(
  id: number,
  overrides: Partial<RawLetter> = {},
): RawLetter {
  return {
    id,
    task: "ta",
    thread: "root",
    title: "Протокол",
    body: `Текст ${id}`,
    status: "linked",
    sender: "Алла",
    created_at: `2026-10-10T10:00:0${id}Z`,
    ...overrides,
  };
}

function buildSnapshot(letters: RawLetter[], tasks: RawTask[] = [makeTask()]) {
  const snapshot = {
    data: { tasks, letters },
  } as unknown as StateSnapshot;
  const mapped = mapSnapshotToLiveItems(snapshot);
  const entities = buildStreamEntities(mapped.tasks, mapped.items, mapped.reviews);
  return { ...mapped, entities };
}

describe("challenge-r4 C11: mixed thread liveRef.taskId compatibility", () => {
  it("omits liveRef.taskId when replying to an unlinked child letter in a mixed thread", () => {
    const { entities } = buildSnapshot([
      makeLetter(1),
      makeLetter(2, { task: null, parent: 1, status: "pending" }),
    ]);

    expect(entities).toHaveLength(1);
    const entity = entities[0];
    expect(entity.code).toBe("VRN-12");
    expect(entity.taskItem?.id).toBe("ta");

    const replyTarget = defaultReplyTarget(entity.letters);
    expect(replyTarget?.id).toBe(2);
    expect(entity.inboxItem?.liveRef?.letterId).toBe(2);
    expect(entity.inboxItem?.liveRef?.taskId).toBeUndefined();
  });

  it("preserves liveRef.taskId when both root and child letters are linked to the task", () => {
    const { entities } = buildSnapshot([
      makeLetter(1),
      makeLetter(2, { task: "ta", parent: 1, status: "linked" }),
    ]);

    expect(entities).toHaveLength(1);
    const entity = entities[0];
    const replyTarget = defaultReplyTarget(entity.letters);
    expect(replyTarget?.id).toBe(2);
    expect(entity.inboxItem?.liveRef?.letterId).toBe(2);
    expect(entity.inboxItem?.liveRef?.taskId).toBe("ta");
  });

  it("keeps the target question letter taskId even if a later child letter is unlinked", () => {
    const { entities } = buildSnapshot([
      makeLetter(1, {
        task: "ta",
        status: "open",
        options: ["Да", "Нет"],
        answer: null,
      }),
      makeLetter(2, { task: null, parent: 1, status: "pending" }),
    ]);

    expect(entities).toHaveLength(1);
    const entity = entities[0];
    expect(entity.inboxItem?.liveRef?.letterId).toBe(1);
    expect(entity.inboxItem?.liveRef?.taskId).toBe("ta");
  });

  it("keeps standalone unlinked proposals without taskId", () => {
    const { items } = buildSnapshot(
      [makeLetter(92, { task: null, thread: "proposal-92", status: "open" })],
      [],
    );

    expect(items).toHaveLength(1);
    expect(items[0].task).toBe("MAIL-92");
    expect(items[0].liveRef?.letterId).toBe(92);
    expect(items[0].liveRef?.taskId).toBeUndefined();
  });
});
