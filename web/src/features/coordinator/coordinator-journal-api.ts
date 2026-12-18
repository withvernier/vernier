import deskFetch from "@/api/mutator";
import { t } from "@/lib/i18n";
import type { DiceStatusVariant } from "./types";

export type CoordinatorJournalKind = "note" | "wave_summary" | "daily_digest" | "operator_note";

export interface CoordinatorJournalEntry {
  id: number;
  entry_date: string;
  kind: CoordinatorJournalKind | string;
  title: string;
  body_markdown: string;
  facts_json?: Record<string, unknown> | null;
  refs_json?: string[] | Record<string, unknown> | null;
  skill_sha?: string | null;
  turn_id?: number | null;
  confidentiality?: string;
  pinned: boolean;
  created_at: string;
  updated_at?: string;
}

export interface CoordinatorJournalListResponse {
  entries: CoordinatorJournalEntry[];
  total?: number;
}

export interface CoordinatorJournalNoteRequest {
  title?: string;
  body_markdown: string;
  pinned?: boolean;
  entry_date?: string;
  kind?: "operator_note";
}

export interface CoordinatorJournalDigestRequest {
  entry_date?: string;
  kind?: "daily_digest" | "wave_summary";
}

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

export function groupJournalEntriesByDate(entries: CoordinatorJournalEntry[]): JournalDayGroup[] {
  const sorted = [...entries].sort((a, b) => {
    const dateCmp = (b.entry_date || "").localeCompare(a.entry_date || "");
    if (dateCmp !== 0) return dateCmp;
    const createdCmp = (b.created_at || "").localeCompare(a.created_at || "");
    return createdCmp !== 0 ? createdCmp : b.id - a.id;
  });
  const map = new Map<string, CoordinatorJournalEntry[]>();
  for (const entry of sorted) {
    const day = (entry.entry_date || entry.created_at?.slice(0, 10) || "Без даты").trim();
    const bucket = map.get(day);
    if (bucket) bucket.push(entry);
    else map.set(day, [entry]);
  }
  return Array.from(map.entries()).map(([date, dayEntries]) => ({ date, entries: dayEntries }));
}

export async function fetchCoordinatorJournal(params?: {
  pinned?: boolean; kind?: string; q?: string; limit?: number;
}): Promise<CoordinatorJournalEntry[]> {
  const sp = new URLSearchParams();
  if (params?.pinned) sp.set("pinned", "true");
  if (params?.kind) sp.set("kind", params.kind);
  if (params?.q?.trim()) sp.set("q", params.q.trim());
  if (params?.limit) sp.set("limit", String(params.limit));
  const qs = sp.toString();
  const payload = await deskFetch<CoordinatorJournalListResponse | CoordinatorJournalEntry[]>(
    `/api/coordinator/journal${qs ? `?${qs}` : ""}`,
  );
  if (Array.isArray(payload)) return payload;
  return Array.isArray(payload?.entries) ? payload.entries : [];
}

export async function createCoordinatorJournalNote(
  req: CoordinatorJournalNoteRequest,
): Promise<CoordinatorJournalEntry> {
  return deskFetch<CoordinatorJournalEntry>("/api/coordinator/journal", {
    method: "POST",
    body: JSON.stringify({
      kind: "operator_note",
      title: req.title?.trim() || undefined,
      body_markdown: req.body_markdown.trim(),
      pinned: Boolean(req.pinned),
      entry_date: req.entry_date,
    }),
  });
}

export async function toggleCoordinatorJournalPin(
  id: number, pinned: boolean,
): Promise<CoordinatorJournalEntry> {
  return deskFetch<CoordinatorJournalEntry>(`/api/coordinator/journal/${id}/pin`, {
    method: "POST",
    body: JSON.stringify({ pinned }),
  });
}

export async function triggerCoordinatorJournalDigest(
  req?: CoordinatorJournalDigestRequest,
): Promise<CoordinatorJournalEntry> {
  return deskFetch<CoordinatorJournalEntry>("/api/coordinator/journal/digest", {
    method: "POST",
    body: JSON.stringify(req ?? {}),
  });
}
