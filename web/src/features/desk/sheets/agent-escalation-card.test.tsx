import { afterEach, describe, expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { getLocale, setLocale } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import {
  AgentEscalationCard,
  hasActiveAgentEscalation,
  resolveEscalationLetter,
} from "./agent-escalation-card";

const INITIAL_LOCALE = getLocale();
afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

const noop = () => undefined;

function makeEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return {
    code: "VRN-1215",
    kind: "task",
    origin: "task",
    level: "L3",
    isPending: true,
    state: "in_progress",
    title: "Migrate OAuth secret rotation",
    author: "agent-worker",
    time: "2 мин",
    summary: "",
    markdownBody: "Fallback markdown body",
    paths: ["internal/auth/oauth.go"],
    runs: [],
    letters: [
      {
        id: 101,
        parent: 0,
        title: "Critical escalation",
        createdAt: "2026-12-25T14:02:00Z",
        status: "pending",
        sender: "agent-worker · R2",
        timeLabel: "14:02",
        body: "Обнаружен хардкод токена в `internal/auth/oauth.go`; требуется смена политики хранения.",
        obsolete: false,
      },
    ],
    reviews: [],
    inboxItem: {
      id: "inbox-101",
      kind: "critical",
      code: "VRN-1215",
      title: "Migrate OAuth secret rotation",
      level: "L3",
    } as unknown as NonNullable<StreamEntity["inboxItem"]>,
    liveRef: {
      letterId: 101,
      critical: {
        part: "R2",
        before: "Token stored in plaintext env",
        change: "Move token to OS keychain with rotation",
      },
    },
    ...overrides,
  } as unknown as StreamEntity;
}

describe("AgentEscalationCard", () => {
  it("pairs agent explanation text directly above A3 critical gate controls", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const entity = makeEntity();
    const html = renderToStaticMarkup(
      <AgentEscalationCard
        entity={entity}
        onAnswerQuestion={noop}
        onDecideCritical={noop}
        onOpenReturnDialog={noop}
      />,
    );

    expect(html).toContain('data-agent-escalation-card="VRN-1215"');
    expect(html).toContain('data-escalation-kind="critical"');
    expect(html).toContain("agent-worker · R2");
    expect(html).toContain("Требует подтверждения");
    expect(html).not.toContain(">A3 ·");
    expect(html).toContain('title="A3 · Критично"');
    expect(html).toContain("Разрешить");
    expect(html).not.toContain(">Разрешить A3<");
    expect(html).toContain('title="Разрешить A3"');

    const textIdx = html.indexOf('data-escalation-agent-text="true"');
    const gateIdx = html.indexOf('data-slot="critical-gate"');
    expect(textIdx).toBeGreaterThan(-1);
    expect(gateIdx).toBeGreaterThan(textIdx);
    expect(html).toContain("Token stored in plaintext env");
    expect(html).toContain("Move token to OS keychain with rotation");
  });

  it("pairs agent question text directly above A1 selectable options", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const entity = makeEntity({
      level: "L1",
      letters: [
        {
          id: 205,
          parent: 0,
          title: "Caching strategy",
          createdAt: "2026-12-25T14:10:00Z",
          status: "pending",
          sender: "agent-planner",
          timeLabel: "14:10",
          body: "Какую стратегию кеширования использовать для статусов карточек?",
          options: ["TTL 30s", "SSE-инвалидация"],
          obsolete: false,
        },
      ],
      inboxItem: {
        id: "inbox-205",
        kind: "question",
        code: "VRN-1215",
        title: "Caching strategy",
        level: "L1",
      } as unknown as NonNullable<StreamEntity["inboxItem"]>,
      liveRef: {
        letterId: 205,
        options: ["TTL 30s", "SSE-инвалидация"],
      },
    });

    const html = renderToStaticMarkup(
      <AgentEscalationCard
        entity={entity}
        onAnswerQuestion={noop}
        onDecideCritical={noop}
        onOpenReturnDialog={noop}
      />,
    );

    expect(html).toContain('data-escalation-kind="question"');
    expect(html).toContain("Вопрос агента");
    expect(html).not.toContain(">A1 ·");
    expect(html).toContain('title="A1 · Ответ"');
    expect(html).toContain(">Выберите вариант<");
    expect(html).toContain('title="Выберите вариант (A1)"');
    const textIdx = html.indexOf('data-escalation-agent-text="true"');
    const optionsIdx = html.indexOf('data-slot="question-options"');
    expect(textIdx).toBeGreaterThan(-1);
    expect(optionsIdx).toBeGreaterThan(textIdx);
    expect(html).toContain("TTL 30s");
    expect(html).toContain("SSE-инвалидация");
  });

  it("hides duplicate inline critical buttons when parent omits inline handlers", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const entity = makeEntity({ parts: [] });
    const html = renderToStaticMarkup(
      <AgentEscalationCard entity={entity} onAnswerQuestion={noop} />,
    );
    expect(html).toContain('data-slot="critical-gate"');
    expect(html).not.toContain("Разрешить");
    expect(html).not.toContain("Запретить");
  });

  it("returns false/undefined for non-pending or closed entities", () => {
    const closed = makeEntity({ closedStatus: "done" });
    const idle = makeEntity({ isPending: false });
    expect(hasActiveAgentEscalation(closed)).toBe(false);
    expect(resolveEscalationLetter(closed)).toBeUndefined();
    expect(hasActiveAgentEscalation(idle)).toBe(false);
    expect(resolveEscalationLetter(idle)).toBeUndefined();
  });

  it("renders localized escalation badges across en and Tier-2 locales (de, ja)", () => {
    const cases = [
      { locale: "en" as const, critical: "Needs confirmation", question: "Agent question" },
      { locale: "de" as const, critical: "Bestätigung erforderlich", question: "Frage des Agenten" },
      { locale: "ja" as const, critical: "確認が必要", question: "エージェントからの質問" },
    ];

    const questionEntity = makeEntity({
      level: "L1",
      inboxItem: {
        id: "inbox-301",
        kind: "question",
        code: "VRN-1215",
        title: "Caching strategy",
        level: "L1",
      } as unknown as NonNullable<StreamEntity["inboxItem"]>,
      liveRef: {
        letterId: 101,
        options: ["Option A", "Option B"],
      },
    });

    for (const c of cases) {
      setLocale(c.locale, { persist: false, notifyBridge: false });

      const criticalHtml = renderToStaticMarkup(
        <AgentEscalationCard
          entity={makeEntity()}
          onAnswerQuestion={noop}
          onDecideCritical={noop}
          onOpenReturnDialog={noop}
        />,
      );
      expect(criticalHtml).toContain(c.critical);

      const questionHtml = renderToStaticMarkup(
        <AgentEscalationCard
          entity={questionEntity}
          onAnswerQuestion={noop}
        />,
      );
      expect(questionHtml).toContain(c.question);
    }
  });
});
