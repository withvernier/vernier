import {
  type CoordinatorActionCardView,
  type CoordinatorChiefStatusResponse,
  type CoordinatorIntakeJobView,
  type CoordinatorStatusResponse,
  type DetectedRunner,
  type Dispatch,
} from "@/features/coordinator/types";
export function makeRunners(): DetectedRunner[] {
  return [
    {
      id: "codex",
      label: "Codex CLI",
      binary: "codex",
      available: true,
      hook_supported: true,
      hook_status: "ready",
      default: true,
      builtin: true,
      profile: {
        label: "Codex CLI",
        binary: "codex",
        args: ["exec", "--json"],
        parser: "codex_jsonl",
        prompt_mode: "stdin",
        enabled: true,
      },
    },
    {
      id: "claude",
      label: "Claude Code",
      binary: "claude",
      available: true,
      hook_supported: true,
      hook_status: "ready",
      default: false,
      builtin: true,
      profile: {
        label: "Claude Code",
        binary: "claude",
        args: ["-p", "--output-format", "stream-json"],
        parser: "claude_jsonl",
        prompt_mode: "stdin",
        enabled: true,
      },
    },
    {
      id: "agy",
      label: "Antigravity",
      binary: "agy",
      available: true,
      hook_supported: true,
      hook_status: "ready",
      default: false,
      builtin: true,
      profile: {
        label: "Antigravity",
        binary: "agy",
        args: ["-p"],
        parser: "claude_jsonl",
        prompt_mode: "stdin",
        enabled: true,
      },
    },
  ];
}

export function makeChiefStatus(): CoordinatorChiefStatusResponse {
  return {
    settings: {
      chief_enabled: true,
      chief_profile: "claude",
      intake_profile: "agy",
      coalesce_window_ms: 1500,
      max_turns_per_session: 12,
      intervention_budget_pct: 20,
      updated_at: "2026-12-16T18:00:00Z",
    },
    session: {
      id: 7,
      project_key: "local",
      profile_id: "claude",
      cli_session_id: "cli-sess-chief-99",
      status: "active",
      turn_count: 3,
      tokens_in: 4200,
      tokens_out: 1150,
      compaction_summary: "Проверены 2 активные ветки, конфликтов нет.",
      created_at: "2026-12-16T17:00:00Z",
      updated_at: "2026-12-16T18:00:00Z",
    },
    coalescer: {
      batches_flushed: 3,
      budget: {
        budget_pct: 20,
        cards_created: 2,
        deferred_count: 0,
        escalation_pct: 5,
        exceeded: false,
        processed_events: 10,
      },
      dropped_self_trigger: 0,
      events_collapsed: 2,
      events_ingested: 5,
      pending_events: 0,
      pending_unique: 0,
      suppressed_cooldown: 0,
      suppressed_quiet: 0,
    },
    card_counts: { pending: 2 },
    pending_cards: 2,
    state_digest: "digest-sha-v1",
    rev: 42,
  };
}

export function makeCard(
  overrides: Partial<CoordinatorActionCardView> = {},
): CoordinatorActionCardView {
  return {
    id: 11,
    turn_id: 3,
    kind: "dispatch_batch",
    priority: 1,
    risk_level: "high",
    confidentiality: "private",
    dedupe_key: "dispatch:VRN-389",
    state_digest: "digest-sha-v1",
    task_key: "VRN-389",
    part_key: "R1",
    title: "Запустить волну для VRN-389",
    summary: "Готов план R1 без пересечений по файлам.",
    rationale: [
      "План VRN-389 утверждён и свободен по allowed_paths",
      "Очередь воркеров свободна",
    ],
    proposed_action: { task_key: "VRN-389" },
    foil: "Одновременный запуск может увеличить нагрузку на локальный bun cache.",
    status: "pending",
    created_at: "2026-12-16T18:01:00Z",
    updated_at: "2026-12-16T18:01:00Z",
    ...overrides,
  };
}

export function makeIntakeJob(): CoordinatorIntakeJobView {
  return {
    id: 55,
    source_kind: "eml",
    source_ref: "mail-urgent-2026",
    source_blob_sha256: "abc123",
    input_digest: "def456",
    integrity: "sanitized",
    confidentiality: "private",
    chunk_count: 2,
    status: "completed",
    created_at: "2026-12-16T18:05:00Z",
    intake_brief: {
      chunk_count: 2,
      confidentiality: "private",
      integrity: "sanitized",
      intent: "bug_report",
      source_blob_sha256: "abc123",
      source_kind: "eml",
      source_ref: "mail-urgent-2026",
      suggested_task_key: "VRN-389",
      summary: "Оператор просит добавить кнопку Resume Dispatch в Штабе.",
      claims: [
        {
          statement: "Прерванные запуски должны восстанавливаться в 1 клик",
          polarity: "requirement",
          quote_span: { start: 0, end: 42 },
        },
      ],
      entities: ["coordinator-dispatch-list.tsx"],
      risk_signals: ["Внешнее письмо содержит вложение"],
    },
  };
}

export function makeResumableDispatch(
  overrides: Partial<Dispatch> = {},
): Dispatch {
  return {
    id: 301,
    task_key: "VRN-389",
    task_title: "UI Агента-Координатора",
    part_key: "R1",
    plan_version: 1,
    priority: 1,
    profile_id: "agy",
    provider_session_id: "conv-agy-resume-777",
    interrupted_by_restart: true,
    status: "stopped",
    paths: ["web/src/features/coordinator/"],
    created_at: "2026-12-16T17:30:00Z",
    updated_at: "2026-12-16T17:45:00Z",
    ...overrides,
  };
}

export function makeCoordStatus(
  dispatches: Dispatch[] = [],
): CoordinatorStatusResponse {
  return {
    mode: "suggest",
    max_parallel: 2,
    wave_budget: 8,
    wave_used: 1,
    default_profile: "codex",
    paused_by_breaker: false,
    rev: 42,
    active_count: 0,
    ready_count: 0,
    stalled_count: 0,
    dispatches,
    waiting: [],
    runners: makeRunners(),
  };
}
