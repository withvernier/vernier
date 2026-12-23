import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { buildInitialDemoItems } from "@/api/desk/demo";
import { appendDemoThreadReply } from "@/api/desk/desk-mutation-actions";
import { mapSnapshotToLiveItems } from "@/api/desk/snapshot";
import {
  resolveReplyTaskId,
  runCloseTask,
  type DeskToastNotifier,
} from "@/api/desk/use-desk-mutations";
import { getGetStateQueryKey } from "@/api/generated/desk";
import type { Command, StateSnapshot } from "@/api/generated/model";
import { useDeskData, type DeskInboxItem } from "@/api/use-desk-data";
import type { MockInboxItem } from "@/data/mock-desk-types";
import { buildStreamEntities } from "@/lib/stream-entities";
import { buildThreadTree, defaultReplyTarget } from "@/lib/thread-tree";

const originalDateNow = Date.now;
const originalFetch = globalThis.fetch;

afterEach(() => {
  Date.now = originalDateNow;
  globalThis.fetch = originalFetch;
});

function makeMockInbox(
  id: string,
  title: string,
  messages: MockInboxItem["messages"] = [],
): MockInboxItem {
  return {
    id,
    task: `VRN-${id}`,
    title,
    kind: "decision",
    level: "L1",
    risk: "low",
    riskReason: "Тест",
    unread: true,
    status: "pending",
    author: "Вы",
    time: "сейчас",
    summary: title,
    body: [title],
    messages,
    unblocks: [],
    paths: [],
    timeline: [],
  };
}

function makeRawLetter(
  id: number,
  extra: Record<string, unknown> = {},
): Record<string, unknown> {
  return {
    id,
    task: "ta",
    thread: "root",
    title: "Протокол",
    body: `Текст ${id}`,
    status: "linked",
    sender: "Алла",
    created_at: `2026-10-10T10:00:0${id}Z`,
    ...extra,
  };
}

function mountLiveDesk(snapshot: StateSnapshot) {
  const client = new QueryClient();
  client.setQueryData(getGetStateQueryKey(), snapshot);
  let result!: ReturnType<typeof useDeskData>;
  function Probe() {
    result = useDeskData("live");
    return null;
  }
  renderToStaticMarkup(
    React.createElement(
      QueryClientProvider,
      { client },
      React.createElement(Probe),
    ),
  );
  return result;
}

describe("R4 challenge · C1 & C2 unique positive demo reply IDs", () => {
  it("never collides with an occupied ID even when Date.now() % 100_000 matches", () => {
    const demo = buildInitialDemoItems([
      makeMockInbox("1", "Редакция"),
      makeMockInbox("2", "Другая ветка", [
        {
          id: "m1",
          author: "Анна",
          role: "human",
          time: "5м",
          text: "Сообщение",
        },
      ]),
    ]);
    // Second item has letter ID 301; clock modulo matches occupied #104.
    Date.now = () => 1_800_000_000_104;
    const afterFirst = appendDemoThreadReply(
      demo,
      (item) => item.id === "1",
      "Редакция",
      "Первый",
      104,
    );
    const firstAdded = afterFirst[0].threadLetters!.at(-1)!;
    expect(firstAdded.id).toBeGreaterThan(301);
    expect(firstAdded.id).not.toBe(104);
    expect(firstAdded.parent).toBe(104);

    Date.now = () => 1_800_000_000_104;
    const afterSecond = appendDemoThreadReply(
      afterFirst,
      (item) => item.id === "1",
      "Редакция",
      "Второй",
      firstAdded.id,
    );
    const letters = afterSecond[0].threadLetters!;
    const secondAdded = letters.at(-1)!;
    expect(secondAdded.id).toBeGreaterThan(firstAdded.id);
    expect(secondAdded.parent).toBe(firstAdded.id);

    const flatRows = buildThreadTree(letters, true);
    const treeRows = buildThreadTree(letters, false);
    expect(flatRows).toHaveLength(6);
    expect(treeRows).toHaveLength(6);
    expect(treeRows.filter((row) => row.letter.body === "Первый")).toHaveLength(1);
    expect(treeRows.filter((row) => row.letter.body === "Второй")).toHaveLength(1);
  });

  it("never returns ID 0 on 100-second boundary or empty thread and keeps replies nested", () => {
    const emptyItem: DeskInboxItem = {
      ...makeMockInbox("empty", "Пустая ветка"),
      threadLetters: [],
    };
    Date.now = () => 1_800_000_000_000;
    const afterFirst = appendDemoThreadReply(
      [emptyItem],
      () => true,
      "Пустая ветка",
      "Корневой ответ",
    );
    const first = afterFirst[0].threadLetters![0];
    expect(first.id).toBe(1);
    expect(first.parent).toBeNull();

    const afterSecond = appendDemoThreadReply(
      afterFirst,
      () => true,
      "Пустая ветка",
      "Вложенный ответ",
      first.id,
    );
    const letters = afterSecond[0].threadLetters!;
    const second = letters[1];
    expect(second.id).toBe(2);
    expect(second.parent).toBe(first.id);

    const expanded = buildThreadTree(letters, false);
    expect(expanded.map((r) => [r.letter.id, r.depth])).toEqual([
      [1, 0],
      [2, 1],
    ]);

    const collapsed = buildThreadTree(letters, false, new Set([first.id]));
    expect(collapsed.map((r) => r.letter.id)).toEqual([1]);
  });
});

describe("R4 challenge · C5 chronological sorting of task letters", () => {
  const baseTask = {
    id: "ta",
    number: 12,
    kind: "work",
    state: "needs_plan",
    title: "План",
  };

  it("orders task letters by created_at even when a newer message has a smaller ID", () => {
    const snapshot = {
      project: "repo",
      scope: "project",
      repos: {},
      unblocks: {},
      merges: [],
      data: {
        rev: 10,
        tasks: [baseTask],
        letters: [
          makeRawLetter(1, { created_at: "2026-10-10T10:00:03Z" }),
          makeRawLetter(2, { created_at: "2026-10-10T10:00:02Z" }),
        ],
      },
    } as unknown as StateSnapshot;

    const mapped = mapSnapshotToLiveItems(snapshot);
    expect(mapped.tasks[0].letters.map((l) => l.id)).toEqual([2, 1]);

    const entity = buildStreamEntities(
      mapped.tasks,
      mapped.items,
      mapped.reviews,
    )[0];
    expect(entity.letters.map((l) => l.id)).toEqual([2, 1]);
    expect(buildThreadTree(entity.letters, true).map((r) => r.letter.id)).toEqual([
      2, 1,
    ]);
    expect(defaultReplyTarget(entity.letters)?.id).toBe(1);
  });

  it("places a newer lower-ID reply last in merged task letters and breaks equal-time ties by ID", () => {
    const demo = buildInitialDemoItems([makeMockInbox("1", "Редакция")]);
    const newerLowerIdLetter = {
      id: 15,
      parent: 104,
      sender: "Вы",
      title: "Редакция",
      body: "Новый ответ",
      createdAt: new Date(Date.now() + 60_000).toISOString(),
      timeLabel: "сейчас",
      status: "open",
    };
    const taskSnapshot = {
      project: "repo",
      scope: "project",
      repos: {},
      unblocks: {},
      merges: [],
      data: { rev: 11, tasks: [baseTask], letters: [] },
    } as unknown as StateSnapshot;
    const { tasks } = mapSnapshotToLiveItems(taskSnapshot);
    const mergedEntity = buildStreamEntities(
      [
        {
          ...tasks[0],
          letters: [...demo[0].threadLetters!, newerLowerIdLetter],
        },
      ],
      [],
      [],
    )[0];
    expect(mergedEntity.letters.map((l) => l.id)).toEqual([
      101, 102, 103, 104, 15,
    ]);

    const tieSnapshot = {
      project: "repo",
      scope: "project",
      repos: {},
      unblocks: {},
      merges: [],
      data: {
        rev: 12,
        tasks: [baseTask],
        letters: [
          makeRawLetter(5, { created_at: "2026-10-10T10:00:01Z" }),
          makeRawLetter(2, { created_at: "2026-10-10T10:00:01Z" }),
        ],
      },
    } as unknown as StateSnapshot;
    const tied = mapSnapshotToLiveItems(tieSnapshot);
    expect(tied.tasks[0].letters.map((l) => l.id)).toEqual([2, 5]);
    const tiedEntity = buildStreamEntities(
      tied.tasks,
      tied.items,
      tied.reviews,
    )[0];
    expect(tiedEntity.letters.map((l) => l.id)).toEqual([2, 5]);
  });
});

describe("R4 challenge · C11 reply target task compatibility in mixed threads", () => {
  const mixedSnapshot = {
    project: "repo",
    scope: "project",
    repos: {},
    unblocks: {},
    merges: [],
    data: {
      rev: 50,
      tasks: [
        {
          id: "ta",
          number: 12,
          kind: "work",
          state: "needs_plan",
          title: "План",
        },
      ],
      letters: [
        makeRawLetter(1, { task: "ta", status: "linked" }),
        makeRawLetter(2, { task: null, parent: 1, status: "pending" }),
      ],
    },
  } as unknown as StateSnapshot;

  it("sends empty Task when replying to unlinked child #2 and keeps Task 'ta' for root #1", async () => {
    expect(resolveReplyTaskId(mixedSnapshot, 2, "ta")).toBe("");
    expect(resolveReplyTaskId(mixedSnapshot, 1, "ta")).toBe("ta");
    expect(resolveReplyTaskId(mixedSnapshot, 0, "ta")).toBe("ta");
    expect(resolveReplyTaskId(mixedSnapshot, 999, "ta")).toBe("");

    const sent: Command[] = [];
    globalThis.fetch = (async (_input, init) => {
      sent.push(JSON.parse(String(init?.body)));
      return Response.json({ rev: 51 });
    }) as typeof fetch;

    const live = mountLiveDesk(mixedSnapshot);
    const entity = buildStreamEntities(
      live.tasks,
      live.inboxItems,
      live.liveReviews,
    )[0];
    const inboxItem = entity.inboxItem!;
    expect(inboxItem.liveRef?.taskId).toBeUndefined();
    expect(inboxItem.liveRef?.letterId).toBe(2);

    // Explicit reply to unlinked child #2 must not forward root's taskId "ta".
    await live.sendReply(inboxItem, "Ответ на непривязанное письмо", 2);
    // Implicit default reply targeting liveRef.letterId (#2) must also omit "ta".
    await live.sendReply(inboxItem, "Ответ по умолчанию");
    // Reply to linked root #1 preserves Task "ta".
    await live.sendReply(inboxItem, "Ответ на корневое письмо", 1);

    expect(sent).toHaveLength(3);
    expect({ Action: sent[0].Action, ID: sent[0].ID, Task: sent[0].Task }).toEqual({
      Action: "receive",
      ID: 2,
      Task: "",
    });
    expect({ Action: sent[1].Action, ID: sent[1].ID, Task: sent[1].Task }).toEqual({
      Action: "receive",
      ID: 2,
      Task: "",
    });
    expect({ Action: sent[2].Action, ID: sent[2].ID, Task: sent[2].Task }).toEqual({
      Action: "receive",
      ID: 1,
      Task: "ta",
    });
  });

  it("preserves Task binding on linked threads, new task replies, and runCloseTask", async () => {
    const linkedSnapshot = {
      ...mixedSnapshot,
      data: {
        rev: 60,
        tasks: [
          {
            id: "ta",
            number: 12,
            kind: "work",
            state: "needs_plan",
            title: "План",
          },
        ],
        letters: [
          makeRawLetter(1, { task: "ta", status: "linked" }),
          makeRawLetter(2, { task: "ta", parent: 1, status: "linked" }),
        ],
      },
    } as unknown as StateSnapshot;

    const sent: Command[] = [];
    globalThis.fetch = (async (_input, init) => {
      sent.push(JSON.parse(String(init?.body)));
      return Response.json({ rev: 61 });
    }) as typeof fetch;

    const live = mountLiveDesk(linkedSnapshot);
    const linkedItem = live.inboxItems.find((item) => item.liveRef?.letterId === 2)!;
    await live.sendReply(linkedItem, "Обычный ответ в задаче", 2);
    await live.sendTaskReply({ ...live.tasks[0], letters: [] }, "Первое письмо в задаче");

    expect(sent).toHaveLength(2);
    expect({ ID: sent[0].ID, Task: sent[0].Task }).toEqual({
      ID: 2,
      Task: "ta",
    });
    expect({ ID: sent[1].ID, Task: sent[1].Task }).toEqual({
      ID: 0,
      Task: "ta",
    });

    const closeCommands: Command[] = [];
    const noopNotify: DeskToastNotifier = {
      success: () => {},
      warning: () => {},
      error: () => {},
    };
    await runCloseTask(
      {
        liveReady: true,
        rev: 61,
        invalidateAll: () => {},
        setDemoItems: () => {},
        postAction: async (cmd) => {
          closeCommands.push(cmd);
          return { rev: 62 };
        },
        notify: noopNotify,
      },
      linkedItem,
      "Закрыто",
    );
    expect(closeCommands).toHaveLength(1);
    expect(closeCommands[0].Action).toBe("close_task");
    expect(closeCommands[0].Task).toBe("ta");
  });
});
