import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot, type Root } from "react-dom/client";
import {
  resetCapabilitiesAndUserForTests,
  setCurrentUserSnapshot,
} from "@/api/desk/capabilities";
import { useDeskControls } from "@/features/desk/sliding/use-desk-controls";
import { useDeskDrafts } from "@/features/desk/sliding/use-desk-drafts";
import { submitReplyDraft } from "@/features/inbox/thread-stream";
import { loadReplyDrafts, saveReplyDrafts } from "@/lib/ergonomics";
import type { StreamEntity } from "@/lib/stream-items";
import type { DeskThreadLetter } from "@/lib/thread-tree";

afterEach(() => {
  resetCapabilitiesAndUserForTests();
});

function makeLetter(
  id: number,
  overrides: Partial<DeskThreadLetter> = {},
): DeskThreadLetter {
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

function makeEntity(
  code: string,
  letters: DeskThreadLetter[],
  extra: Partial<StreamEntity> = {},
): StreamEntity {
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
    ...extra,
  } as unknown as StreamEntity;
}

function setTemporaryGlobal(name: string, value: unknown) {
  const descriptor = Object.getOwnPropertyDescriptor(globalThis, name);
  Object.defineProperty(globalThis, name, {
    value,
    writable: true,
    configurable: true,
  });
  return () => {
    if (descriptor) Object.defineProperty(globalThis, name, descriptor);
    else Reflect.deleteProperty(globalThis, name);
  };
}

async function withMountedDom(
  run: (ctx: {
    render: (el: React.ReactElement) => Promise<void>;
  }) => Promise<void>,
) {
  const dom = new JSDOM(
    "<!doctype html><html><body><div id='root'></div></body></html>",
    { url: "http://localhost/" },
  );
  const sessionMap = new Map<string, string>();
  const localMap = new Map<string, string>();
  const makeStorage = (map: Map<string, string>) => ({
    getItem: (k: string) => map.get(k) ?? null,
    setItem: (k: string, v: string) => map.set(k, v),
    removeItem: (k: string) => map.delete(k),
    clear: () => map.clear(),
  });
  const restores = [
    setTemporaryGlobal("IS_REACT_ACT_ENVIRONMENT", true),
    setTemporaryGlobal("window", dom.window),
    setTemporaryGlobal("document", dom.window.document),
    setTemporaryGlobal("navigator", dom.window.navigator),
    setTemporaryGlobal("HTMLElement", dom.window.HTMLElement),
    setTemporaryGlobal("Event", dom.window.Event),
    setTemporaryGlobal("CustomEvent", dom.window.CustomEvent),
    setTemporaryGlobal("sessionStorage", makeStorage(sessionMap)),
    setTemporaryGlobal("localStorage", makeStorage(localMap)),
  ];
  const container = dom.window.document.getElementById("root")!;
  const root: Root = createRoot(container);
  const queryClient = new QueryClient();
  const render = async (el: React.ReactElement) => {
    await React.act(async () => {
      root.render(
        React.createElement(QueryClientProvider, { client: queryClient }, el),
      );
    });
  };
  try {
    await run({ render });
  } finally {
    await React.act(async () => {
      root.unmount();
    });
    queryClient.clear();
    restores.reverse().forEach((fn) => fn());
    dom.window.close();
  }
}

describe("challenge-r5: incoming replies never clear unsent drafts and controls propagate send outcome", () => {
  it("preserves unsent draft and replyTarget when another author sends the exact same text", async () => {
    await withMountedDom(async ({ render }) => {
      const projectKey = "p-r5-incoming";
      saveReplyDrafts(`desk-${projectKey}`, { A: "Согласен" });

      let captured!: ReturnType<typeof useDeskDrafts>;
      const Harness = ({ entities }: { entities: StreamEntity[] }) => {
        captured = useDeskDrafts({ projectKey, entities });
        return null;
      };

      const initialLetter = makeLetter(1, { sender: "Алла", body: "Вопрос" });
      await render(
        React.createElement(Harness, {
          entities: [makeEntity("A", [initialLetter]), makeEntity("B", [])],
        }),
      );

      await React.act(async () => {
        captured.setComposerSheetId("entity:A");
        captured.setReplyTargetId(1);
      });
      expect(captured.replyDrafts.A).toBe("Согласен");
      expect(captured.replyTargetId).toBe(1);

      // Incoming messages from other authors (or imported/non-human) with identical text must not clear draft or target.
      const incomingCases: DeskThreadLetter[] = [
        makeLetter(2, { sender: "Борис", body: "Согласен", parent: 1 }),
        makeLetter(3, { sender: "Автор", body: "Согласен", parent: 1 }),
        makeLetter(4, {
          sender: "Агент · agy",
          senderKind: "agent",
          body: "Согласен",
          parent: 1,
        }),
        makeLetter(5, {
          sender: "Вы",
          imported: true,
          body: "Согласен",
          parent: 1,
        }),
      ];

      const letters = [initialLetter];
      for (const incoming of incomingCases) {
        letters.push(incoming);
        await render(
          React.createElement(Harness, {
            entities: [makeEntity("A", [...letters]), makeEntity("B", [])],
          }),
        );
        expect(captured.replyDrafts.A).toBe("Согласен");
        expect(loadReplyDrafts(`desk-${projectKey}`)).toEqual({ A: "Согласен" });
        expect(captured.replyTargetId).toBe(1);
        expect(captured.replyTargetsByCode.A).toBe(1);
      }

      // Same text in a different task B also leaves A untouched.
      await render(
        React.createElement(Harness, {
          entities: [
            makeEntity("A", [...letters]),
            makeEntity("B", [makeLetter(6, { sender: "Вы", body: "Согласен" })]),
          ],
        }),
      );
      expect(captured.replyDrafts.A).toBe("Согласен");
      expect(captured.replyTargetId).toBe(1);
    });
  });

  it("clears unchanged draft only on confirmed own reply and preserves newer edits", async () => {
    await withMountedDom(async ({ render }) => {
      setCurrentUserSnapshot({
        authenticated: true,
        actor_id: "user-irina",
        display_name: "Ирина",
      });
      const projectKey = "p-r5-own";
      saveReplyDrafts(`desk-${projectKey}`, { A: "Согласен" });

      let captured!: ReturnType<typeof useDeskDrafts>;
      const Harness = ({ entities }: { entities: StreamEntity[] }) => {
        captured = useDeskDrafts({ projectKey, entities });
        return null;
      };

      const first = makeLetter(1, { sender: "Алла", body: "Вопрос" });
      await render(
        React.createElement(Harness, {
          entities: [makeEntity("A", [first])],
        }),
      );
      await React.act(async () => {
        captured.setComposerSheetId("entity:A");
        captured.setReplyTargetId(1);
      });

      // Another author sends "Согласен" -> draft and target stay intact.
      const boris = makeLetter(2, { sender: "Борис", body: "Согласен", parent: 1 });
      await render(
        React.createElement(Harness, {
          entities: [makeEntity("A", [first, boris])],
        }),
      );
      expect(captured.replyDrafts.A).toBe("Согласен");
      expect(captured.replyTargetId).toBe(1);

      // User edits draft before own earlier reply arrives -> newer edit must stay intact.
      await React.act(async () => {
        captured.setReplyDrafts({ A: "Согласен, дополню детали" });
        saveReplyDrafts(`desk-${projectKey}`, { A: "Согласен, дополню детали" });
      });
      const ownEarlier = makeLetter(3, {
        sender: "Ирина",
        senderKind: "human",
        body: "Согласен",
        parent: 1,
      });
      await render(
        React.createElement(Harness, {
          entities: [makeEntity("A", [first, boris, ownEarlier])],
        }),
      );
      expect(captured.replyDrafts.A).toBe("Согласен, дополню детали");
      expect(captured.replyTargetId).toBe(1);

      // Confirmed own reply matching current draft clears draft, storage, and reply target.
      const ownCurrent = makeLetter(4, {
        sender: "Ирина",
        senderKind: "human",
        body: "Согласен, дополню детали",
        parent: 1,
      });
      await render(
        React.createElement(Harness, {
          entities: [makeEntity("A", [first, boris, ownEarlier, ownCurrent])],
        }),
      );
      expect(captured.replyDrafts.A).toBe("");
      expect(loadReplyDrafts(`desk-${projectKey}`)).toEqual({});
      expect(captured.replyTargetId).toBeNull();
    });
  });

  it("propagates deferred send outcome in useDeskControls and closes composer only on confirmed success", async () => {
    for (const route of ["inboxItem", "taskItem"] as const) {
      for (const mode of ["resolve-true", "resolve-false", "reject"] as const) {
        await withMountedDom(async ({ render }) => {
          let activeSheet: string | null = "entity:A";
          let calls = 0;
          let settle!: (ok: boolean) => void;
          let rejectSend!: (err: Error) => void;
          const pendingPromise = new Promise<boolean>((resolve, reject) => {
            settle = resolve;
            rejectSend = reject;
          });
          const mockSend = () => {
            calls += 1;
            return pendingPromise;
          };

          const entity = makeEntity("A", [makeLetter(1)], {
            [route]: { id: route === "inboxItem" ? "in-1" : "ta", task: "VRN-1", code: "A", title: "Задача A", letters: [] },
          } as Partial<StreamEntity>);

          let controls!: ReturnType<typeof useDeskControls>;
          function ControlsHarness() {
            controls = useDeskControls({
              entities: [entity],
              sheets: [{ id: "entity:A", kind: "entity", code: "A" }],
              overlayMode: null,
              onFocusSheet: () => {},
              onExposeChange: () => {},
              onOpenEntitySheet: () => {},
              onStackDiffSheet: () => {},
              onStackSpecSheet: () => {},
              onCloseSheet: () => {},
              onDecide: () => {},
              onReplyInbox: mockSend,
              onReplyTask: mockSend,
              onCloseTask: () => {},
              onBulkCloseTasks: () => {},
              setComposerSheetId: (next) => {
                activeSheet = typeof next === "function" ? next(activeSheet) : next;
              },
              remarksByCode: {},
              setRemarksByCode: () => {},
              returnTargetCode: null,
              setReturnTargetCode: () => {},
              returnReason: "",
              setReturnReason: () => {},
              closeTargetCode: null,
              setCloseTargetCode: () => {},
              closeReason: "",
              setCloseReason: () => {},
              setDiffFocusByCode: () => {},
              unfoldSheet: () => {},
              focusedSheet: { id: "entity:A", kind: "entity", code: "A" },
              focusedEntity: entity,
              openComposerFor: () => {},
              requestApprove: () => {},
            });
            return null;
          }

          await render(React.createElement(ControlsHarness));

          let draft = "мой ответ";
          const pendingStates: boolean[] = [];
          const result = submitReplyDraft({
            draft,
            targetLetterId: 1,
            onSendReply: (text, targetId) =>
              controls.handleSendReplyFor(entity, text, targetId),
            onPendingChange: (p) => pendingStates.push(p),
            onDraftChange: (next) => {
              draft = typeof next === "function" ? next(draft) : next;
            },
          });

          // While in-flight: composer remains open, draft untouched, promise tracked.
          expect(result instanceof Promise).toBe(true);
          expect(calls).toBe(1);
          expect(activeSheet).toBe("entity:A");
          expect(draft).toBe("мой ответ");
          expect(pendingStates).toEqual([true]);

          if (mode === "resolve-true") settle(true);
          else if (mode === "resolve-false") settle(false);
          else rejectSend(new Error("409 conflict"));

          const recognized = await result;
          expect(pendingStates).toEqual([true, false]);

          if (mode === "resolve-true") {
            expect(recognized).toBe(true);
            expect(activeSheet).toBeNull();
            expect(draft).toBe("");
          } else {
            expect(recognized).toBe(false);
            expect(activeSheet).toBe("entity:A");
            expect(draft).toBe("мой ответ");
          }
        });
      }
    }
  });
});
