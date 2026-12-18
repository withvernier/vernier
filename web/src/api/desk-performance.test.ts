import { describe, expect, it } from "bun:test";
import { formatShortTime } from "./desk/snapshot-provenance";
import { mapSnapshotToLiveItems } from "./desk/snapshot";

describe("Desk snapshot timestamps", () => {
  it("keeps relative labels and fallbacks independent of the calendar formatter", () => {
    const ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString();
    expect(formatShortTime()).toBe("live");
    expect(formatShortTime("invalid")).toBe("live");
    expect(formatShortTime("not-a-dateT11:25")).toBe("11:25");
    expect(formatShortTime(ago(0))).toBe("сейчас");
    expect(formatShortTime(ago(12))).toBe("12м");
    expect(formatShortTime(ago(1439))).toBe("23ч");
  });

  it("formats old letters in local time across the calendar and keeps thread order", () => {
    const letters = Array.from({ length: 12 }, (_, month) => ({
      id: month + 1,
      thread: "history",
      title: "Обновление",
      task: "t1",
      status: "answered",
      created_at: new Date(Date.UTC(2020, month, 1, 23, 45)).toISOString(),
    }));
    const expected = letters.map(({ created_at }) =>
      new Date(created_at).toLocaleDateString("ru-RU", { day: "numeric", month: "short" }),
    );
    const { tasks, items } = mapSnapshotToLiveItems({
      project: "demo", scope: "project", repos: {}, merges: [], unblocks: {},
      data: {
        tasks: [{ id: "t1", number: 1, title: "Задача", kind: "work" }],
        letters: letters.reverse(),
      },
    });
    expect(tasks[0].letters.map((l) => l.timeLabel)).toEqual(expected);
    expect(items[0].threadLetters?.map((l) => l.timeLabel)).toEqual(expected);
    expect(items[0].time).toBe(expected[11]);
  });
});
