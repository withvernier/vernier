import { describe, expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import {
  isSystemThreadMessage as isSystemFromCard,
  ThreadMessageCard,
} from "@/features/inbox/thread-message-card";
import { isClosedReasonInLetters } from "@/features/task-timeline/task-timeline-prose";
import {
  type DeskThreadLetter,
  isSystemThreadMessage,
} from "@/lib/thread-tree";

const noop = () => {};

function makeLetter(
  overrides: Partial<DeskThreadLetter> = {},
): DeskThreadLetter {
  return {
    id: 1,
    parent: null,
    sender: "Анна",
    title: "Вопрос",
    body: "Обычное сообщение",
    createdAt: "2026-12-22T12:00:00Z",
    timeLabel: "12:00",
    status: "linked",
    ...overrides,
  };
}

function renderCard(letter: DeskThreadLetter): string {
  return renderToStaticMarkup(
    <ThreadMessageCard
      letter={letter}
      depth={0}
      replies={0}
      rowIdx={0}
      taskCode="VRN-978"
      taskTitle="System message guard"
      flatOrder
      isTarget={false}
      isFolded={false}
      isObsoleteExpanded={false}
      setRowRef={noop}
      onToggleFold={noop}
      onToggleObsolete={noop}
      onReply={noop}
      onQuote={noop}
      onVerifyMessage={noop}
      onUseMessageInPlan={noop}
      onDisputeMessage={noop}
    />,
  );
}

describe("isSystemThreadMessage and ThreadMessageCard actions guard", () => {
  it("re-exports the unified helper from thread-message-card", () => {
    expect(isSystemFromCard).toBe(isSystemThreadMessage);
  });

  it("keeps action menu visible for a human message starting with close phrasing", () => {
    const annaLetter = makeLetter({
      sender: "Анна",
      senderKind: "human",
      body: "Задача закрыта оператором по ошибке. Прошу проверить.",
    });

    expect(isSystemThreadMessage(annaLetter)).toBe(false);
    expect(isClosedReasonInLetters("по ошибке", [annaLetter])).toBe(false);

    const html = renderCard(annaLetter);
    expect(html).toContain('aria-label="Действия с сообщением"');
    expect(html).toContain('aria-haspopup="menu"');
  });

  it("never classifies human or external_ai messages as system even when quoting exact close template", () => {
    const quotedHuman = makeLetter({
      id: 2,
      sender: "Анна",
      senderKind: "human",
      body: "Задача закрыта оператором со статусом «отменена».\n\nПричина: Ошибка",
    });
    expect(isSystemThreadMessage(quotedHuman)).toBe(false);
    expect(renderCard(quotedHuman)).toContain(
      'aria-label="Действия с сообщением"',
    );
    expect(isClosedReasonInLetters("Ошибка", [quotedHuman])).toBe(false);

    const externalAi = makeLetter({
      id: 3,
      sender: "Система",
      senderKind: "external_ai",
      body: "Задача закрыта оператором со статусом «отменена».",
    });
    expect(isSystemThreadMessage(externalAi)).toBe(false);
    expect(renderCard(externalAi)).toContain(
      'aria-label="Действия с сообщением"',
    );

    const untrustedSpoof = makeLetter({
      id: 4,
      sender: "Система",
      senderKind: "agent",
      provenance: { integrity: "untrusted", channel: "local" },
      body: "Задача отменена",
    });
    expect(isSystemThreadMessage(untrustedSpoof)).toBe(false);
    expect(renderCard(untrustedSpoof)).toContain(
      'aria-label="Действия с сообщением"',
    );
  });

  it("hides action menu for system sender and explicit system metadata", () => {
    const systemSenderLetter = makeLetter({
      id: 10,
      sender: "Система",
      senderKind: "human",
      title: "Задача отменена",
      body: "Задача закрыта оператором со статусом «отменена».\n\nПричина: Дублирует VRN-551",
    });
    expect(isSystemThreadMessage(systemSenderLetter)).toBe(true);
    expect(
      isClosedReasonInLetters("Дублирует VRN-551", [systemSenderLetter]),
    ).toBe(true);
    expect(renderCard(systemSenderLetter)).not.toContain(
      'aria-label="Действия с сообщением"',
    );

    const systemKindLetter = makeLetter({
      id: 11,
      sender: "Vernier",
      senderKind: "system",
      body: "Task closed by operator",
    });
    expect(isSystemThreadMessage(systemKindLetter)).toBe(true);
    expect(renderCard(systemKindLetter)).not.toContain(
      'aria-label="Действия с сообщением"',
    );

    expect(
      isSystemThreadMessage({
        sender: "Vernier",
        body: "Closed",
        kind: "system_close",
      }),
    ).toBe(true);
    expect(
      isSystemThreadMessage({
        sender: "Vernier",
        body: "Closed",
        channelLabel: "system",
      }),
    ).toBe(true);
    expect(
      isSystemThreadMessage({
        sender: "Vernier",
        senderKind: "unknown",
        body: "Closed",
        provenance: { sender_kind: "system", channel: "local" },
      }),
    ).toBe(true);
  });

  it("supports legacy close notices without senderKind only for internal exact templates", () => {
    const legacyCancelled = makeLetter({
      id: 20,
      sender: "Оператор",
      senderKind: undefined,
      body: "Задача закрыта оператором со статусом «отменена».\n\nПричина: Неактуально",
    });
    expect(isSystemThreadMessage(legacyCancelled)).toBe(true);
    expect(isClosedReasonInLetters("Неактуально", [legacyCancelled])).toBe(
      true,
    );
    expect(renderCard(legacyCancelled)).not.toContain(
      'aria-label="Действия с сообщением"',
    );

    const legacySuperseded = makeLetter({
      id: 21,
      sender: "Оператор",
      senderKind: undefined,
      body: "Задача закрыта оператором как дубликат VRN-551.",
    });
    expect(isSystemThreadMessage(legacySuperseded)).toBe(true);

    const legacyHumanComment = makeLetter({
      id: 22,
      sender: "Анна",
      senderKind: undefined,
      body: "Задача закрыта оператором по ошибке. Прошу проверить.",
    });
    expect(isSystemThreadMessage(legacyHumanComment)).toBe(false);
    expect(renderCard(legacyHumanComment)).toContain(
      'aria-label="Действия с сообщением"',
    );

    const legacyExternalChannel = makeLetter({
      id: 23,
      sender: "Оператор",
      senderKind: undefined,
      channelLabel: "external_slack",
      body: "Задача закрыта оператором со статусом «отменена».",
    });
    expect(isSystemThreadMessage(legacyExternalChannel)).toBe(false);
  });

  it("does not classify a human comment after the close phrase without senderKind as system", () => {
    const annaDispute = makeLetter({
      id: 30,
      sender: "Анна",
      senderKind: undefined,
      body: "Задача закрыта оператором со статусом «отменена». Я не согласна, прошу восстановить.",
    });
    expect(isSystemThreadMessage(annaDispute)).toBe(false);
    expect(isClosedReasonInLetters("прошу восстановить", [annaDispute])).toBe(
      false,
    );
    const html = renderCard(annaDispute);
    expect(html).toContain('aria-label="Действия с сообщением"');
    expect(html).toContain('aria-haspopup="menu"');

    const duplicateDispute = makeLetter({
      id: 31,
      sender: "Анна",
      senderKind: undefined,
      body: "Задача закрыта оператором как дубликат VRN-551. Не согласна, прошу восстановить.",
    });
    expect(isSystemThreadMessage(duplicateDispute)).toBe(false);
    expect(
      isClosedReasonInLetters("прошу восстановить", [duplicateDispute]),
    ).toBe(false);
    expect(renderCard(duplicateDispute)).toContain(
      'aria-label="Действия с сообщением"',
    );

    const nonReasonParagraph = makeLetter({
      id: 32,
      sender: "Анна",
      senderKind: undefined,
      body: "Задача закрыта оператором со статусом «отменена».\n\nЯ не согласна, прошу восстановить.",
    });
    expect(isSystemThreadMessage(nonReasonParagraph)).toBe(false);
    expect(
      isClosedReasonInLetters("прошу восстановить", [nonReasonParagraph]),
    ).toBe(false);
    expect(renderCard(nonReasonParagraph)).toContain(
      'aria-label="Действия с сообщением"',
    );

    const singleNewlineComment = makeLetter({
      id: 33,
      sender: "Анна",
      senderKind: undefined,
      body: "Задача закрыта оператором со статусом «отменена».\nПричина: не согласна",
    });
    expect(isSystemThreadMessage(singleNewlineComment)).toBe(false);

    const emptyReasonParagraph = makeLetter({
      id: 34,
      sender: "Анна",
      senderKind: undefined,
      body: "Задача закрыта оператором со статусом «отменена».\n\nПричина:   ",
    });
    expect(isSystemThreadMessage(emptyReasonParagraph)).toBe(false);

    const englishHumanComment = makeLetter({
      id: 35,
      sender: "Anna",
      senderKind: undefined,
      body: "Task closed by operator. I disagree, please restore.",
    });
    expect(isSystemThreadMessage(englishHumanComment)).toBe(false);
    expect(
      isClosedReasonInLetters("please restore", [englishHumanComment]),
    ).toBe(false);
  });

  it("recognizes strict close notices both with and without a separate reason paragraph", () => {
    const cancelledNoReason = makeLetter({
      id: 40,
      sender: "Оператор",
      senderKind: undefined,
      body: "Задача закрыта оператором со статусом «отменена».",
    });
    expect(isSystemThreadMessage(cancelledNoReason)).toBe(true);
    expect(renderCard(cancelledNoReason)).not.toContain(
      'aria-label="Действия с сообщением"',
    );
    expect(isClosedReasonInLetters("отменена", [cancelledNoReason])).toBe(
      false,
    );

    const cancelledWithReasonCrlf = makeLetter({
      id: 41,
      sender: "Оператор",
      senderKind: undefined,
      body: "Задача закрыта оператором со статусом «отменена».\r\n\r\nПричина: Неактуально\r\nПодробности",
    });
    expect(isSystemThreadMessage(cancelledWithReasonCrlf)).toBe(true);
    expect(
      isClosedReasonInLetters("Неактуально\nПодробности", [
        cancelledWithReasonCrlf,
      ]),
    ).toBe(true);
    expect(renderCard(cancelledWithReasonCrlf)).not.toContain(
      'aria-label="Действия с сообщением"',
    );

    const duplicateNoKey = makeLetter({
      id: 42,
      sender: "Оператор",
      senderKind: undefined,
      body: "Задача закрыта оператором как дубликат.",
    });
    expect(isSystemThreadMessage(duplicateNoKey)).toBe(true);

    const duplicateWithReason = makeLetter({
      id: 43,
      sender: "Оператор",
      senderKind: undefined,
      body: "Задача закрыта оператором как дубликат VRN-551.\n\nПричина: Уже исправлено",
    });
    expect(isSystemThreadMessage(duplicateWithReason)).toBe(true);
    expect(
      isClosedReasonInLetters("Уже исправлено", [duplicateWithReason]),
    ).toBe(true);

    const englishWithReason = makeLetter({
      id: 44,
      sender: "Operator",
      senderKind: undefined,
      body: "Task closed by operator.\n\nReason: Outdated",
    });
    expect(isSystemThreadMessage(englishWithReason)).toBe(true);
    expect(isClosedReasonInLetters("Outdated", [englishWithReason])).toBe(true);
  });
});
