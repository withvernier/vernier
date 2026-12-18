import { describe, expect, it } from "bun:test";
import { loadReplyDrafts, saveReplyDrafts } from "@/lib/ergonomics";
import {
  buildThreadTree,
  defaultReplyTarget,
  formatQuoteMarkdown,
  pluralMessages,
  threadParticipants,
  type DeskThreadLetter,
} from "@/lib/thread-tree";

function makeLetter(
  id: number,
  overrides: Partial<DeskThreadLetter> = {},
): DeskThreadLetter {
  return {
    id,
    parent: null,
    sender: "Агент · codex",
    title: `Сообщение #${id}`,
    body: `Тело письма #${id}`,
    createdAt: "2026-12-14T10:00:00Z",
    timeLabel: "10:00",
    status: "open",
    ...overrides,
  };
}

describe("thread-tree and reply drafts", () => {
  it("reply trees keep branches together and flat mode follows mail order", () => {
    const letters = [
      makeLetter(1, { sender: "Вы", title: "Root 1" }),
      makeLetter(2, { sender: "Агент", title: "Root 2" }),
      makeLetter(3, { parent: 1, sender: "Агент", title: "Reply to 1" }),
      makeLetter(4, { parent: 3, sender: "Вы", title: "Nested reply to 3" }),
      makeLetter(5, { parent: 2, sender: "Вы", title: "Reply to 2" }),
    ];

    const tree = buildThreadTree(letters, false);
    expect(tree.map((r) => r.letter.id)).toEqual([1, 3, 4, 2, 5]);
    expect(tree.map((r) => r.depth)).toEqual([0, 1, 2, 0, 1]);
    expect(tree[0].replies).toBe(1);

    const collapsed = buildThreadTree(letters, false, new Set([1]));
    expect(collapsed.map((r) => r.letter.id)).toEqual([1, 2, 5]);

    const flat = buildThreadTree(letters, true);
    expect(flat.map((r) => r.letter.id)).toEqual([1, 2, 3, 4, 5]);
    expect(flat.every((r) => r.depth === 0)).toBe(true);
  });

  it("task stream groups replies under their root and hides private letters from participant summaries", () => {
    const letters = [
      makeLetter(10, { sender: "Разработчик" }),
      makeLetter(11, { parent: 10, sender: "Агент · agy" }),
      makeLetter(12, { parent: 10, sender: "SecretChannel", private: true }),
      makeLetter(13, { sender: "Вы" }),
    ];

    const participants = threadParticipants(letters);
    expect(participants).toEqual(["Разработчик", "Агент · agy", "Вы"]);
    expect(participants).not.toContain("SecretChannel");

    const target = defaultReplyTarget(letters);
    expect(target?.id).toBe(12);

    const quoted = formatQuoteMarkdown("Агент · agy", "Первая строка\nВторая строка");
    expect(quoted).toContain("> **Агент · agy:**");
    expect(quoted).toContain("> Первая строка");
    expect(pluralMessages(1)).toBe("1 сообщение");
    expect(pluralMessages(3)).toBe("3 сообщения");
    expect(pluralMessages(5)).toBe("5 сообщений");
  });

  it("persists reply drafts per project across simulated reload and clears empty drafts", () => {
    const store = new Map<string, string>();
    const prevStorage = globalThis.sessionStorage;
    Object.defineProperty(globalThis, "sessionStorage", {
      configurable: true,
      value: {
        getItem: (k: string) => store.get(k) ?? null,
        setItem: (k: string, v: string) => {
          store.set(k, v);
        },
        removeItem: (k: string) => {
          store.delete(k);
        },
      },
    });

    try {
      saveReplyDrafts("proj-a", { "VRN-10": "Нужно проверить ADR-0014", "VRN-11": "   " });
      saveReplyDrafts("proj-b", { "VRN-10": "Другой проект" });

      expect(loadReplyDrafts("proj-a")).toEqual({ "VRN-10": "Нужно проверить ADR-0014" });
      expect(loadReplyDrafts("proj-b")).toEqual({ "VRN-10": "Другой проект" });

      saveReplyDrafts("proj-a", { "VRN-10": "   " });
      expect(loadReplyDrafts("proj-a")).toEqual({});
      expect(loadReplyDrafts("proj-b")).toEqual({ "VRN-10": "Другой проект" });
    } finally {
      Object.defineProperty(globalThis, "sessionStorage", {
        configurable: true,
        value: prevStorage,
      });
    }
  });
});
