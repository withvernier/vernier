import { describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { DeskApiError } from "@/api/mutator";
import {
  clearExpiredCardId,
  decideCardWithConflictRetry,
  describeDecideCardOutcome,
  isCardInProgressConflictError,
  isConflict409Error,
  pruneTerminalExpiredCards,
} from "./card-conflict-retry";
import { ChatActionCardMessage } from "./chat-action-card-message";
import type {
  CoordinatorActionCardView,
  CoordinatorCardDecideRequest,
  CoordinatorCardDecideResponse,
  CoordinatorCardsListResponse,
} from "./types";

function makeCard(
  overrides: Partial<CoordinatorActionCardView> = {},
): CoordinatorActionCardView {
  return {
    id: 58,
    turn_id: 4,
    kind: "dispatch_batch",
    priority: 1,
    risk_level: "low",
    confidentiality: "public",
    dedupe_key: "dispatch:VRN-1361",
    state_digest: "digest-v1",
    task_key: "VRN-1361",
    part_key: "R2",
    title: "Запустить VRN-1361 R2",
    summary: "Готово к запуску.",
    rationale: ["План утверждён"],
    proposed_action: { task_key: "VRN-1361" },
    status: "pending",
    created_at: "2026-12-27T20:00:00Z",
    updated_at: "2026-12-27T20:00:00Z",
    ...overrides,
  };
}

function makeDecideRes(
  card: CoordinatorActionCardView,
): CoordinatorCardDecideResponse {
  return {
    card,
    execution_note: "Карточка выполнена",
    state_digest: card.state_digest || "digest-v2",
  };
}

function makeCardsList(
  cards: CoordinatorActionCardView[],
  stateDigest = "digest-v2",
): CoordinatorCardsListResponse {
  return {
    cards,
    state_digest: stateDigest,
    rev: 101,
  };
}

describe("isCardInProgressConflictError", () => {
  it("recognizes Russian and English in-flight lock conflicts and ignores digest conflicts or non-409 errors", () => {
    expect(
      isCardInProgressConflictError(
        new DeskApiError(409, "карточка #58 уже обрабатывается"),
      ),
    ).toBe(true);
    expect(
      isCardInProgressConflictError(
        new Error("Карточка #58 УЖЕ ОБРАБАТЫВАЕТСЯ другим запросом"),
      ),
    ).toBe(true);
    expect(
      isCardInProgressConflictError({
        status: 409,
        message: "Card #58 is already being processed",
      }),
    ).toBe(true);
    expect(
      isCardInProgressConflictError({
        status: 409,
        message: "Card decision is already in progress",
      }),
    ).toBe(true);
    expect(
      isCardInProgressConflictError(
        new DeskApiError(
          409,
          "expected_state_digest не совпадает со state_digest карточки",
        ),
      ),
    ).toBe(false);
    expect(
      isCardInProgressConflictError(
        new DeskApiError(500, "internal operation in progress"),
      ),
    ).toBe(false);
    expect(
      isConflict409Error(
        new DeskApiError(409, "карточка #58 уже обрабатывается"),
      ),
    ).toBe(true);
  });
});

describe("decideCardWithConflictRetry", () => {
  it("returns in_progress on in-flight lock 409 without refreshing or retrying", async () => {
    let decideCalls = 0;
    let refreshCalls = 0;

    const outcome = await decideCardWithConflictRetry(
      58,
      { decision: "accept", expected_state_digest: "digest-v1" },
      {
        decide: async () => {
          decideCalls += 1;
          throw new DeskApiError(409, "карточка #58 уже обрабатывается");
        },
        refreshCards: async () => {
          refreshCalls += 1;
          return makeCardsList([makeCard()]);
        },
      },
    );

    expect(outcome).toEqual({
      kind: "in_progress",
      message: "карточка #58 уже обрабатывается",
    });
    expect(decideCalls).toBe(1);
    expect(refreshCalls).toBe(0);
  });

  it("refreshes cards once and retries once with fresh state_digest on transient 409 drift", async () => {
    const calls: CoordinatorCardDecideRequest[] = [];
    let refreshCalls = 0;
    const acceptedCard = makeCard({
      status: "executed",
      state_digest: "digest-v2",
    });

    const outcome = await decideCardWithConflictRetry(
      58,
      { decision: "accept", expected_state_digest: "digest-v1" },
      {
        decide: async (_id, req) => {
          calls.push(req);
          if (calls.length === 1) {
            throw new DeskApiError(
              409,
              "expected_state_digest не совпадает со state_digest карточки",
            );
          }
          return makeDecideRes(acceptedCard);
        },
        refreshCards: async () => {
          refreshCalls += 1;
          return makeCardsList([
            makeCard({ status: "pending", state_digest: "digest-v2" }),
          ]);
        },
      },
    );

    expect(refreshCalls).toBe(1);
    expect(calls).toEqual([
      { decision: "accept", expected_state_digest: "digest-v1" },
      { decision: "accept", expected_state_digest: "digest-v2" },
    ]);
    expect(outcome.kind).toBe("ok");
    if (outcome.kind === "ok") {
      expect(outcome.retried).toBe(true);
      expect(outcome.res.card.status).toBe("executed");
    }
  });

  it("returns already_decided when refreshed card is already completed without marking expired", async () => {
    for (const status of [
      "accepted",
      "executed",
      "auto_executed",
      "rejected",
    ] as const) {
      let decideCalls = 0;
      const doneCard = makeCard({ status, state_digest: "digest-v2" });

      const outcome = await decideCardWithConflictRetry(
        58,
        { decision: "accept", expected_state_digest: "digest-v1" },
        {
          decide: async () => {
            decideCalls += 1;
            throw new DeskApiError(409, "conflict: rev mismatch");
          },
          refreshCards: async () => makeCardsList([doneCard]),
        },
      );

      expect(decideCalls).toBe(1);
      expect(outcome).toEqual({ kind: "already_decided", card: doneCard });
    }
  });

  it("returns expired when card is truly expired/missing or when single retry also gets 409", async () => {
    let missingDecideCalls = 0;
    const missingOutcome = await decideCardWithConflictRetry(
      58,
      { decision: "accept", expected_state_digest: "digest-v1" },
      {
        decide: async () => {
          missingDecideCalls += 1;
          throw new DeskApiError(409, "state_digest mismatch");
        },
        refreshCards: async () => makeCardsList([]),
      },
    );
    expect(missingDecideCalls).toBe(1);
    expect(missingOutcome).toEqual({
      kind: "expired",
      message: "state_digest mismatch",
    });

    let staleDecideCalls = 0;
    const staleOutcome = await decideCardWithConflictRetry(
      58,
      { decision: "accept", expected_state_digest: "digest-v1" },
      {
        decide: async () => {
          staleDecideCalls += 1;
          throw new DeskApiError(409, "card expired");
        },
        refreshCards: async () =>
          makeCardsList([makeCard({ status: "expired" })]),
      },
    );
    expect(staleDecideCalls).toBe(1);
    expect(staleOutcome).toEqual({ kind: "expired", message: "card expired" });

    let double409Calls = 0;
    const double409Outcome = await decideCardWithConflictRetry(
      58,
      { decision: "accept", expected_state_digest: "digest-v1" },
      {
        decide: async () => {
          double409Calls += 1;
          throw new DeskApiError(
            409,
            double409Calls === 1 ? "first 409" : "second 409",
          );
        },
        refreshCards: async () =>
          makeCardsList([
            makeCard({ status: "pending", state_digest: "digest-v2" }),
          ]),
      },
    );
    expect(double409Calls).toBe(2);
    expect(double409Outcome).toEqual({
      kind: "expired",
      message: "second 409",
    });
  });

  it("rethrows non-409 errors without refreshing", async () => {
    let refreshCalls = 0;
    let caught: unknown = null;
    try {
      await decideCardWithConflictRetry(
        58,
        { decision: "accept", expected_state_digest: "digest-v1" },
        {
          decide: async () => {
            throw new DeskApiError(500, "database unavailable");
          },
          refreshCards: async () => {
            refreshCalls += 1;
            return makeCardsList([]);
          },
        },
      );
    } catch (err) {
      caught = err;
    }
    expect(caught instanceof Error && caught.message).toBe(
      "database unavailable",
    );
    expect(refreshCalls).toBe(0);
  });

  it("maps outcomes to UI feedback without marking in_progress or already_decided as expired", () => {
    const okFb = describeDecideCardOutcome(
      {
        kind: "ok",
        res: makeDecideRes(makeCard({ status: "executed" })),
        retried: true,
      },
      { decision: "accept" },
    );
    expect(okFb.expiredAction).toBe("clear");
    expect(okFb.invalidateDesk).toBe(true);
    expect(okFb.toastKind).toBe("success");

    const inProgFb = describeDecideCardOutcome(
      { kind: "in_progress", message: "карточка #58 уже обрабатывается" },
      { decision: "accept" },
    );
    expect(inProgFb.expiredAction).toBe("keep");
    expect(inProgFb.toastKind).toBe("info");
    expect(inProgFb.toastMessage).toContain("уже обрабатывается");

    const decidedFb = describeDecideCardOutcome(
      { kind: "already_decided", card: makeCard({ status: "accepted" }) },
      { decision: "accept" },
    );
    expect(decidedFb.expiredAction).toBe("clear");
    expect(decidedFb.toastKind).toBe("info");

    const expFb = describeDecideCardOutcome(
      { kind: "expired", message: "digest mismatch" },
      { decision: "accept" },
    );
    expect(expFb.expiredAction).toBe("set");
    expect(expFb.expiredMessage).toBe("digest mismatch");
    expect(expFb.toastKind).toBe("warning");
  });
});

describe("pruneTerminalExpiredCards and card rendering safeguards", () => {
  it("prunes terminal cards from expiredCardIds while retaining pending and expired ones", () => {
    const expired = {
      10: "409 accepted",
      11: "409 executed",
      12: "409 auto_executed",
      13: "409 rejected",
      14: "409 superseded",
      15: "409 overridden",
      16: "409 pending",
      17: "409 expired",
    };
    const cards = [
      makeCard({ id: 10, status: "accepted" }),
      makeCard({ id: 11, status: "executed" }),
      makeCard({ id: 12, status: "auto_executed" }),
      makeCard({ id: 13, status: "rejected" }),
      makeCard({ id: 14, status: "superseded" }),
      makeCard({ id: 15, status: "overridden" }),
      makeCard({ id: 16, status: "pending" }),
      makeCard({ id: 17, status: "expired" }),
    ];

    const pruned = pruneTerminalExpiredCards(expired, cards);
    expect(pruned).toEqual({
      16: "409 pending",
      17: "409 expired",
    });
    expect(pruneTerminalExpiredCards(pruned, cards)).toBe(pruned);
    expect(clearExpiredCardId(pruned, 16)).toEqual({ 17: "409 expired" });
    expect(clearExpiredCardId(pruned, 999)).toBe(pruned);
  });

  it("ignores stale expiredReason in ChatActionCardMessage for executed and accepted cards", () => {
    for (const status of ["executed", "accepted"] as const) {
      const html = renderToStaticMarkup(
        React.createElement(ChatActionCardMessage, {
          card: makeCard({ id: 77, status }),
          expiredReason: "Состояние устарело (409)",
          isLatestTurn: true,
          enabled: true,
          busyAction: null,
          onDecide: () => {},
          onRebuildExpired: () => {},
        }),
      );
      expect(html).toContain(`data-action-card-status="${status}"`);
      expect(html).not.toContain('data-action-card-status="expired"');
      expect(html).not.toContain('data-action-card-expired="77"');
      expect(html).not.toContain('data-action-card-rebuild="77"');
      expect(html).not.toContain("Устарело (409)");
    }
  });

  it("hides followedRecommendation badge on pending gate_decision cards but keeps it on auto_executed cards", () => {
    const pendingGateCard = makeCard({
      id: 88,
      kind: "gate_decision",
      status: "pending",
      proposed_action: {
        gate: "A1",
        action: "answer_question",
        letter_id: 99,
        answer: "JSON",
        followed_recommendation: true,
      },
    });
    const pendingHtml = renderToStaticMarkup(
      React.createElement(ChatActionCardMessage, {
        card: pendingGateCard,
        enabled: true,
        busyAction: null,
        onDecide: () => {},
      }),
    );
    expect(pendingHtml).toContain('data-gate-decision-answer="88"');
    expect(pendingHtml).not.toContain("data-gate-decision-followed");

    const autoExecutedHtml = renderToStaticMarkup(
      React.createElement(ChatActionCardMessage, {
        card: { ...pendingGateCard, id: 89, status: "auto_executed" },
        enabled: true,
        busyAction: null,
        onDecide: () => {},
      }),
    );
    expect(autoExecutedHtml).toContain('data-gate-decision-followed="true"');
  });
});
