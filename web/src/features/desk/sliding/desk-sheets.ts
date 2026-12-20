import { deskFileLabel, type DeskFileTarget } from "@/lib/nav-graph";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import { t } from "@/lib/i18n";

export type DeskSheet = (
  | { id: string; kind: "stream" }
  | { id: string; kind: "entity"; code: string }
  | { id: string; kind: "diff"; code: string }
  | { id: string; kind: "file"; source: DeskFileTarget }
  | { id: string; kind: "spec"; code: string }
  | { id: string; kind: "doc"; docQuery: string }
  | { id: string; kind: "c4"; nodeId: string }
  | { id: string; kind: "knowledge"; mode?: "catalog" | "search" | "zones" }
  | { id: string; kind: "today" }
) & {
  /** Sheet ID from which this sheet was opened (keeps spatial wires alive even from Connection Rail). */
  fromSheetId?: string;
};

const KNOWLEDGE_RESOURCE_PREFIX_RE = /^(?:vernier|viking):\/\/resources\/(?:git\/[^/\s]+|local)\/(.+)$/i;

export function normalizeKnowledgeDocQuery(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return "";
  const match = KNOWLEDGE_RESOURCE_PREFIX_RE.exec(trimmed);
  if (match && match[1]) {
    return match[1].replace(/^\/+/, "");
  }
  return trimmed;
}

export function isIndexedKnowledgeDocPath(raw: string): boolean {
  const rel = normalizeKnowledgeDocQuery(raw);
  if (!rel || rel.includes("://") || rel.startsWith("/") || rel.startsWith("~")) return false;
  if (rel.includes("\\") || rel.includes("?") || rel.includes("#")) return false;
  const segments = rel.split("/");
  if (segments.some((s) => !s || s === "." || s === ".." || s.startsWith("."))) return false;
  if (rel === "README.md" || rel === "openspec/architecture.yaml") return true;
  if (rel.startsWith("docs/") || rel.startsWith("openspec/specs/")) return true;
  if (rel.startsWith("openspec/changes/") && !rel.startsWith("openspec/changes/archive/")) {
    return true;
  }
  return false;
}

export function findKnowledgeDoc(docs: KnowledgeDoc[], query: string): KnowledgeDoc | undefined {
  if (docs.length === 0) return undefined;
  const q = normalizeKnowledgeDocQuery(query).toLowerCase();
  if (!q) return undefined;
  const exact = docs.find(
    (d) =>
      d.code.toLowerCase() === q ||
      d.id.toLowerCase() === q ||
      d.title.toLowerCase() === q ||
      (d.filePath ? d.filePath.toLowerCase() === q : false),
  );
  if (exact) return exact;
  const sub = docs.find(
    (d) =>
      d.code.toLowerCase().includes(q) ||
      d.title.toLowerCase().includes(q) ||
      q.includes(d.code.toLowerCase()) ||
      (d.filePath ? d.filePath.toLowerCase().includes(q) : false),
  );
  if (sub) return sub;
  if (
    q === "openspec/architecture.yaml" ||
    (!q.includes("/") && (q.includes("c4") || q.includes("container") || q.includes("architecture")))
  ) {
    const c4 = docs.find((d) => d.category === "c4");
    if (c4) return c4;
  }
  const slug = q.replace(/^openspec\/specs\//, "").replace(/\/spec\.md$/, "");
  if (slug && slug !== q) {
    const bySlug = docs.find(
      (d) => d.code.toLowerCase().includes(slug) || d.title.toLowerCase().includes(slug),
    );
    if (bySlug) return bySlug;
  }
  return undefined;
}

export function sheetClusterKey(sheet: DeskSheet): string | null {
  if (sheet.kind === "entity" || sheet.kind === "diff" || sheet.kind === "spec") {
    return sheet.code;
  }
  return null;
}

export function sheetShortLabel(sheet: DeskSheet): string {
  if (sheet.kind === "stream") return t("nav.stream");
  if (sheet.kind === "entity") return sheet.code;
  if (sheet.kind === "diff") return t("nav.diffShort", { code: sheet.code });
  if (sheet.kind === "file") return deskFileLabel(sheet.source);
  if (sheet.kind === "spec") return t("nav.planShort", { code: sheet.code });
  if (sheet.kind === "c4") return `C4 · ${sheet.nodeId}`;
  if (sheet.kind === "doc") {
    const normalized = normalizeKnowledgeDocQuery(sheet.docQuery) || sheet.docQuery;
    return normalized
      .replace(/^openspec\/specs\//, "")
      .replace(/\/spec\.md$/, "");
  }
  if (sheet.kind === "knowledge") return t("nav.knowledge");
  return t("nav.today");
}

export function sheetAccentClass(sheet: DeskSheet): string {
  if (sheet.kind === "diff") return "text-l1-fg";
  if (sheet.kind === "spec" || sheet.kind === "doc") return "text-l2-fg";
  if (sheet.kind === "c4") return "text-c4-fg";
  return "text-foreground";
}

export function defaultSheetWidth(kind: DeskSheet["kind"]): number {
  if (kind === "stream") return 352;
  if (kind === "knowledge") return 440;
  if (kind === "c4") return 680;
  if (kind === "diff") return 820;
  return 716;
}

export function wideSheetWidth(kind: DeskSheet["kind"]): number {
  if (kind === "stream") return 440;
  if (kind === "knowledge") return 540;
  if (kind === "c4") return 920;
  if (kind === "diff") return 1080;
  return 920;
}

export const SPINE_WIDTH = 44;
export const SHEET_GAP = 24;
export const GHOST_CHANNEL = 44;
export const TRACK_PAD = 16;
export const EXPANDED_SPINE_STEP = 38;
