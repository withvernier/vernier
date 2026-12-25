import { t } from "@/lib/i18n";
import type { DeskThreadLetter } from "@/lib/thread-tree";
import { taskKeyRegex } from "./task-prefix";

export interface KnowledgeMaintenanceLetterSource {
  sender?: string | null;
  senderKind?: DeskThreadLetter["senderKind"] | "system" | (string & {}) | null;
  channelLabel?: string | null;
  provenance?: {
    channel?: string | null;
    sender_kind?: string | null;
    ingress_principal_id?: string | null;
  } | null;
}

export interface KnowledgeMaintenanceTaskOptions {
  channelLabel?: string | null;
  senderKind?: string | null;
  sender?: string | null;
  letters?: readonly KnowledgeMaintenanceLetterSource[];
  title?: string | null;
}

const KNOWLEDGE_MAINTENANCE_SENDER = "system:knowledge";
const SYSTEM_SOURCE_TOKEN = "system";

export interface ParsedUnblockEntry {
  code?: string;
  title?: string;
  raw: string;
}

const LEADING_UNBLOCK_KEY_RE =
  /^([A-Z][A-Z0-9]{1,9}-[1-9][0-9]*)(?:\s*[·—:–]\s*(.+)|\s+-\s+(.+))?$/i;

export function parseUnblockEntry(
  raw: string,
  taskPrefix?: string,
): ParsedUnblockEntry {
  const trimmed = raw.trim();
  if (!trimmed) return { raw: trimmed };
  const leading = trimmed.match(LEADING_UNBLOCK_KEY_RE);
  if (leading?.[1]) {
    const title = (leading[2] ?? leading[3])?.trim() || undefined;
    return {
      code: leading[1].toUpperCase(),
      title,
      raw: trimmed,
    };
  }
  const inline = trimmed.match(taskKeyRegex(taskPrefix));
  if (inline?.[0]) {
    return {
      code: inline[0].toUpperCase(),
      raw: trimmed,
    };
  }
  return { raw: trimmed };
}

export function dedupeUnblocks(
  entries: string[],
  taskPrefix?: string,
): string[] {
  const byKey = new Map<string, string>();
  for (const raw of entries) {
    const entry = raw.trim();
    if (!entry) continue;
    const key = parseUnblockEntry(entry, taskPrefix).code ?? entry;
    const prev = byKey.get(key);
    if (!prev || entry.length > prev.length) {
      byKey.set(key, entry);
    }
  }
  return Array.from(byKey.values());
}

export function humanStateLabel(
  raw?: string | null,
  fallback?: string,
): string {
  const fb = fallback ?? t("state.inProgress");
  const s = (raw || "").trim().toLowerCase();
  if (!s) return fb;
  switch (s) {
    case "evidence_complete":
    case "done":
    case "completed":
    case "merged":
      return t("state.done");
    case "needs_plan":
      return t("state.needsPlan");
    case "plan_return":
    case "plan_returned":
      return t("state.planReturned");
    case "plan_pending":
    case "plan_review":
    case "awaiting_plan":
      return t("state.planReview");
    case "critical_renew":
    case "renew":
      return t("state.criticalRenew");
    case "critical_unauthorized":
    case "unauthorized":
      return t("state.criticalUnauthorized");
    case "critical_returned":
      return t("state.criticalReturned");
    case "in_progress":
    case "running":
    case "active":
    case "working":
    case "results_due":
    case "result_due":
    case "awaiting_results":
    case "awaiting_result":
    case "ready":
      return t("state.inProgress");
    case "plan_approved":
      return t("state.planApproved");
    case "awaiting_merge":
    case "merge_ready":
    case "merge_pending":
    case "merge_due":
    case "ready_to_merge":
      return t("state.awaitingMerge");
    case "checks_due":
    case "awaiting_checks":
      return t("state.awaitingChecks");
    case "review":
    case "review_pending":
    case "result_pending":
    case "pending":
      return t("state.waitingDecision");
    case "approved":
    case "accepted":
      return t("state.accepted");
    case "returned":
    case "changes_requested":
      return t("state.changesRequested");
    case "cancelled":
    case "canceled":
      return t("state.cancelled");
    case "dismissed":
      return t("state.dismissed");
    case "superseded":
      return t("state.superseded");
    case "closed":
      return t("state.closed");
    case "open":
    case "new":
    case "draft":
    case "queued":
      return t("state.open");
    case "blocked":
      return t("state.blocked");
    case "failed":
    case "error":
      return t("state.error");
    default:
      if (s.includes("result")) return t("state.inProgress");
      if (s.includes("review")) return t("state.inReview");
      if (s.includes("merge")) return t("state.awaitingMerge");
      if (s.includes("plan")) return t("state.needsPlan");
      return raw || fb;
  }
}

export function inferSystemArea(
  paths: string[],
  change?: string | null,
): string | undefined {
  if (change) {
    const clean = change.replace(/^openspec\/changes\//, "").split("/")[0];
    if (clean) return clean;
  }
  for (const rawPath of paths) {
    const p = rawPath.replaceAll("\\", "/");
    const m = p.match(/(?:^|\/)(?:internal|openspec\/specs)\/([^/]+)/);
    if (m?.[1]) return m[1];
    if (p.startsWith("web/src/features/coordinator/")) return "ui-hq";
    if (p.startsWith("web/src/api/") || p.startsWith("web/src/data/"))
      return "ui-api";
    if (
      p.startsWith("web/src/components/") ||
      p.startsWith("web/src/styles/") ||
      p.startsWith("web/src/types/") ||
      p.startsWith("web/src/lib/i18n/")
    ) {
      return "ui-kit";
    }
    if (p.startsWith("web/")) return "ui-desk";
  }
  return undefined;
}

function normalizeToken(value?: string | null): string {
  return (value ?? "").trim().toLowerCase();
}

function isKnowledgeMaintenanceSender(sender?: string | null): boolean {
  return normalizeToken(sender) === KNOWLEDGE_MAINTENANCE_SENDER;
}

function isExplicitSystemSource(
  channel?: string | null,
  senderKind?: string | null,
): boolean {
  return (
    normalizeToken(channel) === SYSTEM_SOURCE_TOKEN &&
    normalizeToken(senderKind) === SYSTEM_SOURCE_TOKEN
  );
}

function letterHasChannel(
  letter: KnowledgeMaintenanceLetterSource,
  expected: string,
): boolean {
  return (
    normalizeToken(letter.channelLabel) === expected ||
    normalizeToken(letter.provenance?.channel) === expected
  );
}

function letterHasSenderKind(
  letter: KnowledgeMaintenanceLetterSource,
  expected: string,
): boolean {
  return (
    normalizeToken(letter.senderKind) === expected ||
    normalizeToken(letter.provenance?.sender_kind) === expected
  );
}

function isKnowledgeMaintenanceLetter(
  letter: KnowledgeMaintenanceLetterSource,
): boolean {
  if (
    isKnowledgeMaintenanceSender(letter.sender) ||
    isKnowledgeMaintenanceSender(letter.provenance?.ingress_principal_id)
  ) {
    return true;
  }
  return (
    letterHasChannel(letter, SYSTEM_SOURCE_TOKEN) &&
    letterHasSenderKind(letter, SYSTEM_SOURCE_TOKEN)
  );
}

function hasSystemAgentSource(opts: KnowledgeMaintenanceTaskOptions): boolean {
  if (
    normalizeToken(opts.channelLabel) === SYSTEM_SOURCE_TOKEN &&
    normalizeToken(opts.senderKind) === "agent"
  ) {
    return true;
  }
  return Boolean(
    opts.letters?.some(
      (letter) =>
        letterHasChannel(letter, SYSTEM_SOURCE_TOKEN) &&
        letterHasSenderKind(letter, "agent") &&
        !letterHasSenderKind(letter, "human"),
    ),
  );
}

function hasCanonicalKnowledgeRefreshTitle(title?: string | null): boolean {
  const normalized = (title ?? "").trim().replace(/\s+/g, " ").toLowerCase();
  if (!normalized) return false;
  return (
    normalized.startsWith("обновить знания проекта") ||
    normalized.startsWith("update project knowledge")
  );
}

export function isKnowledgeMaintenanceTask(
  opts: KnowledgeMaintenanceTaskOptions,
): boolean {
  if (
    isKnowledgeMaintenanceSender(opts.sender) ||
    isExplicitSystemSource(opts.channelLabel, opts.senderKind)
  ) {
    return true;
  }
  if (opts.letters?.some(isKnowledgeMaintenanceLetter)) {
    return true;
  }
  return (
    hasSystemAgentSource(opts) && hasCanonicalKnowledgeRefreshTitle(opts.title)
  );
}
