import { afterEach, beforeEach, describe, expect, it } from "bun:test";
import { getLocale, setLocale } from "@/lib/i18n";
import { formatShortTime } from "./desk/snapshot-provenance";
import { mapSnapshotToLiveItems } from "./desk/snapshot";

describe("Desk snapshot timestamps", () => {
  let previousLocale: ReturnType<typeof getLocale>;

  beforeEach(() => {
    previousLocale = getLocale();
    setLocale("ru", { persist: false, notifyBridge: false });
  });

  afterEach(() => {
    setLocale(previousLocale, { persist: false, notifyBridge: false });
  });

  it("keeps relative labels and fallbacks independent of the calendar formatter", () => {
    const ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString();
    const narrow = (value: number, unit: "minute" | "hour") =>
      new Intl.NumberFormat("ru", { style: "unit", unit, unitDisplay: "narrow" }).format(value);
    expect(formatShortTime()).toBe("В реальном времени");
    expect(formatShortTime("invalid")).toBe("В реальном времени");
    expect(formatShortTime("not-a-dateT11:25")).toBe("11:25");
    expect(formatShortTime(ago(0))).toBe("сейчас");
    expect(formatShortTime(ago(12))).toBe(narrow(12, "minute"));
    expect(formatShortTime(ago(1439))).toBe(narrow(23, "hour"));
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
