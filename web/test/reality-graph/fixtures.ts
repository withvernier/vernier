import type { ClaimView } from "@/api/generated/model";
import type { KnowledgeDoc } from "@/data/mock-desk";
import type { StreamEntity } from "@/lib/stream-items";

export function makeEntity(
  overrides: Partial<StreamEntity> & { code: string; number: number },
): StreamEntity {
  return {
    id: overrides.code,
    title: `Задача ${overrides.code}`,
    kind: "work",
    level: "L2",
    risk: "low",
    riskReason: "",
    origin: "internal",
    isPending: false,
    state: "open",
    closedStatus: null,
    unread: false,
    time: "1ч",
    author: "Агент",
    summary: "",
    branch: "main",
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

export function makeClaim(overrides: Partial<ClaimView> & { id: string; statement: string }): ClaimView {
  return {
    claim_state: "unverified",
    confidentiality: "public",
    created_at: "2026-12-15T00:00:00Z",
    evidence: [],
    integrity: "trusted",
    scope: {},
    source_locator: {},
    ...overrides,
  };
}

export const BASE_DOCS: KnowledgeDoc[] = [
  {
    id: "live-c4",
    category: "c4",
    code: "C4 · Live Architecture",
    title: "Vernier",
    status: "Live · main",
    updated: "abc1234",
    summary: "C4",
    c4Nodes: [
      {
        id: "desk",
        label: "HTTP и обработка команд",
        tech: "internal/desk",
        layer: "core",
        container: "server",
        codePaths: ["internal/desk", "cmd/vrn-desk"],
        capabilities: ["mail", "work-review"],
      },
      {
        id: "mail-ui",
        label: "Письма и решения",
        tech: "web/src",
        layer: "client",
        container: "mailbox",
        codePaths: ["web/src"],
        capabilities: ["mail"],
      },
      {
        id: "model",
        label: "Данные задач",
        tech: "internal/desk/tables.sql",
        layer: "storage",
        container: "postgres",
        codePaths: ["internal/desk/tables.sql"],
        capabilities: ["work-review"],
      },
    ],
    relations: [
      { from: "mail-ui", to: "desk", label: "HTTP JSON" },
      { from: "desk", to: "model", label: "SQL" },
    ],
  },
  {
    id: "live-spec-mail",
    category: "spec",
    code: "openspec/specs/mail/spec.md",
    title: "Почта",
    status: "Live",
    updated: "abc1234",
    summary: "Спека почты",
  },
  {
    id: "live-spec-work-review",
    category: "spec",
    code: "openspec/specs/work-review/spec.md",
    title: "Работа и решения",
    status: "Live",
    updated: "abc1234",
    summary: "Спека ревью",
  },
  {
    id: "live-adr-0004",
    category: "adr",
    code: "ADR-0004",
    title: "Восстановление входящих",
    status: "accepted",
    updated: "abc1234",
    summary: "ADR-0004",
    affectsC4: ["desk", "mail-ui"],
    capabilities: ["mail"],
  },
  {
    id: "live-adr-0013",
    category: "adr",
    code: "ADR-0013",
    title: "Утверждения и доказательства",
    status: "accepted",
    updated: "abc1234",
    summary: "ADR-0013",
    affectsC4: [],
    capabilities: ["work-review"],
  },
];
