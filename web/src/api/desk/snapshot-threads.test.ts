import { describe, expect, it } from "bun:test";
import { partitionAndSortStreamEntities } from "@/features/desk/stream-sheet-filters";
import {
  buildStreamEntities,
  entityBucket,
  entityStateMeta,
} from "@/lib/stream-items";
import type { SnapshotContext } from "./snapshot";
import { mapSnapshotThreads } from "./snapshot-threads";
import type { RawLetter } from "./types";

function makeContext(letters: RawLetter[]): SnapshotContext {
  return {
    tasks: [],
    letters,
    merges: [],
    risks: {},
    unblocksMap: {},
    taskById: new Map(),
    rev: 1,
    oobByLetterId: new Map(),
    oobByTaskId: new Map(),
    sessionModeForTask: () => undefined,
    lettersByTaskId: new Map(),
  };
}

function makeLetter(overrides: Partial<RawLetter> & Pick<RawLetter, "id">): RawLetter {
  return {
    title: `Letter #${overrides.id}`,
    body: `Body #${overrides.id}`,
    sender: "Агент",
    status: "accepted",
    task: null,
    created_at: "2026-12-17T00:00:00Z",
    ...overrides,
  };
}

describe("mapSnapshotThreads obsolete filtering", () => {
  it("excludes obsolete question with options and no answer from pending and liveRef.options (flag)", () => {
    const items = mapSnapshotThreads(
      makeContext([
        makeLetter({
          id: 101,
          thread: "t-obsolete-q-flag",
          status: "new",
          obsolete: true,
          options: ["Вариант A", "Вариант B"],
          answer: null,
        }),
      ]),
    );

    expect(items).toHaveLength(1);
    expect(items[0].status).toBe("approved");
    expect(items[0].unread).toBe(false);
    expect(items[0].kind).toBe("decision");
    expect(items[0].liveRef?.options).toBeUndefined();
    expect(items[0].liveRef?.critical).toBeNull();
  });

  it("excludes obsolete question marked by status='obsolete' from pending and liveRef.options", () => {
    const items = mapSnapshotThreads(
      makeContext([
        makeLetter({
          id: 102,
          thread: "t-obsolete-q-status",
          status: "OBSOLETE",
          obsolete: false,
          options: ["Оставить", "Удалить"],
          answer: "",
        }),
      ]),
    );

    expect(items).toHaveLength(1);
    expect(items[0].status).toBe("approved");
    expect(items[0].unread).toBe(false);
    expect(items[0].kind).toBe("decision");
    expect(items[0].liveRef?.options).toBeUndefined();
  });

  it("excludes obsolete critical letter without verdict from pending and liveRef.critical", () => {
    const items = mapSnapshotThreads(
      makeContext([
        makeLetter({
          id: 103,
          thread: "t-obsolete-crit",
          status: "open",
          obsolete: true,
          critical: {
            part: "R1",
            before: "old",
            change: "new",
            verdict: null,
          },
        }),
      ]),
    );

    expect(items).toHaveLength(1);
    expect(items[0].status).toBe("approved");
    expect(items[0].unread).toBe(false);
    expect(items[0].kind).toBe("decision");
    expect(items[0].level).toBe("L1");
    expect(items[0].liveRef?.critical).toBeNull();
  });

  it("keeps active non-obsolete question pending with kind='question' and liveRef.options", () => {
    const items = mapSnapshotThreads(
      makeContext([
        makeLetter({
          id: 104,
          thread: "t-active-q",
          status: "accepted",
          obsolete: false,
          options: ["Да", "Нет"],
          answer: null,
        }),
      ]),
    );

    expect(items).toHaveLength(1);
    expect(items[0].status).toBe("pending");
    expect(items[0].unread).toBe(true);
    expect(items[0].kind).toBe("question");
    expect(items[0].liveRef?.letterId).toBe(104);
    expect(items[0].liveRef?.options).toEqual(["Да", "Нет"]);
  });

  it("skips obsolete question in a mixed thread and keeps active non-obsolete critical letter", () => {
    const items = mapSnapshotThreads(
      makeContext([
        makeLetter({
          id: 201,
          thread: "t-mixed",
          status: "obsolete",
          obsolete: true,
          options: ["Старый вариант"],
          answer: null,
          created_at: "2026-12-17T00:00:00Z",
        }),
        makeLetter({
          id: 202,
          thread: "t-mixed",
          status: "accepted",
          obsolete: false,
          critical: {
            part: "R2",
            before: "v1",
            change: "v2",
            verdict: null,
          },
          created_at: "2026-12-17T00:01:00Z",
        }),
      ]),
    );

    expect(items).toHaveLength(1);
    expect(items[0].status).toBe("pending");
    expect(items[0].unread).toBe(true);
    expect(items[0].kind).toBe("review");
    expect(items[0].level).toBe("L3");
    expect(items[0].liveRef?.letterId).toBe(202);
    expect(items[0].liveRef?.options).toBeUndefined();
    expect(items[0].liveRef?.critical?.part).toBe("R2");
  });
});

describe("mapSnapshotThreads dismissed proposal", () => {
  it("maps dismissed MAIL-92 without task to dismissed status, neutral badge, bucket 3 and restArchive", () => {
    const items = mapSnapshotThreads(
      makeContext([
        makeLetter({
          id: 92,
          thread: "t-dismissed-proposal",
          title: "Отклонённое предложение",
          status: "dismissed",
          task: null,
        }),
      ]),
    );

    expect(items).toHaveLength(1);
    expect(items[0].task).toBe("MAIL-92");
    expect(items[0].unread).toBe(false);
    expect(items[0].status).toBe("dismissed");

    const entities = buildStreamEntities([], items, []);
    expect(entities).toHaveLength(1);
    expect(entityStateMeta(entities[0])).toEqual({
      label: "Отклонено",
      variant: "neutral",
    });
    expect(entityBucket(entities[0])).toBe(3);

    const groups = partitionAndSortStreamEntities(entities, entities, true);
    expect(groups.restArchive.map((e) => e.code)).toEqual(["MAIL-92"]);
    expect(groups.waiting).toHaveLength(0);
    expect(groups.inWork).toHaveLength(0);
    expect(groups.recentTail).toHaveLength(0);
  });
});
