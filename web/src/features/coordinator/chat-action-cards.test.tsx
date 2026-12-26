import { describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { AgentChatMessageItem, buildChatTimeline } from "./agent-chat-message";
import { AgentChatOverlayView } from "./agent-chat-overlay";
import {
  ChatActionCardList,
  ChatActionCardMessage,
} from "./chat-action-card-message";
import type {
  ChiefChatEntry,
  CoordinatorActionCardView,
  CoordinatorChiefStatusResponse,
} from "./types";

function makeCard(
  overrides: Partial<CoordinatorActionCardView> = {},
): CoordinatorActionCardView {
  return {
    id: 41,
    turn_id: 3,
    kind: "dispatch_batch",
    priority: 1,
    risk_level: "high",
    confidentiality: "public",
    dedupe_key: "dispatch:VRN-551",
    state_digest: "digest-v1",
    task_key: "VRN-551",
    part_key: "R2",
    title: "Запустить волну для VRN-551",
    summary: "План готов и не пересекается с активными ветками.",
    rationale: ["Проверен план VRN-551 и зависимости VRN-422"],
    proposed_action: { task_key: "VRN-551" },
    foil: "Проверьте нагрузку локального раннера перед стартом.",
    status: "pending",
    created_at: "2026-12-18T10:10:00Z",
    updated_at: "2026-12-18T10:10:00Z",
    ...overrides,
  };
}

function makeChiefStatus(): CoordinatorChiefStatusResponse {
  return {
    settings: {
      chief_enabled: true,
      chief_profile: "claude",
      intake_profile: "agy",
      coalesce_window_ms: 1500,
      max_turns_per_session: 12,
      intervention_budget_pct: 20,
      updated_at: "2026-12-18T10:00:00Z",
    },
    session: {
      id: 7,
      project_key: "local",
      profile_id: "claude",
      cli_session_id: "cli-sess-551",
      status: "active",
      turn_count: 3,
      tokens_in: 1200,
      tokens_out: 450,
      created_at: "2026-12-18T09:50:00Z",
      updated_at: "2026-12-18T10:10:00Z",
    },
    coalescer: {
      batches_flushed: 1,
      budget: {
        budget_pct: 20,
        cards_created: 1,
        deferred_count: 0,
        escalation_pct: 5,
        exceeded: false,
        processed_events: 4,
      },
      dropped_self_trigger: 0,
      events_collapsed: 0,
      events_ingested: 4,
      pending_events: 0,
      pending_unique: 0,
      suppressed_cooldown: 0,
      suppressed_quiet: 0,
    },
    card_counts: { pending: 1 },
    pending_cards: 1,
    state_digest: "digest-v1",
    rev: 12,
  };
}

function makeEntry(overrides: Partial<ChiefChatEntry> = {}): ChiefChatEntry {
  return {
    id: "turn-3",
    role: "chief",
    text: "Проанализировал очередь и подготовил предложение.",
    timestamp: "2026-12-18T10:10:00Z",
    turn: {
      id: 3,
      session_id: 7,
      trigger_batch_id: "b1",
      trigger_kinds: ["operator"],
      trigger_rev: 12,
      input_digest: "d1",
      packet_bytes: 256,
      status: "completed",
      started_at: "2026-12-18T10:09:00Z",
      ended_at: "2026-12-18T10:10:00Z",
    },
    ...overrides,
  };
}

const noop = () => {};

describe("ChatActionCardMessage native chat rendering", () => {
  it("renders active pending card with uniform 1px risk border, private chip, task links, and primary/outline buttons", () => {
    const html = renderToStaticMarkup(
      React.createElement(ChatActionCardMessage, {
        card: makeCard({ confidentiality: "private", risk_level: "high" }),
        enabled: true,
        busyAction: null,
        onDecide: noop,
        onOpenTask: noop,
      }),
    );
    expect(html).toContain('data-action-card="41"');
    expect(html).toContain("border-danger-border/75 bg-danger-bg/15");
    expect(html).not.toContain("border-l-[3px]");
    expect(html).not.toContain("data-chat-card-collapsed");
    expect(html).toContain("Агент-координатор · Запуск волны");
    expect(html).toContain('data-action-card-source="VRN-551"');
    expect(html).toContain("R2");
    expect(html).toContain("Высокий риск");
    expect(html).toContain('data-action-card-private="41"');
    expect(html).toContain("Обоснование");
    expect(html).toContain("VRN-422");
    expect(html).toContain('data-action-card-foil="41"');
    expect(html).toContain("На что обратить внимание");
    expect(html).not.toContain("FOIL");
    expect(html).toContain('data-action-card-accept="41"');
    expect(html).toContain('data-action-card-reject="41"');

    const medHtml = renderToStaticMarkup(
      React.createElement(ChatActionCardMessage, {
        card: {
          ...makeCard({ id: 42, risk_level: "medium", foil: "" }),
          private: true,
        } as CoordinatorActionCardView,
        enabled: true,
        busyAction: null,
        onDecide: noop,
      }),
    );
    expect(medHtml).toContain("border-warning-border/65");
    expect(medHtml).toContain("Средний риск");
    expect(medHtml).toContain('data-action-card-private="42"');
    expect(medHtml).not.toContain("border-l-[3px]");
  });

  it("collapses expired (409) and closed cards by default and expands details cleanly", () => {
    const collapsed409 = renderToStaticMarkup(
      React.createElement(ChatActionCardMessage, {
        card: makeCard({ id: 51 }),
        expiredReason: "Состояние устарело (409)",
        enabled: true,
        busyAction: null,
        onDecide: noop,
        onRebuildExpired: noop,
      }),
    );
    expect(collapsed409).toContain('data-action-card="51"');
    expect(collapsed409).toContain('data-chat-card-collapsed="true"');
    expect(collapsed409).toContain("Устарело (409)");
    expect(collapsed409).toContain('data-action-card-rebuild="51"');
    expect(collapsed409).toContain("Пересобрать");
    expect(collapsed409).toContain('data-chat-card-toggle="51"');
    expect(collapsed409).toContain("Детали");
    expect(collapsed409).toContain('role="alert"');
    expect(collapsed409).toContain('data-action-card-expired="51"');
    expect(collapsed409).toContain("Состояние устарело (409)");
    expect(collapsed409).not.toContain('data-chat-card-details="51"');
    expect(collapsed409).not.toContain('data-action-card-accept="51"');
    expect(collapsed409).not.toContain("border-l-[3px]");

    const expanded409 = renderToStaticMarkup(
      React.createElement(ChatActionCardMessage, {
        card: makeCard({ id: 51 }),
        expiredReason: "Конфликт digest (409)",
        initialExpanded: true,
        enabled: true,
        busyAction: null,
        onDecide: noop,
        onRebuildExpired: noop,
      }),
    );
    expect(expanded409).toContain('data-chat-card-collapsed="false"');
    expect(expanded409).toContain('aria-expanded="true"');
    expect(expanded409).toContain("Свернуть");
    expect(expanded409).toContain('data-chat-card-details="51"');
    expect(expanded409).toContain('data-action-card-expired="51"');
    expect(expanded409).toContain("Конфликт digest (409)");
    expect(expanded409.match(/data-action-card-expired="51"/g)).toHaveLength(1);
    expect(expanded409.match(/role="alert"/g)).toHaveLength(1);
    expect(expanded409.match(/Конфликт digest \(409\)/g)).toHaveLength(1);
    expect(expanded409).toContain('data-action-card-foil="51"');

    const closedHtml = renderToStaticMarkup(
      React.createElement(ChatActionCardList, {
        cards: [
          makeCard({ id: 52, status: "accepted", decision_note: "Запущено" }),
          makeCard({ id: 53, status: "rejected" }),
          makeCard({ id: 54, status: "executed" }),
        ],
        enabled: true,
        busyAction: null,
        onDecide: noop,
      }),
    );
    expect(closedHtml).toContain("Принято");
    expect(closedHtml).toContain("Отклонено");
    expect(closedHtml).toContain("Выполнено");
    expect(closedHtml).not.toContain("data-action-card-expired=");
    expect(closedHtml).not.toContain('role="alert"');
    expect(closedHtml).not.toContain("Карточки решений");
    expect(closedHtml).not.toContain("Активные");
  });

  it("shows 409 expiredReason immediately when collapsed and avoids duplicating it when expanded", () => {
    const serverReason =
      "Карточка #55 устарела: ожидался digest-v1, текущее состояние digest-v2";
    const collapsed = renderToStaticMarkup(
      React.createElement(ChatActionCardMessage, {
        card: makeCard({ id: 55 }),
        expiredReason: serverReason,
        enabled: true,
        busyAction: null,
        onDecide: noop,
        onRebuildExpired: noop,
      }),
    );
    expect(collapsed).toContain('data-chat-card-collapsed="true"');
    expect(collapsed).not.toContain('data-chat-card-details="55"');
    expect(collapsed).toContain('role="alert"');
    expect(collapsed).toContain('data-action-card-expired="55"');
    expect(collapsed).toContain(serverReason);
    expect(collapsed.match(/data-action-card-expired="55"/g)).toHaveLength(1);

    const expanded = renderToStaticMarkup(
      React.createElement(ChatActionCardMessage, {
        card: makeCard({ id: 55 }),
        expiredReason: serverReason,
        initialExpanded: true,
        enabled: true,
        busyAction: null,
        onDecide: noop,
        onRebuildExpired: noop,
      }),
    );
    expect(expanded).toContain('data-chat-card-collapsed="false"');
    expect(expanded).toContain('data-chat-card-details="55"');
    expect(expanded.match(/data-action-card-expired="55"/g)).toHaveLength(1);
    expect(expanded.match(/role="alert"/g)).toHaveLength(1);
    expect(expanded.split(serverReason).length - 1).toBe(1);

    const historicalExpired = renderToStaticMarkup(
      React.createElement(ChatActionCardMessage, {
        card: makeCard({ id: 56, status: "expired" }),
        enabled: true,
        busyAction: null,
        onDecide: noop,
        onRebuildExpired: noop,
      }),
    );
    expect(historicalExpired).toContain('data-chat-card-collapsed="true"');
    expect(historicalExpired).toContain("Устарело");
    expect(historicalExpired).not.toContain('role="alert"');
    expect(historicalExpired).not.toContain('data-action-card-expired="56"');
    expect(historicalExpired).not.toContain('data-action-card-rebuild="56"');

    const historicalExpiredExpanded = renderToStaticMarkup(
      React.createElement(ChatActionCardMessage, {
        card: makeCard({ id: 56, status: "expired" }),
        initialExpanded: true,
        enabled: true,
        busyAction: null,
        onDecide: noop,
        onRebuildExpired: noop,
      }),
    );
    expect(historicalExpiredExpanded).toContain('data-chat-card-details="56"');
    expect(historicalExpiredExpanded).toContain('role="alert"');
    expect(historicalExpiredExpanded).toContain('data-action-card-rebuild="56"');

    const serverExpiredFallback = renderToStaticMarkup(
      React.createElement(ChatActionCardMessage, {
        card: makeCard({ id: 57, status: "expired" }),
        isLatestTurn: true,
        enabled: true,
        busyAction: null,
        onDecide: noop,
        onRebuildExpired: noop,
      }),
    );
    expect(serverExpiredFallback).toContain('data-chat-card-collapsed="true"');
    expect(serverExpiredFallback).toContain('role="alert"');
    expect(serverExpiredFallback).toContain('data-action-card-expired="57"');
    expect(serverExpiredFallback).toContain(
      "Состояние проекта изменилось (409)",
    );
    expect(serverExpiredFallback).not.toContain('data-chat-card-details="57"');
  });
});

// Keep the original regression IDs. Both scenarios now target the active chat.
describe("AgentChatOverlayView and CoordinatorChiefChat unified timeline", () => {
  it("merges orphan cards chronologically, removes right cards rail, and supports onlyCards filter", () => {
    const entries: ChiefChatEntry[] = [
      {
        id: "op-1",
        role: "operator",
        text: "Покажи статус",
        timestamp: "2026-12-18T10:05:00Z",
      },
      makeEntry({ id: "turn-3", timestamp: "2026-12-18T10:10:00Z" }),
    ];
    const cards = [
      makeCard({
        id: 61,
        turn_id: 99,
        created_at: "2026-12-18T10:00:00Z",
        title: "Ранняя фоновая карточка",
      }),
      makeCard({
        id: 62,
        turn_id: 3,
        created_at: "2026-12-18T10:10:00Z",
        title: "Карточка хода 3",
      }),
      makeCard({
        id: 63,
        turn_id: 0,
        created_at: "2026-12-18T10:15:00Z",
        title: "Поздняя orphan карточка",
      }),
    ];

    const timeline = buildChatTimeline(entries, cards);
    expect(timeline.map((i) => i.key)).toEqual([
      "card:61",
      "entry:op-1",
      "entry:turn-3",
      "card:63",
    ]);

    const overlayProps = {
      chiefStatus: makeChiefStatus(),
      sessions: [makeChiefStatus().session!],
      selectedSessionId: null,
      onSelectSession: noop,
      cards,
      cardsStateDigest: "digest-v1",
      chatEntries: entries,
      runners: [],
      chiefProfile: "claude",
      onChangeChiefProfile: noop,
      enabled: true,
      busyAction: null,
      onWake: noop,
      onResetSession: noop,
      onDecideCard: noop,
      onClose: noop,
    };

    const fullHtml = renderToStaticMarkup(
      React.createElement(AgentChatOverlayView, overlayProps),
    );
    expect(fullHtml).not.toContain('data-agent-chat-cards-rail="true"');
    expect(fullHtml).toContain('data-chat-layout="drawer"');
    expect(fullHtml).toContain("max-w-[780px]");
    expect(fullHtml).toContain('data-agent-chat-cards-filter="true"');
    expect(fullHtml).toContain('data-agent-chat-inline-cards="3"');
    expect(fullHtml).toContain('data-agent-chat-standalone-card="61"');
    expect(fullHtml).toContain('data-agent-chat-standalone-card="63"');
    expect(fullHtml).toContain("Покажи статус");
    expect(fullHtml).not.toContain("Карточки решений");

    const expandedHtml = renderToStaticMarkup(
      React.createElement(AgentChatOverlayView, {
        ...overlayProps,
        initialLayout: "expanded",
      }),
    );
    expect(expandedHtml).toContain('data-chat-layout="expanded"');
    expect(expandedHtml).toContain("max-w-[1040px]");

    const filteredHtml = renderToStaticMarkup(
      React.createElement(AgentChatOverlayView, {
        ...overlayProps,
        initialOnlyCards: true,
      }),
    );
    expect(filteredHtml).toContain('aria-pressed="true"');
    expect(filteredHtml).toContain("Только решения");
    expect(filteredHtml).not.toContain("Покажи статус");
    expect(filteredHtml).toContain('data-action-card="61"');
    expect(filteredHtml).toContain('data-action-card="62"');
    expect(filteredHtml).toContain('data-action-card="63"');

    const orphanOnlyHtml = renderToStaticMarkup(
      React.createElement(AgentChatOverlayView, {
        ...overlayProps,
        chatEntries: [],
        cards: [cards[0]],
      }),
    );
    expect(orphanOnlyHtml).not.toContain('data-agent-chat-empty="true"');
    expect(orphanOnlyHtml).toContain('data-agent-chat-standalone-card="61"');
  });

  it("embeds cards into CoordinatorChiefChat chronology without a separate cards column", () => {
    const html = renderToStaticMarkup(
      React.createElement(AgentChatOverlayView, {
        sessions: [makeChiefStatus().session!],
        selectedSessionId: null,
        onSelectSession: () => {},
        runners: [],
        onChangeChiefProfile: () => {},
        onClose: () => {},
        chiefProfile: "claude",
        chiefStatus: makeChiefStatus(),
        cards: [
          makeCard({ id: 71, turn_id: 3 }),
          makeCard({
            id: 72,
            turn_id: 88,
            status: "accepted",
            title: "Прошлое решение",
          }),
        ],
        cardsStateDigest: "digest-v1",
        chatEntries: [makeEntry()],
        enabled: true,
        busyAction: null,
        onWake: noop,
        onResetSession: noop,
        onDecideCard: noop,
      }),
    );
    expect(html).toContain('data-agent-chat-overlay="true"');
    expect(html).toContain('data-agent-chat-inline-cards="3"');
    expect(html).toContain('data-action-card="71"');
    expect(html).toContain('data-action-card="72"');
    expect(html).toContain('data-chat-card-collapsed="true"');
    expect(html).not.toContain('data-coordinator-action-cards="true"');
    expect(html).not.toContain("border-l-[3px]");
  });

  it("renders thin semantic left edge accents per card type and keeps raw output hash in title only", () => {
    const cardsHtml = renderToStaticMarkup(
      React.createElement(ChatActionCardList, {
        cards: [
          makeCard({ id: 81, kind: "triage_intake", risk_level: "low" }),
          makeCard({ id: 82, kind: "plan_proposal", risk_level: "low" }),
          makeCard({ id: 83, kind: "escalation_l3", risk_level: "high" }),
          makeCard({ id: 84, kind: "gate_decision", risk_level: "low", status: "auto_executed" }),
        ],
        enabled: true,
        busyAction: null,
        onDecide: noop,
      }),
    );
    expect(cardsHtml).toContain('data-action-card-accent="question"');
    expect(cardsHtml).toContain('data-action-card-accent="plan"');
    expect(cardsHtml).toContain('data-action-card-accent="risk"');
    expect(cardsHtml).toContain('data-action-card-accent="merge"');
    expect(cardsHtml).not.toContain("border-l-[3px]");

    const msgHtml = renderToStaticMarkup(
      React.createElement(AgentChatMessageItem, {
        entry: makeEntry({
          turn: {
            ...makeEntry().turn!,
            raw_output_blob_sha256: "51a832b3deadbeef1234",
          },
        }),
        turnCards: [],
        enabled: true,
        busyAction: null,
        onDecideCard: noop,
      }),
    );
    const visibleText = msgHtml.replace(/<[^>]+>/g, " ");
    expect(msgHtml).toContain('data-agent-chat-raw-toggle="51a832b3deadbeef1234"');
    expect(msgHtml).toContain('title="Сырой вывод · 51a832b3"');
    expect(visibleText).toContain("Сырой вывод");
    expect(visibleText).not.toContain("51a832b3");
  });

  it("prevents horizontal clipping in AgentChatOverlay and wraps unbroken commit SHAs and paths in ChatActionCardMessage", () => {
    const longSha = "commit:dc73bbfde314db37051c270a082776d7e78cd1f2";
    const longPath =
      "web/src/features/coordinator/long-unbroken-segment/chat-action-card-message.tsx";
    const card = makeCard({
      id: 95,
      turn_id: 0,
      title: `Проверить ${longSha}`,
      summary: `Изменения в ${longPath} для ${longSha}`,
      rationale: [`Артефакт ${longSha} и путь ${longPath}`],
      foil: `Сверьте ${longSha} перед подтверждением`,
    });

    const overlayHtml = renderToStaticMarkup(
      React.createElement(AgentChatOverlayView, {
        chiefStatus: makeChiefStatus(),
        sessions: [makeChiefStatus().session!],
        selectedSessionId: null,
        onSelectSession: noop,
        cards: [card],
        cardsStateDigest: "digest-v1",
        chatEntries: [],
        runners: [],
        chiefProfile: "claude",
        onChangeChiefProfile: noop,
        enabled: true,
        busyAction: null,
        onWake: noop,
        onResetSession: noop,
        onDecideCard: noop,
        onClose: noop,
      }),
    );

    expect(overlayHtml).toMatch(
      /data-agent-chat-scroll="true"[^>]*overflow-y-auto overflow-x-hidden/,
    );
    expect(overlayHtml).toContain("mx-auto flex w-full min-w-0 max-w-[820px]");
    expect(overlayHtml).toMatch(
      /data-agent-chat-standalone-card="95"[^>]*min-w-0 max-w-full/,
    );
    expect(overlayHtml).toMatch(
      /data-action-card="95"[^>]*min-w-0 max-w-full overflow-hidden[^>]*break-words/,
    );
    expect(overlayHtml).toMatch(
      /<h4[^>]*min-w-0[^>]*break-words \[overflow-wrap:anywhere\][^>]*>Проверить commit:dc73bbfde314db37051c270a082776d7e78cd1f2<\/h4>/,
    );
    expect(overlayHtml).toMatch(
      /<p[^>]*min-w-0[^>]*break-words \[overflow-wrap:anywhere\][^>]*>Изменения в /,
    );
    expect(overlayHtml).toContain(longSha);
    expect(overlayHtml).toContain(longPath);
  });
});
