import { describe, expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import type { StreamEntity } from "@/lib/stream-items";
import {
  AgentEscalationCard,
  hasActiveAgentEscalation,
  resolveEscalationLetter,
} from "./agent-escalation-card";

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

    const textIdx = html.indexOf('data-escalation-agent-text="true"');
    const gateIdx = html.indexOf('data-slot="critical-gate"');
    expect(textIdx).toBeGreaterThan(-1);
    expect(gateIdx).toBeGreaterThan(textIdx);
    expect(html).toContain("Token stored in plaintext env");
    expect(html).toContain("Move token to OS keychain with rotation");
  });

  it("pairs agent question text directly above A1 selectable options", () => {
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
    const textIdx = html.indexOf('data-escalation-agent-text="true"');
    const optionsIdx = html.indexOf('data-slot="question-options"');
    expect(textIdx).toBeGreaterThan(-1);
    expect(optionsIdx).toBeGreaterThan(textIdx);
    expect(html).toContain("TTL 30s");
    expect(html).toContain("SSE-инвалидация");
  });

  it("returns false/undefined for non-pending or closed entities", () => {
    const closed = makeEntity({ closedStatus: "done" });
    const idle = makeEntity({ isPending: false });
    expect(hasActiveAgentEscalation(closed)).toBe(false);
    expect(resolveEscalationLetter(closed)).toBeUndefined();
    expect(hasActiveAgentEscalation(idle)).toBe(false);
    expect(resolveEscalationLetter(idle)).toBeUndefined();
  });
});
