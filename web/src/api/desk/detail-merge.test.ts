import { describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  getGetLetterDetailQueryKey,
  getGetStateQueryKey,
  getGetTaskDetailQueryKey,
} from "@/api/generated/desk";
import { ThreadMessageCard } from "@/features/inbox/thread-message-card";
import type { StreamEntity } from "@/lib/stream-items";
import {
  type DeskThreadLetter,
  isSystemThreadMessage,
} from "@/lib/thread-tree";
import {
  mergeLetterDetailIntoEntity,
  mergeReviewDetailIntoEntity,
  mergeTaskDetailIntoEntity,
  useHydratedSheetEntity,
} from "./detail";
import type { SnapshotContext } from "./snapshot";
import { projectLetterProvenance } from "./snapshot-provenance";
import { mapSnapshotThreads, mapThreadLetter } from "./snapshot-threads";
import type { RawLetter } from "./types";

const noop = () => {};

function makeRawLetter(
  overrides: Partial<RawLetter> & Pick<RawLetter, "id">,
): RawLetter {
  return {
    title: "Вопрос",
    body: "Задача закрыта оператором со статусом «отменена».",
    sender: "Оператор",
    status: "linked",
    task: null,
    created_at: "2026-12-22T12:00:00Z",
    ...overrides,
  };
}

function makeEntity(
  letters: DeskThreadLetter[],
  overrides: Partial<StreamEntity> = {},
): StreamEntity {
  return {
    id: "entity-mail-1",
    code: "MAIL-1",
    number: 0,
    title: letters[0]?.title || "Вопрос",
    kind: "question",
    level: "L1",
    risk: "low",
    riskReason: "Тред переписки",
    origin: "internal",
    isPending: false,
    state: "open",
    unread: false,
    time: "12:00",
    author: letters[0]?.sender || "Оператор",
    summary: letters[0]?.body || "",
    branch: "",
    parentTaskId: null,
    paths: [],
    unblocks: [],
    openspecFiles: [],
    parts: [],
    runs: [],
    inputChecks: [],
    history: [],
    letters,
    timeline: [],
    markdownBody: letters[0]?.body || "",
    hasConversation: true,
    hasDiff: false,
    ...overrides,
  };
}

function makeSnapshotContext(letters: RawLetter[]): SnapshotContext {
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

function HydrationProbe({
  entity,
  onHydrated,
}: {
  entity: StreamEntity;
  onHydrated: (hydrated: StreamEntity) => void;
}) {
  onHydrated(useHydratedSheetEntity(entity, { enabled: false }));
  return null;
}

function hasMessageActionsMenu(letter: DeskThreadLetter): boolean {
  const html = renderToStaticMarkup(
    createElement(ThreadMessageCard, {
      letter,
      depth: 0,
      replies: 0,
      rowIdx: 0,
      taskCode: "MAIL-1",
      taskTitle: "Детали письма",
      flatOrder: true,
      isTarget: false,
      isFolded: false,
      isObsoleteExpanded: false,
      setRowRef: noop,
      onToggleFold: noop,
      onToggleObsolete: noop,
      onReply: noop,
      onQuote: noop,
      onVerifyMessage: noop,
      onUseMessageInPlan: noop,
      onDisputeMessage: noop,
    }),
  );
  return html.includes('aria-label="Действия с сообщением"');
}

describe("projectLetterProvenance sender_kind normalization", () => {
  it("preserves system sender_kind instead of downgrading to unknown", () => {
    const systemProj = projectLetterProvenance(
      makeRawLetter({
        id: 1,
        imported: true,
        provenance: { channel: "local", sender_kind: "system" },
      }),
    );
    expect(systemProj.threadSenderKind).toBe("system");

    const humanProj = projectLetterProvenance(
      makeRawLetter({
        id: 2,
        provenance: { channel: "local", sender_kind: "human" },
      }),
    );
    expect(humanProj.threadSenderKind).toBe("human");

    const unknownProj = projectLetterProvenance(
      makeRawLetter({
        id: 3,
        provenance: { channel: "local", sender_kind: "custom_bot" },
      }),
    );
    expect(unknownProj.threadSenderKind).toBe("unknown");
  });
});

describe("mergeLetterDetailIntoEntity", () => {
  it("preserves provenance, options, answer and imported when present in both snapshot and detail", () => {
    for (const kind of ["system", "human"] as const) {
      const raw = makeRawLetter({
        id: 10,
        sender: "Оператор",
        provenance: {
          channel: "local",
          sender_kind: kind,
          integrity: "trusted",
          confidentiality: "internal",
        },
        options: ["Да", "Нет"],
        answer: "Да",
        imported: true,
      });

      const snapshotItems = mapSnapshotThreads(makeSnapshotContext([raw]));
      const before = snapshotItems[0].threadLetters?.[0];
      expect(before).toBeDefined();
      if (!before) throw new Error("Expected snapshot thread letter");

      const entity = makeEntity([before], {
        liveRef: snapshotItems[0].liveRef,
      });
      const merged = mergeLetterDetailIntoEntity(entity, {
        rev: 2,
        letter: raw,
      });
      const after = merged.letters[0];

      expect(after.provenance).toEqual({
        channel: "local",
        sender_kind: kind,
        integrity: "trusted",
        confidentiality: "internal",
      });
      expect(after.senderKind).toBe(kind);
      expect(after.options).toEqual(["Да", "Нет"]);
      expect(after.answer).toBe("Да");
      expect(after.imported).toBe(true);
      expect(after.channelLabel).toBe("Email");

      expect(isSystemThreadMessage(before)).toBe(kind === "system");
      expect(isSystemThreadMessage(after)).toBe(kind === "system");
      expect(hasMessageActionsMenu(before)).toBe(kind === "human");
      expect(hasMessageActionsMenu(after)).toBe(kind === "human");
    }
  });

  it("preserves provenance, options, answer, imported and metadata when omitted in detail response", () => {
    const existing = mapThreadLetter(
      makeRawLetter({
        id: 20,
        parent: 5,
        sender: "Оператор",
        private: true,
        obsolete: true,
        imported: true,
        options: ["Оставить", "Отменить"],
        answer: "Оставить",
        criterion: { part: "R1", version: 2, status: "current" },
        provenance: {
          channel: "email",
          sender_kind: "human",
          integrity: "untrusted",
          confidentiality: "restricted",
          suggested_task_id: "VRN-42",
          audit_findings: ["R1: check sender"],
        },
      }),
    );

    const partialDetail: RawLetter = {
      id: 20,
      title: "Вопрос",
      body: "Полный текст письма из /api/letters/20",
      sender: "Оператор",
      status: "linked",
      task: null,
      created_at: "2026-12-22T12:00:00Z",
    };

    const entity = makeEntity([existing], {
      liveRef: {
        letterId: 20,
        options: ["Оставить", "Отменить"],
        answer: "Оставить",
        markdownBody: existing.body,
      },
    });
    const merged = mergeLetterDetailIntoEntity(entity, {
      rev: 3,
      letter: partialDetail,
    });
    const after = merged.letters[0];

    expect(after.body).toBe("Полный текст письма из /api/letters/20");
    expect(after.parent).toBe(5);
    expect(after.private).toBe(true);
    expect(after.obsolete).toBe(true);
    expect(after.imported).toBe(true);
    expect(after.options).toEqual(["Оставить", "Отменить"]);
    expect(after.answer).toBe("Оставить");
    expect(after.criterion).toEqual({
      part: "R1",
      version: 2,
      status: "current",
    });
    expect(after.provenance).toEqual({
      channel: "email",
      sender_kind: "human",
      integrity: "untrusted",
      confidentiality: "restricted",
    });
    expect(after.senderKind).toBe("human");
    expect(after.channelLabel).toBe("Email");
    expect(after.suggestedTaskId).toBe("VRN-42");
    expect(after.auditFindings).toEqual(["R1: check sender"]);
    expect(after.quarantined).toBe(true);
    expect(merged.liveRef?.options).toEqual(["Оставить", "Отменить"]);
    expect(merged.liveRef?.answer).toBe("Оставить");
  });

  it("distinguishes omitted fields from explicit resets in detail response", () => {
    const existing = mapThreadLetter(
      makeRawLetter({
        id: 30,
        parent: 11,
        sender: "Оператор",
        private: true,
        obsolete: true,
        imported: true,
        options: ["Да", "Нет"],
        answer: "Да",
        criterion: { part: "R1", version: 1, status: "current" },
        provenance: {
          channel: "slack",
          sender_kind: "human",
          integrity: "trusted",
          confidentiality: "internal",
          suggested_task_id: "VRN-99",
          audit_findings: ["rule-1"],
        },
      }),
    );

    const entity = makeEntity([existing], {
      liveRef: {
        letterId: 30,
        options: ["Да", "Нет"],
        answer: "Да",
        markdownBody: existing.body,
      },
    });

    const resetMerged = mergeLetterDetailIntoEntity(entity, {
      rev: 4,
      letter: makeRawLetter({
        id: 30,
        parent: null,
        private: false,
        obsolete: false,
        imported: false,
        provenance: null,
        options: null,
        answer: null,
        criterion: null,
      }),
    });
    const resetLetter = resetMerged.letters[0];

    expect(resetLetter.parent).toBeNull();
    expect(resetLetter.private).toBe(false);
    expect(resetLetter.obsolete).toBe(false);
    expect(resetLetter.imported).toBeUndefined();
    expect(resetLetter.provenance).toBeNull();
    expect(resetLetter.senderKind).toBeUndefined();
    expect(resetLetter.channelLabel).toBeUndefined();
    expect(resetLetter.suggestedTaskId).toBeUndefined();
    expect(resetLetter.auditFindings).toBeUndefined();
    expect(resetLetter.quarantined).toBeUndefined();
    expect(resetLetter.options).toBeNull();
    expect(resetLetter.answer).toBeNull();
    expect(resetLetter.criterion).toBeNull();
    expect(resetMerged.liveRef?.options).toBeUndefined();
    expect(resetMerged.liveRef?.answer).toBeNull();
  });

  it("keeps system classification and hidden menu invariant for unknown senderKind + system provenance and Оператор sender", () => {
    const before: DeskThreadLetter = {
      id: 40,
      parent: null,
      sender: "Оператор",
      senderKind: "unknown",
      title: "Статус",
      body: "Обычное уведомление",
      createdAt: "2026-12-22T12:00:00Z",
      timeLabel: "12:00",
      status: "linked",
      imported: true,
      options: ["Да", "Нет"],
      answer: "Да",
      provenance: {
        channel: "local",
        sender_kind: "system",
        integrity: null,
        confidentiality: null,
      },
    };

    expect(isSystemThreadMessage(before)).toBe(true);
    expect(hasMessageActionsMenu(before)).toBe(false);

    // 1. Detail omits provenance, options, answer and imported.
    const afterPartial = mergeLetterDetailIntoEntity(makeEntity([before]), {
      rev: 5,
      letter: makeRawLetter({
        id: 40,
        sender: "Оператор",
        title: "Статус",
        body: "Обычное уведомление",
      }),
    }).letters[0];

    expect(afterPartial.senderKind).toBe("unknown");
    expect(afterPartial.provenance).toEqual(before.provenance);
    expect(afterPartial.options).toEqual(["Да", "Нет"]);
    expect(afterPartial.answer).toBe("Да");
    expect(afterPartial.imported).toBe(true);
    expect(isSystemThreadMessage(afterPartial)).toBe(true);
    expect(hasMessageActionsMenu(afterPartial)).toBe(false);

    // 2. Detail includes provenance with sender_kind="system" again.
    const afterFull = mergeLetterDetailIntoEntity(makeEntity([afterPartial]), {
      rev: 6,
      letter: makeRawLetter({
        id: 40,
        sender: "Оператор",
        title: "Статус",
        body: "Обычное уведомление",
        imported: true,
        options: ["Да", "Нет"],
        answer: "Да",
        provenance: { channel: "local", sender_kind: "system" },
      }),
    }).letters[0];

    expect(afterFull.senderKind).toBe("system");
    expect(afterFull.provenance?.sender_kind).toBe("system");
    expect(afterFull.options).toEqual(["Да", "Нет"]);
    expect(afterFull.answer).toBe("Да");
    expect(afterFull.imported).toBe(true);
    expect(isSystemThreadMessage(afterFull)).toBe(true);
    expect(hasMessageActionsMenu(afterFull)).toBe(false);
  });

  it("ignores stale letter, task and review details when detail.rev < stateRev and protects recorded answer from null", () => {
    const answered = mapThreadLetter(
      makeRawLetter({
        id: 50,
        body: "Свежий ответ из /api/state",
        options: ["Да", "Нет"],
        answer: "Да",
      }),
    );
    const letterEntity = makeEntity([answered], {
      liveRef: {
        letterId: 50,
        options: ["Да", "Нет"],
        answer: "Да",
        markdownBody: answered.body,
      },
    });

    // Stale detail (rev 10 < stateRev 11) must be ignored completely.
    const staleLetterMerged = mergeLetterDetailIntoEntity(
      letterEntity,
      {
        rev: 10,
        letter: makeRawLetter({
          id: 50,
          body: "Устаревший текст из кэша",
          options: ["Да", "Нет"],
          answer: null,
        }),
      },
      11,
    );
    expect(staleLetterMerged).toBe(letterEntity);
    expect(staleLetterMerged.liveRef?.answer).toBe("Да");
    expect(staleLetterMerged.letters[0]?.answer).toBe("Да");

    // Even without stateRev, null/empty answer alongside active options must not clobber a recorded answer.
    const nullAnswerMerged = mergeLetterDetailIntoEntity(letterEntity, {
      rev: 11,
      letter: makeRawLetter({
        id: 50,
        body: "Полный текст вопроса",
        options: ["Да", "Нет"],
        answer: null,
      }),
    });
    expect(nullAnswerMerged.markdownBody).toBe("Полный текст вопроса");
    expect(nullAnswerMerged.liveRef?.answer).toBe("Да");
    expect(nullAnswerMerged.letters[0]?.answer).toBe("Да");

    // Task & review details must also skip merge when detail.rev < stateRev and apply when rev >= stateRev.
    const taskEntity = makeEntity([], {
      id: "VRN-55",
      code: "VRN-55",
      number: 55,
      markdownBody: "Свежее состояние задачи",
      liveRef: { taskId: "11111111-1111-4111-8111-111111111111", requestId: 9 },
    });
    const staleTask = mergeTaskDetailIntoEntity(
      taskEntity,
      {
        rev: 10,
        task: {
          id: "11111111-1111-4111-8111-111111111111",
          number: 55,
          title: "Task",
          kind: "work",
          state: "open",
          parts: [{ key: "R1", text: "Old", body: "Устаревшее тело части" }],
          history: [],
        },
      },
      11,
    );
    expect(staleTask).toBe(taskEntity);

    const freshTask = mergeTaskDetailIntoEntity(
      taskEntity,
      {
        rev: 11,
        task: {
          id: "11111111-1111-4111-8111-111111111111",
          number: 55,
          title: "Task",
          kind: "work",
          state: "open",
          parts: [{ key: "R1", text: "New", body: "Актуальное тело части" }],
          history: [],
        },
      },
      11,
    );
    expect(freshTask.parts[0]?.body).toBe("Актуальное тело части");

    const staleReview = mergeReviewDetailIntoEntity(
      taskEntity,
      {
        rev: 10,
        task_id: "11111111-1111-4111-8111-111111111111",
        review: {
          id: 9,
          plan: 1,
          key: "R1",
          body: "Устаревшее ревью",
          ref: "abc",
          at: "2026-12-22T12:00:00Z",
          decision: "",
          reason: "",
        },
      },
      11,
    );
    expect(staleReview).toBe(taskEntity);

    // useHydratedSheetEntity automatically reads stateRev from QueryClient /api/state cache.
    const client = new QueryClient();
    client.setQueryData(getGetStateQueryKey(), { data: { rev: 25 } });
    client.setQueryData(getGetLetterDetailQueryKey("50"), {
      rev: 24,
      letter: makeRawLetter({
        id: 50,
        body: "Устаревший detail из кэша",
        options: ["Да", "Нет"],
        answer: null,
      }),
    });
    client.setQueryData(getGetTaskDetailQueryKey("VRN-55"), {
      rev: 24,
      task: {
        id: "11111111-1111-4111-8111-111111111111",
        number: 55,
        title: "Task",
        kind: "work",
        state: "open",
        parts: [{ key: "R1", text: "Old", body: "Устаревшее тело задачи" }],
        history: [],
      },
    });

    let hydratedLetter: StreamEntity | undefined;
    let hydratedTask: StreamEntity | undefined;
    renderToStaticMarkup(
      createElement(
        QueryClientProvider,
        { client },
        createElement(HydrationProbe, {
          entity: letterEntity,
          onHydrated: (v) => {
            hydratedLetter = v;
          },
        }),
        createElement(HydrationProbe, {
          entity: taskEntity,
          onHydrated: (v) => {
            hydratedTask = v;
          },
        }),
      ),
    );
    expect(hydratedLetter).toBe(letterEntity);
    expect(hydratedTask).toBe(taskEntity);
    client.clear();
  });
});
