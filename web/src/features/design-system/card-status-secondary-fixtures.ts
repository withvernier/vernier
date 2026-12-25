import type { ClaimView } from "@/api/generated/model";
import type { CoordinatorActionCardView } from "@/features/coordinator/types";
import type { CommitFactSheet } from "@/features/desk/sheets/run-passport-strip";
import type { ConnectionCardItem } from "@/features/desk/sliding/desk-connection-card";
import type { StreamEntity } from "@/lib/stream-items";
import { baseMatrixEntity, STREAM_WAITING_ENTRIES } from "./card-status-fixtures";

const noop = () => {};

function makeActionCard(
  overrides: Partial<CoordinatorActionCardView> &
    Pick<CoordinatorActionCardView, "id" | "kind" | "status" | "title">,
): CoordinatorActionCardView {
  const now = new Date().toISOString();
  return {
    confidentiality: "public",
    created_at: now,
    updated_at: now,
    dedupe_key: `card-${overrides.id}`,
    priority: 1,
    proposed_action: {},
    rationale: null,
    risk_level: "low",
    state_digest: "sha256:matrix",
    turn_id: 1,
    ...overrides,
  };
}

export const HEADER_MATRIX_ENTITIES: { caption: string; entity: StreamEntity }[] = [
  { caption: "A2 · План + высокий риск", entity: STREAM_WAITING_ENTRIES[2].entity },
  { caption: "A4 · Блок по conflicts", entity: STREAM_WAITING_ENTRIES[7].entity },
  {
    caption: "Внешний AI + pending A2 (канал рядом со статусом)",
    entity: baseMatrixEntity({
      code: "EXT-501",
      number: 501,
      title: "Внешнее предложение с активным ревью",
      origin: "external_ai",
      channelLabel: "Jira · BILL-501",
      level: "L2",
      risk: "high",
      isPending: true,
      state: "plan_review",
      liveRef: { taskId: "t-501", requestId: 910 },
    }),
  },
  {
    caption: "Карантинная сессия (quarantine_spoke) + план на доработке",
    entity: baseMatrixEntity({
      code: "VRN-502",
      number: 502,
      title: "Изолированный разбор внешнего EML",
      state: "plan_return",
      risk: "medium",
      sessionMode: "quarantine_spoke",
    }),
  },
  {
    caption: "Pair-сессия + активный агент",
    entity: baseMatrixEntity({
      code: "VRN-503",
      number: 503,
      title: "Совместная сессия Pair",
      state: "results_due",
      sessionMode: "pair",
      runs: [{ id: 44, part: "R1", branch: "feat/vrn-503", base: "main", root: "/wt/503" }],
    }),
  },
  {
    caption: "Wave worker + checks_due (warning)",
    entity: baseMatrixEntity({
      code: "VRN-504",
      number: 504,
      title: "Параллельная волна ожидает A0-проверок",
      state: "checks_due",
      sessionMode: "wave_worker",
    }),
  },
];

export const ALL_PART_STATES: StreamEntity["parts"] = [
  { key: "R1", text: "Принятая часть плана с зелёным test-guard", state: "accepted", paths: ["web/src/api/desk/card-status.ts"], requiredChecks: ["bun test"], testGuardPassed: true },
  { key: "R2", text: "Активно выполняется агентом в worktree (running)", state: "missing", paths: ["web/src/features/desk/stream-entity-row.tsx"], requiredChecks: ["tsc --noEmit"] },
  { key: "R3", text: "Ожидает приёмки оператором CP2 (review → A2)", state: "review", paths: ["web/src/features/desk/sheets/entity-sheet-header.tsx"], requiredChecks: ["biome check"], testGuardPassed: true },
  { key: "R4", text: "Возвращена на доработку с падением test-guard (returned)", state: "returned", paths: ["web/src/features/task-timeline/task-timeline-parts.tsx"], requiredChecks: ["bun test"], testGuardPassed: false },
  { key: "R5", text: "Критерии плана изменились после сдачи (stale)", state: "stale", paths: ["web/src/lib/stream-items.ts"], requiredChecks: [] },
  { key: "R6", text: "Сдана на старой ревизии плана (resubmit)", state: "resubmit", paths: ["web/src/features/desk/sheets/sheet-labels.tsx"], requiredChecks: [] },
  { key: "R7", text: "Заблокирована зависимостью или отсутствием прав (blocked)", state: "blocked", paths: ["web/src/features/coordinator/chat-action-card-message.tsx"], requiredChecks: [] },
  { key: "R8", text: "Ещё не начата (missing)", state: "missing", paths: [], requiredChecks: [] },
];

export const ALL_PART_ACTIVE_RUNS: StreamEntity["runs"] = [
  { id: 99, part: "R2", branch: "feat/vrn-matrix-r2", base: "main", root: "/wt/r2" },
];

export const COORDINATOR_ACTION_CARDS: {
  caption: string;
  card: CoordinatorActionCardView;
  expiredReason?: string;
  isLatestTurn?: boolean;
}[] = [
  {
    caption: "pending (high risk)",
    card: makeActionCard({
      id: 1001,
      kind: "escalation_a3",
      status: "pending",
      risk_level: "high",
      task_key: "VRN-405",
      part_key: "R1",
      title: "Требуется A3-решение по исключению test-guard",
      summary: "Агент изменил фикстуру векторов URI вместе с тестом.",
      rationale: ["Затрагивает контрольный файл векторов", "Проходит все A0 проверки"],
      foil: "Альтернатива: вернуть задачу и отделить фикстуру в отдельный коммит.",
    }),
  },
  {
    caption: "veto_pending (A4 окно вето)",
    card: makeActionCard({
      id: 1002,
      kind: "gate_decision",
      status: "veto_pending",
      task_key: "VRN-406",
      title: "Автослияние VRN-406 в main (окно вето 30с)",
      summary: "Все проверки зелёные, конфликтов нет.",
      proposed_action: { gate: "A4", action: "merge_result", task_key: "VRN-406", sha: "a94c2e1" },
    }),
  },
  {
    caption: "edited (локализовано)",
    card: makeActionCard({
      id: 1004,
      kind: "plan_proposal",
      status: "edited",
      risk_level: "medium",
      task_key: "VRN-403",
      title: "Черновик плана изменён оператором",
      summary: "Сужен периметр путей до web/src/api/desk/.",
    }),
  },
  {
    caption: "superseded (локализовано)",
    card: makeActionCard({
      id: 1005,
      kind: "dispatch_batch",
      status: "superseded",
      task_key: "VRN-410",
      title: "Запуск волны заменён более новой карточкой",
      summary: "Состояние репозитория обновилось.",
    }),
  },
  {
    caption: "expired (409 conflict)",
    expiredReason: "Ревизия состояния изменилась (409 Conflict) — пересоберите карточку.",
    isLatestTurn: true,
    card: makeActionCard({
      id: 1006,
      kind: "unblock_conflict",
      status: "expired",
      risk_level: "medium",
      task_key: "VRN-407",
      title: "Пересборка конфликтующей ветки feat/vrn-407",
      summary: "Слитая ветка VRN-406 сдвинула HEAD main.",
    }),
  },
];

export const CONNECTION_CARDS: ConnectionCardItem[] = [
  {
    id: "conn-danger",
    badge: "VRN-409",
    title: "P0 · Параллельная правка stream-entity-row.tsx",
    subtitle: "Активное пересечение путей в работе",
    relationLabel: "Пересечение: web/src/features/desk/stream-entity-row.tsx (+1)",
    group: "conflict",
    tone: "danger",
    nodeKind: "task",
    onOpen: noop,
  },
  {
    id: "conn-warning",
    badge: "OOB",
    title: "Прямой коммит в main в обход harness",
    subtitle: "Обнаружен дрейф архитектуры",
    relationLabel: "Дрейф C4 · ui-desk",
    group: "conflict",
    tone: "warning",
    nodeKind: "diff",
    onOpen: noop,
  },
  {
    id: "conn-c4-ok",
    badge: "C4 · ui-desk",
    title: "Sliding Desk & Stream UI",
    subtitle: "web/src/features/desk/",
    relationLabel: "затрагивает компонент",
    group: "architecture",
    tone: "c4",
    nodeKind: "c4_component",
    c4Status: "verified",
    previewTail: ["ADR-0025", "openspec/specs/desk"],
    onOpen: noop,
  },
  {
    id: "conn-c4-missing",
    badge: "C4 · legacy-bridge",
    title: "Неподтверждённая связь C4 в коде",
    subtitle: "Нет соответствия в reflexion",
    relationLabel: "требует сверки",
    group: "architecture",
    tone: "c4",
    nodeKind: "c4_component",
    c4Status: "missing",
    onOpen: noop,
  },
  {
    id: "conn-adr",
    badge: "ADR-0025",
    title: "Философия ремесла Vernier — Без иллюзий и Quiet Precision",
    subtitle: "Принятое архитектурное решение",
    relationLabel: "регулируется решением",
    group: "architecture",
    tone: "success",
    nodeKind: "adr",
    inTrailIndex: 1,
    onOpen: noop,
  },
];

export const MATRIX_CLAIMS: ClaimView[] = [
  { id: "cl-1", statement: "Старый endpoint `/v1/charge` полностью удалён из `main`", claim_state: "contradicted", evidence: [] } as unknown as ClaimView,
  { id: "cl-2", statement: "Локальные переводы `TaskAttentionBadge` синхронизированы с 9 локалями", claim_state: "stale", evidence: [] } as unknown as ClaimView,
  { id: "cl-3", statement: "Дизайн-система поддерживает контраст WCAG AA во всех 12 темах", claim_state: "verified", evidence: [] } as unknown as ClaimView,
  { id: "cl-4", statement: "Таймлайн сохраняет позицию скролла при SSE-обновлении", claim_state: "unverified", evidence: [] } as unknown as ClaimView,
];

export const PASSPORT_CLEAN_SHEET: CommitFactSheet = {
  impact_eval: { impact_packages: ["web/src/api", "web/src/features/desk"], evaluated_packages: ["web/src/api", "web/src/features/desk"] },
} as unknown as CommitFactSheet;

export const PASSPORT_WARNINGS_SHEET: CommitFactSheet = {
  impact_eval: {
    impact_packages: ["web/src/api", "web/src/features/desk", "web/src/features/coordinator"],
    evaluated_packages: ["web/src/api"],
    unevaluated_packages: ["web/src/features/desk", "web/src/features/coordinator"],
  },
  unwired_exports: [{ file: "web/src/api/desk/card-status.ts", symbol: "resolveCardStatus", status: "unwired" }],
  claim_mismatches: [{ claim: "Все тесты прошли", detail: "2 пакета не покрыты eval" }],
  surface: { changes: [{ file: "web/src/lib/stream-items.ts", change: "signature_changed" }] },
  side_effects: [{ category: "network" }],
} as unknown as CommitFactSheet;
