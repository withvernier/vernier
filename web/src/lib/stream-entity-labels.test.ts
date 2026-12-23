import { describe, expect, it } from "bun:test";
import type { DeskInboxItem, DeskTaskItem } from "@/api/use-desk-data";
import { partitionAndSortStreamEntities } from "@/features/desk/stream-sheet-filters";
import type { DeskThreadLetter } from "@/lib/thread-tree";
import { buildStreamEntities } from "./stream-entities";
import {
  dedupeUnblocks,
  inferSystemArea,
  isKnowledgeMaintenanceTask,
  type KnowledgeMaintenanceLetterSource,
  parseUnblockEntry,
} from "./stream-entity-labels";
import { buildTaskEntity } from "./stream-task-builder";

function makeLetter(
  overrides: Partial<DeskThreadLetter> = {},
): DeskThreadLetter {
  return {
    id: 1,
    parent: null,
    sender: "Анна",
    senderKind: "human",
    title: "Задача",
    body: "Описание",
    createdAt: "2026-12-22T10:00:00Z",
    timeLabel: "10:00",
    status: "linked",
    ...overrides,
  };
}

function makeTask(overrides: Partial<DeskTaskItem> = {}): DeskTaskItem {
  return {
    id: "task-1",
    code: "VRN-101",
    number: 101,
    title: "Не обновить знания проекта, а исправить расчёт",
    kind: "work",
    parent: null,
    state: "results_due",
    risk: "low",
    branch: "main",
    parts: [],
    runs: [],
    inputChecks: [],
    letters: [],
    history: [],
    unblocks: [],
    ...overrides,
  };
}

function makeInboxItem(overrides: Partial<DeskInboxItem> = {}): DeskInboxItem {
  return {
    id: "inbox-1",
    task: "VRN-202",
    title: "Не обновить знания проекта, а исправить расчёт",
    kind: "review",
    level: "L2",
    risk: "low",
    riskReason: "Обычная задача",
    origin: "internal",
    unread: false,
    status: "returned",
    author: "Анна",
    senderKind: "human",
    time: "10:00",
    summary: "Сводка",
    body: ["Текст"],
    messages: [],
    unblocks: [],
    paths: [],
    timeline: [],
    ...overrides,
  };
}

describe("isKnowledgeMaintenanceTask", () => {
  it("never classifies ordinary user tasks as maintenance based on title substring", () => {
    expect(
      isKnowledgeMaintenanceTask({
        title: "Не обновить знания проекта, а исправить расчёт",
        sender: "Анна",
        senderKind: "human",
      }),
    ).toBe(false);

    expect(
      isKnowledgeMaintenanceTask({
        title: "Обновить знания проекта после слияния",
        sender: "Анна",
        senderKind: "human",
      }),
    ).toBe(false);

    expect(
      isKnowledgeMaintenanceTask({
        title: "Обновить знания проекта после слияния",
      }),
    ).toBe(false);
  });

  it("matches explicit system knowledge sources regardless of title language or spacing", () => {
    expect(
      isKnowledgeMaintenanceTask({
        sender: "system:knowledge",
        title: "Update project knowledge after merge",
      }),
    ).toBe(true);

    expect(
      isKnowledgeMaintenanceTask({
        channelLabel: "system",
        senderKind: "system",
        title: "Обновить  знания проекта после слияния",
      }),
    ).toBe(true);

    const systemLetter: KnowledgeMaintenanceLetterSource = {
      sender: "system:knowledge",
      senderKind: "system",
      channelLabel: "system",
    };
    expect(
      isKnowledgeMaintenanceTask({
        letters: [systemLetter],
        title: "Update project knowledge",
      }),
    ).toBe(true);

    expect(
      isKnowledgeMaintenanceTask({
        letters: [
          {
            sender: "Vernier",
            senderKind: "unknown",
            provenance: { channel: "system", sender_kind: "system" },
          },
        ],
        title: "Refresh architecture docs",
      }),
    ).toBe(true);

    expect(
      isKnowledgeMaintenanceTask({
        letters: [
          {
            sender: "Vernier",
            senderKind: "agent",
            provenance: {
              channel: "system",
              sender_kind: "agent",
              ingress_principal_id: "system:knowledge",
            },
          },
        ],
        title: "Update project knowledge",
      }),
    ).toBe(true);
  });

  it("supports legacy system-channel agent refresh notices while rejecting negated or unrelated titles", () => {
    const legacyRefreshLetter = makeLetter({
      sender: "Vernier",
      senderKind: "agent",
      provenance: { channel: "system", sender_kind: "agent" },
    });

    expect(
      isKnowledgeMaintenanceTask({
        letters: [legacyRefreshLetter],
        title: "Обновить  знания проекта после слияния",
      }),
    ).toBe(true);

    expect(
      isKnowledgeMaintenanceTask({
        letters: [legacyRefreshLetter],
        title: "Update project knowledge after merge",
      }),
    ).toBe(true);

    expect(
      isKnowledgeMaintenanceTask({
        letters: [legacyRefreshLetter],
        title: "Не обновить знания проекта, а исправить расчёт",
      }),
    ).toBe(false);

    expect(
      isKnowledgeMaintenanceTask({
        letters: [legacyRefreshLetter],
        title: "Задача закрыта оператором",
      }),
    ).toBe(false);
  });
});

describe("stream entity builders and stream-sheet partitioning", () => {
  it("routes negated user task to inWork rather than maintenance", () => {
    const entity = buildTaskEntity(
      makeTask({
        code: "VRN-101",
        number: 101,
        title: "Не обновить знания проекта, а исправить расчёт",
        letters: [
          makeLetter({
            sender: "Анна",
            senderKind: "human",
            title: "Не обновить знания проекта, а исправить расчёт",
          }),
        ],
      }),
      [],
    );

    expect(entity.isKnowledgeMaintenance).toBe(false);

    const groups = partitionAndSortStreamEntities([entity], [entity], false);
    expect(groups.inWork.map((e) => e.code)).toEqual(["VRN-101"]);
    expect(groups.maintenance).toEqual([]);
  });

  it("routes system knowledge maintenance tasks to maintenance regardless of title locale or spacing", () => {
    const systemLetter = makeLetter({
      id: 10,
      sender: "system:knowledge",
      channelLabel: "system",
      provenance: { channel: "system", sender_kind: "system" },
    });

    const englishTask = buildTaskEntity(
      makeTask({
        id: "task-en",
        code: "VRN-102",
        number: 102,
        title: "Update project knowledge",
        letters: [systemLetter],
      }),
      [],
    );

    const doubleSpaceTask = buildTaskEntity(
      makeTask({
        id: "task-sp",
        code: "VRN-103",
        number: 103,
        title: "Обновить  знания проекта после слияния",
        letters: [systemLetter],
      }),
      [],
    );

    expect(englishTask.isKnowledgeMaintenance).toBe(true);
    expect(doubleSpaceTask.isKnowledgeMaintenance).toBe(true);

    const all = [englishTask, doubleSpaceTask];
    const groups = partitionAndSortStreamEntities(all, all, false);
    expect(groups.maintenance.map((e) => e.code)).toEqual([
      "VRN-103",
      "VRN-102",
    ]);
    expect(groups.inWork).toEqual([]);
  });

  it("uses provenance in buildStreamEntities for standalone inbox items", () => {
    const userInbox = makeInboxItem({
      id: "inbox-user",
      task: "VRN-201",
      title: "Не обновить знания проекта, а исправить расчёт",
      author: "Анна",
      senderKind: "human",
    });

    const systemInbox = makeInboxItem({
      id: "inbox-sys",
      task: "VRN-202",
      title: "Update project knowledge",
      author: "system:knowledge",
      senderKind: "system",
      channelLabel: "system",
    });

    const entities = buildStreamEntities([], [userInbox, systemInbox], []);
    const byCode = new Map(entities.map((e) => [e.code, e]));

    expect(byCode.get("VRN-201")?.isKnowledgeMaintenance).toBe(false);
    expect(byCode.get("VRN-202")?.isKnowledgeMaintenance).toBe(true);

    const groups = partitionAndSortStreamEntities(entities, entities, false);
    expect(groups.inWork.map((e) => e.code)).toEqual(["VRN-201"]);
    expect(groups.maintenance.map((e) => e.code)).toEqual(["VRN-202"]);
  });

  it("does not synthesize system/agent provenance by mixing channel and senderKind from separate letters", () => {
    const entity = buildTaskEntity(
      makeTask({
        code: "VRN-205",
        number: 205,
        title: "Update project knowledge after merge",
        letters: [
          makeLetter({
            id: 1,
            channelLabel: "system",
            senderKind: "human",
            createdAt: "2026-12-22T10:00:01Z",
          }),
          makeLetter({
            id: 2,
            channelLabel: "desk",
            senderKind: "agent",
            createdAt: "2026-12-22T10:00:02Z",
          }),
        ],
      }),
      [],
    );

    expect(entity.isKnowledgeMaintenance).toBe(false);
    expect(entity.channelLabel).toBe("desk");
    expect(entity.senderKind).toBe("agent");
  });
});

describe("inferSystemArea and unblock entry parsing", () => {
  it("matches internal only on path segment boundaries and preserves ui-kit classification", () => {
    expect(inferSystemArea(["web/src/components/noninternal/Button.tsx"])).toBe(
      "ui-kit",
    );
    expect(inferSystemArea(["web/src/components/other/Button.tsx"])).toBe(
      "ui-kit",
    );
    expect(inferSystemArea(["internal/core/handler.go"])).toBe("core");
    expect(inferSystemArea(["cmd/internal/core/handler.go"])).toBe("core");
  });

  it("extracts leading custom-prefix keys in parseUnblockEntry and dedupeUnblocks", () => {
    expect(parseUnblockEntry("A2-42 · Search")).toEqual({
      code: "A2-42",
      title: "Search",
      raw: "A2-42 · Search",
    });
    expect(parseUnblockEntry("A2-42 · Port VRN-16", "VRN")).toEqual({
      code: "A2-42",
      title: "Port VRN-16",
      raw: "A2-42 · Port VRN-16",
    });
    expect(
      dedupeUnblocks(["A2-42", "A2-42 · Port VRN-16", "VRN-16"], "VRN"),
    ).toEqual(["A2-42 · Port VRN-16", "VRN-16"]);
  });
});
