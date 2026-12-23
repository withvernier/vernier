import { describe, expect, it } from "bun:test";
import { JSDOM } from "jsdom";
import React from "react";
import { createRoot } from "react-dom/client";
import { parseStreamJsonLogEntry } from "@/features/coordinator/coordinator-log-parser";
import { EntityConversation } from "@/features/desk/sheets/entity-conversation";
import type { StreamEntity } from "@/lib/stream-items";
import { overrideGlobals } from "./with-window";

const noop = () => {};

function hasLoneSurrogate(value: string): boolean {
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i);
    if (code >= 0xd800 && code <= 0xdbff) {
      const next = i + 1 < value.length ? value.charCodeAt(i + 1) : 0;
      if (next < 0xdc00 || next > 0xdfff) return true;
      i += 1;
    } else if (code >= 0xdc00 && code <= 0xdfff) {
      return true;
    }
  }
  return false;
}

function makeEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return {
    id: "A2-1",
    code: "A2-1",
    number: 1,
    title: "Parent task",
    kind: "review",
    level: "L2",
    risk: "low",
    riskReason: "",
    origin: "internal",
    isPending: true,
    state: "review",
    unread: false,
    time: "12:00",
    author: "Agent",
    summary: "",
    branch: "feat/a2-1",
    parentTaskId: null,
    paths: [],
    unblocks: [],
    openspecFiles: [],
    parts: [],
    runs: [],
    inputChecks: [],
    history: [],
    letters: [],
    timeline: [],
    markdownBody: "",
    hasConversation: true,
    hasDiff: false,
    ...overrides,
  };
}

async function renderConversation(
  unblocks: string[],
  onOpenRelatedTask: (code: string) => void,
  verify: (container: HTMLElement) => Promise<void> | void,
): Promise<void> {
  const dom = new JSDOM(
    "<!doctype html><html><body><div id='root'></div></body></html>",
  );
  const restore = overrideGlobals({
    window: dom.window,
    document: dom.window.document,
    HTMLElement: dom.window.HTMLElement,
    MouseEvent: dom.window.MouseEvent,
    IS_REACT_ACT_ENVIRONMENT: true,
  });

  try {
    const container = dom.window.document.getElementById("root")!;
    const root = createRoot(container);
    await React.act(async () => {
      root.render(
        React.createElement(EntityConversation, {
          entity: makeEntity({ unblocks }),
          isMutating: false,
          remarks: [],
          replyTargetId: null,
          onOpenRelatedTask,
          onSelectReplyTarget: noop,
          onQuoteToReply: noop,
          onUpdateRemark: noop,
          onDeleteRemark: noop,
          onAnswerQuestion: noop,
          onDecideCritical: noop,
          onOpenReturnDialog: noop,
          progress: null,
          handleVerifyMessage: noop,
          handleUseMessageInPlan: noop,
          handleDisputeMessage: noop,
          parentEntity: undefined,
          childEntities: [],
        }),
      );
    });

    await verify(container);

    await React.act(async () => {
      root.unmount();
    });
  } finally {
    restore();
    dom.window.close();
  }
}

describe("challenge-r7 UI follow-ups", () => {
  it("enables custom-prefix unblock buttons in ConversationUnblocks and opens the leading task code", async () => {
    const opened: string[] = [];

    await renderConversation(
      ["A2-42 · Поиск", "APP-101 · API", "just a note"],
      (code) => opened.push(code),
      async (container) => {
        const buttons = Array.from(
          container.querySelectorAll<HTMLButtonElement>("button"),
        );
        expect(buttons).toHaveLength(3);

        expect(buttons[0].disabled).toBe(false);
        expect(buttons[0].textContent).toContain("A2-42");
        expect(buttons[0].textContent).toContain("Поиск");

        expect(buttons[1].disabled).toBe(false);
        expect(buttons[1].textContent).toContain("APP-101");
        expect(buttons[1].textContent).toContain("API");

        expect(buttons[2].disabled).toBe(true);

        await React.act(async () => {
          buttons[0].click();
          buttons[1].click();
          buttons[2].click();
        });
      },
    );

    expect(opened).toEqual(["A2-42", "APP-101"]);
  });

  it("opens leading custom-prefix key A2-42 instead of embedded VRN-16 in unblock title", async () => {
    const opened: string[] = [];

    await renderConversation(
      ["A2-42 · Port VRN-16"],
      (code) => opened.push(code),
      async (container) => {
        const button = container.querySelector<HTMLButtonElement>("button");
        expect(button).not.toBeNull();
        expect(button?.disabled).toBe(false);
        expect(button?.textContent).toContain("A2-42");
        expect(button?.textContent).toContain("Port VRN-16");

        await React.act(async () => {
          button?.click();
        });
      },
    );

    expect(opened).toEqual(["A2-42"]);
    expect(opened).not.toContain("VRN-16");
  });

  it("truncates init.conversation_id on Unicode grapheme boundaries without splitting surrogate pairs", () => {
    const counterexample = parseStreamJsonLogEntry(
      JSON.stringify({
        event: "init",
        init: { conversation_id: "🚀🚀a𠮷𠮷🚀🚀a" },
      }),
    );
    expect(counterexample).toEqual({
      isStreamJson: true,
      provider: "agy",
      badge: "Старт",
      summary: "🚀🚀a𠮷𠮷🚀🚀a",
      tone: "muted",
    });
    expect(hasLoneSurrogate(counterexample?.summary ?? "")).toBe(false);

    const cases = [
      {
        input: "🚀🚀a𠮷𠮷🚀🚀a",
        expected: "🚀🚀a𠮷𠮷🚀🚀a",
      },
      {
        input: `${"a".repeat(11)}🚀tail`,
        expected: `${"a".repeat(11)}🚀`,
      },
      {
        input: `${"a".repeat(11)}👨‍👩‍👧‍👦tail`,
        expected: `${"a".repeat(11)}👨‍👩‍👧‍👦`,
      },
      {
        input: "🚀".repeat(15),
        expected: "🚀".repeat(12),
      },
      {
        input: "1234567890abcdef",
        expected: "1234567890ab",
      },
    ];

    for (const { input, expected } of cases) {
      const entry = parseStreamJsonLogEntry(
        JSON.stringify({
          event: "init",
          init: { model: "gemini-2.5-pro", conversation_id: input },
        }),
      );
      expect(entry).not.toBeNull();
      expect(entry?.summary).toBe(`gemini-2.5-pro · ${expected}`);
      expect(hasLoneSurrogate(entry?.summary ?? "")).toBe(false);
    }
  });
});
