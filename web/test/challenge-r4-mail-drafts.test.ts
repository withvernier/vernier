import { describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot, type Root } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { MarkdownProse } from "@/components/ui/markdown";
import { replyDraftScopeKey, useDeskDrafts } from "@/features/desk/sliding/use-desk-drafts";
import { useDeskThread } from "@/features/desk/sliding/use-desk-thread";
import { StickyReplyComposer, submitReplyDraft, ThreadStream } from "@/features/inbox/thread-stream";
import { loadReplyDrafts } from "@/lib/ergonomics";
import { ensureLocaleLoaded, getLocale, setLocale } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import {
  avatarInitial,
  defaultReplyTarget,
  formatQuoteMarkdown,
  pluralMessages,
  registerCurrentActorSenderResolver,
  type DeskThreadLetter,
} from "@/lib/thread-tree";

function makeLetter(id: number, overrides: Partial<DeskThreadLetter> = {}): DeskThreadLetter {
  return {
    id,
    parent: null,
    sender: "Алла",
    title: `Письмо #${id}`,
    body: `Текст #${id}`,
    createdAt: `2026-12-23T10:00:0${id % 10}Z`,
    timeLabel: "10:00",
    status: "open",
    ...overrides,
  };
}

function makeEntity(code: string, letters: DeskThreadLetter[]): StreamEntity {
  return {
    id: `entity:${code}`,
    code,
    title: `Задача ${code}`,
    kind: "work",
    level: "L2",
    risk: "low",
    state: "in_progress",
    origin: "internal",
    isPending: false,
    hasDiff: false,
    branch: "main",
    parts: [],
    runs: [],
    unblocks: [],
    openspecFiles: [],
    letters,
    history: [],
    systemArea: "ui-desk",
  } as unknown as StreamEntity;
}

function setTemporaryGlobal(name: string, value: unknown) {
  const descriptor = Object.getOwnPropertyDescriptor(globalThis, name);
  Object.defineProperty(globalThis, name, { value, writable: true, configurable: true });
  return () => {
    if (descriptor) Object.defineProperty(globalThis, name, descriptor);
    else Reflect.deleteProperty(globalThis, name);
  };
}

async function withMountedDom(
  run: (ctx: {
    dom: JSDOM;
    container: HTMLElement;
    render: (el: React.ReactElement) => Promise<void>;
    queryClient: QueryClient;
  }) => Promise<void>,
) {
  const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>", {
    url: "http://localhost/",
  });
  const storage = new Map<string, string>();
  const restores = [
    setTemporaryGlobal("IS_REACT_ACT_ENVIRONMENT", true),
    setTemporaryGlobal("window", dom.window),
    setTemporaryGlobal("document", dom.window.document),
    setTemporaryGlobal("navigator", dom.window.navigator),
    setTemporaryGlobal("HTMLElement", dom.window.HTMLElement),
    setTemporaryGlobal("HTMLTextAreaElement", dom.window.HTMLTextAreaElement),
    setTemporaryGlobal("Event", dom.window.Event),
    setTemporaryGlobal("CustomEvent", dom.window.CustomEvent),
    setTemporaryGlobal("sessionStorage", {
      getItem: (k: string) => storage.get(k) ?? null,
      setItem: (k: string, v: string) => storage.set(k, v),
      removeItem: (k: string) => storage.delete(k),
      clear: () => storage.clear(),
    }),
    setTemporaryGlobal("requestAnimationFrame", (cb: FrameRequestCallback) => (cb(0), 1)),
  ];
  const container = dom.window.document.getElementById("root")!;
  const root: Root = createRoot(container);
  const queryClient = new QueryClient();
  const render = async (el: React.ReactElement) => {
    await React.act(async () => {
      root.render(React.createElement(QueryClientProvider, { client: queryClient }, el));
    });
  };
  try {
    await run({ dom, container, render, queryClient });
  } finally {
    await React.act(async () => {
      root.unmount();
    });
    queryClient.clear();
    restores.reverse().forEach((fn) => fn());
    dom.window.close();
  }
}

const stripTags = (html: string) => html.replace(/<[^>]+>/g, " ").replace(/\s+/g, " ").trim();

function isWellFormedText(text: string): boolean {
  for (let i = 0; i < text.length; i += 1) {
    const code = text.charCodeAt(i);
    if (code >= 0xd800 && code <= 0xdbff) {
      const next = text.charCodeAt(i + 1);
      if (next >= 0xdc00 && next <= 0xdfff) {
        i += 1;
        continue;
      }
      return false;
    }
    if (code >= 0xdc00 && code <= 0xdfff) return false;
  }
  return true;
}

describe("challenge-r4 mail drafts and thread quotes (C9, C10, C6, C4, C12, C13)", () => {
  describe("C9: preserve reply draft on send failure and protect newer edits", () => {
    it("keeps draft on async rejection, false return, sync throw, and unconfirmed void", async () => {
      for (const mode of ["reject", "false", "throw", "void", "async-void"] as const) {
        let draft = "Комментарий";
        const sent: Array<[string, number | undefined]> = [];
        const outcome = await submitReplyDraft({
          draft,
          targetLetterId: 5,
          onDraftChange: (next) => {
            draft = typeof next === "function" ? next(draft) : next;
          },
          onSendReply: (text, targetId) => {
            sent.push([text, targetId]);
            if (mode === "reject") return Promise.reject(new Error("409 conflict"));
            if (mode === "false") return Promise.resolve(false);
            if (mode === "throw") throw new Error("sync failure");
            if (mode === "async-void") return Promise.resolve();
            return undefined;
          },
        });
        expect(outcome).toBe(false);
        expect(sent).toEqual([["Комментарий", 5]]);
        expect(draft).toBe("Комментарий");
      }
    });

    it("clears untouched draft only after confirmed async success and preserves edits made in flight", async () => {
      let untouched = "Комментарий";
      let resolveFirst!: (ok: boolean) => void;
      const first = submitReplyDraft({
        draft: untouched,
        targetLetterId: 5,
        onDraftChange: (n) => {
          untouched = typeof n === "function" ? n(untouched) : n;
        },
        onSendReply: () => new Promise<boolean>((r) => (resolveFirst = r)),
      });
      expect(untouched).toBe("Комментарий");
      resolveFirst(true);
      expect(await first).toBe(true);
      expect(untouched).toBe("");

      let edited = "Комментарий";
      let resolveSecond!: (ok: boolean) => void;
      const second = submitReplyDraft({
        draft: edited,
        targetLetterId: 5,
        onDraftChange: (n) => {
          edited = typeof n === "function" ? n(edited) : n;
        },
        onSendReply: () => new Promise<boolean>((r) => (resolveSecond = r)),
      });
      edited = "Комментарий + свежее уточнение";
      resolveSecond(true);
      expect(await second).toBe(true);
      expect(edited).toBe("Комментарий + свежее уточнение");
    });

    it("preserves draft in mounted StickyReplyComposer on error and reconciles in useDeskDrafts", async () => {
      await withMountedDom(async ({ dom, container, render }) => {
        const letters = [makeLetter(1, { sender: "Алла" })];
        let failNext = true;
        let resolveDelayed: ((ok: boolean) => void) | null = null;
        let latestDraft = "Исходный ответ";
        let updateDraft!: React.Dispatch<React.SetStateAction<string>>;

        function Harness() {
          const [draft, setDraft] = React.useState(latestDraft);
          latestDraft = draft;
          updateDraft = setDraft;
          return React.createElement(StickyReplyComposer, {
            taskCode: "VRN-1002",
            topicTitle: "Обсуждение",
            letters,
            replyTargetId: 1,
            onSelectReplyTarget: () => {},
            draft,
            onDraftChange: setDraft,
            onSendReply: () =>
              failNext
                ? Promise.reject(new Error("network down"))
                : new Promise<boolean>((r) => (resolveDelayed = r)),
          });
        }

        await render(React.createElement(Harness));
        const form = container.querySelector("form")!;
        await React.act(async () => {
          form.dispatchEvent(new dom.window.Event("submit", { bubbles: true, cancelable: true }));
          await Promise.resolve();
        });
        expect(latestDraft).toBe("Исходный ответ");

        failNext = false;
        await React.act(async () => {
          form.dispatchEvent(new dom.window.Event("submit", { bubbles: true, cancelable: true }));
        });
        await React.act(async () => updateDraft("Исходный ответ (обновлён)"));
        expect(container.querySelector("textarea")!.value).toBe("Исходный ответ (обновлён)");

        await React.act(async () => {
          resolveDelayed?.(true);
          await Promise.resolve();
        });
        expect(latestDraft).toBe("Исходный ответ (обновлён)");
      });

      await withMountedDom(async ({ render }) => {
        let captured!: ReturnType<typeof useDeskDrafts>;
        const DraftsHarness = ({ entities }: { entities: StreamEntity[] }) => {
          captured = useDeskDrafts({ projectKey: "p-c9", entities });
          return null;
        };

        await render(React.createElement(DraftsHarness, { entities: [makeEntity("VRN-1", [makeLetter(1, { body: "Начало" })])] }));
        await React.act(async () => captured.setReplyDrafts({ "VRN-1": "Мой ответ" }));

        // Conflict sync adds someone else's letter -> draft must remain intact.
        await render(
          React.createElement(DraftsHarness, {
            entities: [makeEntity("VRN-1", [makeLetter(1, { body: "Начало" }), makeLetter(2, { body: "Чужой комментарий" })])],
          }),
        );
        expect(captured.replyDrafts["VRN-1"]).toBe("Мой ответ");

        // Confirmed new letter with matching body -> clears saved draft.
        await render(
          React.createElement(DraftsHarness, {
            entities: [
              makeEntity("VRN-1", [
                makeLetter(1, { body: "Начало" }),
                makeLetter(2, { body: "Чужой комментарий" }),
                makeLetter(3, { body: "Мой ответ", sender: "Вы" }),
              ]),
            ],
          }),
        );
        expect(captured.replyDrafts["VRN-1"]).toBe("");
        expect(loadReplyDrafts("desk-p-c9")).toEqual({});
      });
    });
  });

  describe("C10: scope replyTargetId per task/sheet and never silently replace missing target", () => {
    it("restores task A reply target #1 after A -> B (#3) -> A and isolates clearing", async () => {
      expect(replyDraftScopeKey("entity:VRN-1")).toBe("VRN-1");
      expect(replyDraftScopeKey("spec:VRN-1")).toBe("VRN-1");
      expect(replyDraftScopeKey("A")).toBe("A");
      expect(replyDraftScopeKey(null)).toBeNull();

      await withMountedDom(async ({ render }) => {
        const entityA = makeEntity("A", [makeLetter(1, { sender: "Алла" }), makeLetter(2, { sender: "Олег" })]);
        const entityB = makeEntity("B", [makeLetter(3, { sender: "Иван" })]);
        const sheets = [
          { id: "entity:A", kind: "entity" as const, code: "A" },
          { id: "entity:B", kind: "entity" as const, code: "B" },
        ];
        let draftsState!: ReturnType<typeof useDeskDrafts>;
        let threadState!: ReturnType<typeof useDeskThread>;

        function DeskHarness() {
          draftsState = useDeskDrafts({ projectKey: "p-c10", entities: [entityA, entityB] });
          threadState = useDeskThread({
            projectKey: "p-c10",
            isMutating: false,
            entities: [entityA, entityB],
            sheets,
            focusedSheetId: "entity:A",
            onStackEntitySheet: () => {},
            onStackDiffSheet: () => {},
            onStackSpecSheet: () => {},
            onStackDocSheet: () => {},
            onDecide: () => {},
            queryClient: draftsState.queryClient,
            setComposerSheetId: draftsState.setComposerSheetId,
            setRemarksSheetId: draftsState.setRemarksSheetId,
            setApproveConfirmTarget: draftsState.setApproveConfirmTarget,
            setReplyTargetId: draftsState.setReplyTargetId,
            setReplyDrafts: draftsState.setReplyDrafts,
            setRemarksByCode: draftsState.setRemarksByCode,
            remarksByCode: draftsState.remarksByCode,
            isCleanupWorktree: draftsState.isCleanupWorktree,
            composerRef: { current: null },
          });
          return null;
        }

        await render(React.createElement(DeskHarness));

        await React.act(async () => {
          draftsState.setReplyTargetId(1);
          threadState.openComposerFor("entity:A", 1);
          threadState.setReplyTextFor("A", "Ответ для письма #1");
        });
        expect(draftsState.replyTargetId).toBe(1);

        await React.act(async () => {
          draftsState.setReplyTargetId(3);
          threadState.openComposerFor("entity:B", 3);
          threadState.setReplyTextFor("B", "Ответ для письма #3");
        });
        expect(draftsState.replyTargetId).toBe(3);

        await React.act(async () => threadState.openComposerFor("entity:A"));
        expect(draftsState.replyTargetId).toBe(1);
        expect(draftsState.replyDrafts["A"]).toBe("Ответ для письма #1");

        await React.act(async () => draftsState.setReplyTargetId(null));
        expect(draftsState.replyTargetId).toBeNull();

        await React.act(async () => threadState.openComposerFor("entity:B"));
        expect(draftsState.replyTargetId).toBe(3);
      });
    });

    it("does not silently fall back to another letter when replyTargetId is missing", async () => {
      const letters = [makeLetter(1, { sender: "Алла" }), makeLetter(2, { sender: "Олег" })];
      const markup = renderToStaticMarkup(
        React.createElement(StickyReplyComposer, {
          taskCode: "VRN-1",
          topicTitle: "Тред",
          letters,
          replyTargetId: 99,
          onSelectReplyTarget: () => {},
          draft: "Ответ на исчезнувшее письмо",
          onDraftChange: () => {},
          onSendReply: () => true,
        }),
      );
      expect(markup).toContain('data-missing-reply-target="99"');
      expect(markup).not.toContain("Олег");
      expect(markup).toContain("disabled");

      const streamHtml = renderToStaticMarkup(
        React.createElement(ThreadStream, {
          taskCode: "VRN-1",
          letters,
          replyTargetId: 99,
          onSelectReplyTarget: () => {},
          onQuoteLetter: () => {},
        }),
      );
      expect(streamHtml).not.toContain("ring-l1-border/50");

      await withMountedDom(async ({ dom, container, render }) => {
        const calls: Array<[string, number | undefined]> = [];
        await render(
          React.createElement(StickyReplyComposer, {
            taskCode: "VRN-1",
            topicTitle: "Тред",
            letters,
            replyTargetId: 99,
            onSelectReplyTarget: () => {},
            draft: "Не должно уйти под #2",
            onDraftChange: () => {},
            onSendReply: (text, targetId) => (calls.push([text, targetId]), true),
          }),
        );
        await React.act(async () => {
          container.querySelector("form")!.dispatchEvent(
            new dom.window.Event("submit", { bubbles: true, cancelable: true }),
          );
        });
        expect(calls).toEqual([]);
      });
    });
  });

  describe("C6: localize message counter in discussion header", () => {
    it("formats English and Russian plurals accurately and updates ThreadStream header", async () => {
      const prevLocale = getLocale();
      try {
        await ensureLocaleLoaded("en");
        setLocale("en", { persist: false, notifyBridge: false });
        expect(pluralMessages(0)).toBe("0 messages");
        expect(pluralMessages(1)).toBe("1 message");
        expect(pluralMessages(2)).toBe("2 messages");
        expect(pluralMessages(11)).toBe("11 messages");
        expect(pluralMessages(22)).toBe("22 messages");

        const letters = [makeLetter(1), makeLetter(2)];
        const enHeaderHtml = renderToStaticMarkup(
          React.createElement(ThreadStream, {
            taskCode: "VRN-10",
            letters,
            replyTargetId: null,
            onSelectReplyTarget: () => {},
            onQuoteLetter: () => {},
          }),
        );
        expect(enHeaderHtml).toContain("Chronological");
        expect(enHeaderHtml).toContain("2 messages");
        expect(enHeaderHtml).not.toContain("2 сообщения");

        const enSingleHtml = renderToStaticMarkup(
          React.createElement(ThreadStream, {
            taskCode: "VRN-10",
            letters: [makeLetter(1)],
            replyTargetId: null,
            onSelectReplyTarget: () => {},
            onQuoteLetter: () => {},
          }),
        );
        expect(enSingleHtml).toContain("1 message");
        expect(enSingleHtml).not.toContain("1 messages");

        await ensureLocaleLoaded("ru");
        setLocale("ru", { persist: false, notifyBridge: false });
        expect(pluralMessages(0)).toBe("0 сообщений");
        expect(pluralMessages(1)).toBe("1 сообщение");
        expect(pluralMessages(2)).toBe("2 сообщения");
        expect(pluralMessages(5)).toBe("5 сообщений");
        expect(pluralMessages(11)).toBe("11 сообщений");
        expect(pluralMessages(21)).toBe("21 сообщение");
        expect(pluralMessages(22)).toBe("22 сообщения");

        const ruHeaderHtml = renderToStaticMarkup(
          React.createElement(ThreadStream, {
            taskCode: "VRN-10",
            letters,
            replyTargetId: null,
            onSelectReplyTarget: () => {},
            onQuoteLetter: () => {},
          }),
        );
        expect(ruHeaderHtml).toContain("По времени");
        expect(ruHeaderHtml).toContain("2 сообщения");
      } finally {
        setLocale(prevLocale, { persist: false, notifyBridge: false });
      }
    });
  });

  describe("C4: extract full Unicode grapheme for avatarInitial", () => {
    it("returns well-formed full emoji or letter instead of lone UTF-16 surrogate", () => {
      const rocket = avatarInitial("🚀 Команда");
      expect(rocket).toBe("🚀");
      expect(isWellFormedText(rocket)).toBe(true);

      const zwj = avatarInitial("👨‍💻 Инженер");
      expect(zwj).toBe("👨‍💻");
      expect(isWellFormedText(zwj)).toBe(true);

      expect(avatarInitial("Юлия")).toBe("Ю");
      expect(avatarInitial("Агент · agy")).toBe("A");
      expect(avatarInitial("")).toBe("C");

      const loneSurrogate = avatarInitial("\ud83d обрыв");
      expect(loneSurrogate).toBe("C");
      expect(isWellFormedText(loneSurrogate)).toBe(true);
    });
  });

  describe("C12: escape Markdown syntax in quoted author name", () => {
    it("preserves literal brackets and link-like tokens while keeping body Markdown intact", () => {
      const withLinkSyntax = formatQuoteMarkdown(
        "Ира [QA](Team)",
        "См. **детали** и [документ](https://example.com)",
      );
      const plainAuthor = formatQuoteMarkdown("Ира QA", "Готово");
      const htmlLinkAuthor = renderToStaticMarkup(React.createElement(MarkdownProse, { content: withLinkSyntax }));
      const htmlPlainAuthor = renderToStaticMarkup(React.createElement(MarkdownProse, { content: plainAuthor }));

      expect(stripTags(htmlLinkAuthor)).toContain("Ира [QA](Team):");
      expect(htmlLinkAuthor).toContain("<strong>Ира [QA](Team):</strong>");
      expect(htmlLinkAuthor).not.toContain('href="Team"');
      expect(stripTags(htmlLinkAuthor)).not.toBe(stripTags(htmlPlainAuthor));
      expect(htmlLinkAuthor).toContain("<strong>детали</strong>");
      expect(htmlLinkAuthor).toContain('href="https://example.com"');

      const withOtherSyntax = formatQuoteMarkdown("Ира *Lead* _QA_ `bot`", "Ок");
      const htmlOther = renderToStaticMarkup(React.createElement(MarkdownProse, { content: withOtherSyntax }));
      expect(stripTags(htmlOther)).toContain("Ира *Lead* _QA_ `bot`:");
    });
  });

  describe("C13: separate quote author from leading horizontal rule / Setext underline", () => {
    it("keeps thematicBreak (<hr>) and never turns author line into heading (<h2>/<h1>)", () => {
      for (const body of ["---\nНовая версия", "Раздел\n\n---\nНовая версия"]) {
        const html = renderToStaticMarkup(
          React.createElement(MarkdownProse, { content: formatQuoteMarkdown("Ира", body) }),
        );
        expect(html).toContain("<hr");
        expect(html).not.toContain("<h2");
        expect(html).toContain("<strong>Ира:</strong>");
        expect(stripTags(html)).toContain("Новая версия");
      }

      const eqHtml = renderToStaticMarkup(
        React.createElement(MarkdownProse, { content: formatQuoteMarkdown("Ира", "===\nНовая версия") }),
      );
      expect(eqHtml).not.toContain("<h1");
      expect(eqHtml).toContain("<strong>Ира:</strong>");
    });
  });

  describe("C3 support: defaultReplyTarget skips active user's display name", () => {
    it("skips messages from explicit or registered currentSender while preserving fallback", () => {
      const letters = [makeLetter(1, { sender: "Алла" }), makeLetter(2, { sender: "Ирина", parent: 1 })];
      expect(defaultReplyTarget(letters, "Ирина")?.id).toBe(1);

      registerCurrentActorSenderResolver(() => "Ирина");
      try {
        expect(defaultReplyTarget(letters)?.id).toBe(1);
        expect(defaultReplyTarget([makeLetter(2, { sender: "Ирина" })])?.id).toBe(2);
      } finally {
        registerCurrentActorSenderResolver(null);
      }
    });
  });
});
