import {
  getCoordinatorJournal,
  postCoordinatorJournal,
  postCoordinatorJournalDigest,
  postCoordinatorJournalPin,
} from "@/api/generated/desk";
import type {
  CoordinatorJournalDigestRequest,
  CoordinatorJournalEntryView,
  CoordinatorJournalListResponse,
  CoordinatorJournalNoteRequest,
} from "@/api/generated/model";
import { t } from "@/lib/i18n";
import type { DiceStatusVariant } from "./types";

export type CoordinatorJournalKind = "note" | "wave_summary" | "daily_digest" | "operator_note";

export type CoordinatorJournalEntry = Omit<CoordinatorJournalEntryView, "refs_json"> & {
  refs_json?: CoordinatorJournalEntryView["refs_json"] | Record<string, unknown>;
};
export type {
  CoordinatorJournalDigestRequest,
  CoordinatorJournalListResponse,
  CoordinatorJournalNoteRequest,
};

export interface JournalDayGroup {
  date: string;
  entries: CoordinatorJournalEntry[];
}

const KIND_META: Record<string, { label: string; variant: DiceStatusVariant }> = {
  daily_digest: { get label() { return t("coordinator.journalKindDailyDigest"); }, variant: "info" },
  wave_summary: { get label() { return t("coordinator.journalKindWaveSummary"); }, variant: "success" },
  note: { get label() { return t("coordinator.journalKindNote"); }, variant: "neutral" },
  operator_note: { get label() { return t("coordinator.journalKindOperatorNote"); }, variant: "warning" },
};

export function getJournalKindMeta(kind?: string | null): { label: string; variant: DiceStatusVariant } {
  const key = (kind || "").trim().toLowerCase();
  return KIND_META[key] ?? { label: key || t("coordinator.journalKindFallback"), variant: "neutral" };
}

export function extractJournalRefs(refs?: CoordinatorJournalEntry["refs_json"]): string[] {
  if (!refs) return [];
  const collected: string[] = [];
  if (Array.isArray(refs)) {
    for (const item of refs) {
      if (typeof item === "string" && item.trim()) collected.push(item.trim());
    }
  } else if (typeof refs === "object") {
    for (const val of Object.values(refs)) {
      if (typeof val === "string" && val.trim()) {
        collected.push(val.trim());
      } else if (Array.isArray(val)) {
        for (const item of val) {
          if (typeof item === "string" && item.trim()) collected.push(item.trim());
          else if (typeof item === "number") collected.push(`#${item}`);
        }
      }
    }
  }
  return Array.from(new Set(collected));
}

export function extractJournalFactChips(
  facts?: CoordinatorJournalEntry["facts_json"],
): Array<{ label: string; value: string }> {
  if (!facts || typeof facts !== "object") return [];
  const chips: Array<{ label: string; value: string }> = [];
  const pairs: Array<[string, string]> = [
    ["merged_tasks", t("coordinator.journalFactMerged")],
    ["l4_rollbacks", t("coordinator.journalFactRollbacks")],
    ["breaker_trips", "Breaker"],
    ["friction_clusters", t("coordinator.journalFactFriction")],
    ["card_decisions", t("coordinator.journalFactCards")],
    ["tokens_total", t("coordinator.journalFactTokens")],
  ];
  for (const [key, label] of pairs) {
    const raw = facts[key];
    if (typeof raw === "number" && Number.isFinite(raw)) chips.push({ label, value: String(raw) });
    else if (Array.isArray(raw) && raw.length > 0) chips.push({ label, value: String(raw.length) });
  }
  return chips;
}

export function filterJournalEntries(
  entries: CoordinatorJournalEntry[],
  opts: { pinnedOnly?: boolean; searchQuery?: string },
): CoordinatorJournalEntry[] {
  const q = (opts.searchQuery || "").trim().toLowerCase();
  return entries.filter((entry) => {
    if (opts.pinnedOnly && !entry.pinned) return false;
    if (!q) return true;
    const refsText = extractJournalRefs(entry.refs_json).join(" ").toLowerCase();
    return (
      (entry.title || "").toLowerCase().includes(q) ||
      (entry.body_markdown || "").toLowerCase().includes(q) ||
      (entry.entry_date || "").toLowerCase().includes(q) ||
      refsText.includes(q)
    );
  });
}

function parseTimestampMs(raw?: string | null): number | null {
  if (!raw) return null;
  const ms = Date.parse(raw);
  return Number.isFinite(ms) ? ms : null;
}

function resolveJournalEntryDayKey(entry: CoordinatorJournalEntry): string {
  const explicit = entry.entry_date?.trim();
  if (explicit) return explicit;
  const parsedMs = parseTimestampMs(entry.created_at);
  if (parsedMs !== null) {
    return new Date(parsedMs).toISOString().slice(0, 10);
  }
  const rawPrefix = entry.created_at?.trim().slice(0, 10);
  return rawPrefix || "";
}

export function groupJournalEntriesByDate(entries: CoordinatorJournalEntry[]): JournalDayGroup[] {
  const sorted = [...entries].sort((a, b) => {
    const dayA = resolveJournalEntryDayKey(a);
    const dayB = resolveJournalEntryDayKey(b);
    if (dayA !== dayB) {
      return dayB > dayA ? 1 : -1;
    }
    const aMs = parseTimestampMs(a.created_at);
    const bMs = parseTimestampMs(b.created_at);
    if (aMs !== null && bMs !== null) {
      if (bMs !== aMs) return bMs - aMs;
    } else if (aMs !== null || bMs !== null) {
      return bMs !== null ? 1 : -1;
    } else {
      const createdCmp = (b.created_at || "").localeCompare(a.created_at || "");
      if (createdCmp !== 0) return createdCmp;
    }
    return b.id - a.id;
  });
  const map = new Map<string, CoordinatorJournalEntry[]>();
  for (const entry of sorted) {
    const day = resolveJournalEntryDayKey(entry) || "Без даты";
    const bucket = map.get(day);
    if (bucket) bucket.push(entry);
    else map.set(day, [entry]);
  }
  return Array.from(map.entries()).map(([date, dayEntries]) => ({ date, entries: dayEntries }));
}

export async function fetchCoordinatorJournal(params?: {
  pinned?: boolean; kind?: string; q?: string; limit?: number;
}): Promise<CoordinatorJournalEntry[]> {
  const payload = await getCoordinatorJournal({
    ...(params?.pinned ? { pinned: true } : {}),
    ...(params?.kind ? { kind: params.kind } : {}),
    ...(params?.q?.trim() ? { q: params.q.trim() } : {}),
    ...(params?.limit ? { limit: params.limit } : {}),
  });
  if (Array.isArray(payload)) return payload;
  return Array.isArray(payload?.entries) ? payload.entries : [];
}

export async function createCoordinatorJournalNote(
  req: CoordinatorJournalNoteRequest,
): Promise<CoordinatorJournalEntry> {
  return postCoordinatorJournal({
    kind: "operator_note",
    title: req.title?.trim() || undefined,
    body_markdown: req.body_markdown.trim(),
    pinned: Boolean(req.pinned),
    entry_date: req.entry_date,
  });
}

export async function toggleCoordinatorJournalPin(
  id: number, pinned: boolean,
): Promise<CoordinatorJournalEntry> {
  return postCoordinatorJournalPin(id, { pinned });
}

export async function triggerCoordinatorJournalDigest(
  req?: CoordinatorJournalDigestRequest,
): Promise<CoordinatorJournalEntry> {
  return postCoordinatorJournalDigest(req ?? {});
}
