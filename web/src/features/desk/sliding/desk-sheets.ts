import {
  deskFileLabel,
  isIndexedKnowledgeDocPath,
  normalizeKnowledgeDocQuery,
  type DeskFileTarget,
} from "@/lib/nav-graph";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import { t } from "@/lib/i18n";

export { isIndexedKnowledgeDocPath, normalizeKnowledgeDocQuery } from "@/lib/nav-graph";

export type DeskSheet = (
  | { id: string; kind: "stream" }
  | { id: string; kind: "entity"; code: string }
  | { id: string; kind: "diff"; code: string }
  | { id: string; kind: "file"; source: DeskFileTarget }
  | { id: string; kind: "spec"; code: string }
  | { id: string; kind: "doc"; docQuery: string }
  | { id: string; kind: "c4"; nodeId: string }
  | { id: string; kind: "knowledge"; mode?: "catalog" | "search" | "zones" }
) & {
  /** Sheet ID from which this sheet was opened (keeps spatial wires alive even from Connection Rail). */
  fromSheetId?: string;
};

function findExactSpecByPath(docs: KnowledgeDoc[], q: string): KnowledgeDoc | undefined {
  const specPathMatch = q.match(/^openspec\/specs\/([^/]+)(?:\/spec\.md)?$/);
  if (!specPathMatch) return undefined;
  const slug = specPathMatch[1];
  const specDir = `openspec/specs/${slug}`;
  const specFile = `${specDir}/spec.md`;
  return docs.find(
    (d) =>
      d.category === "spec" &&
      (d.code.toLowerCase() === specFile ||
        d.code.toLowerCase() === specDir ||
        d.code.toLowerCase() === slug ||
        d.filePath?.toLowerCase() === specFile),
  );
}

export function findKnowledgeDoc(docs: KnowledgeDoc[], query: string): KnowledgeDoc | undefined {
  if (docs.length === 0) return undefined;
  const normalized = normalizeKnowledgeDocQuery(query);
  const q = normalized.toLowerCase();
  if (!q) return undefined;

  const exactByKey = docs.find(
    (d) =>
      d.code.toLowerCase() === q ||
      d.id.toLowerCase() === q ||
      (d.filePath ? d.filePath.toLowerCase() === q : false),
  );
  if (exactByKey) return exactByKey;

  if (isIndexedKnowledgeDocPath(normalized)) {
    if (q === "openspec/architecture.yaml") {
      return docs.find((d) => d.category === "c4");
    }
    return findExactSpecByPath(docs, q);
  }

  const exactByTitle = docs.find((d) => d.title.toLowerCase() === q);
  if (exactByTitle) return exactByTitle;

  const sub = docs.find(
    (d) =>
      d.code.toLowerCase().includes(q) ||
      d.title.toLowerCase().includes(q) ||
      q.includes(d.code.toLowerCase()) ||
      (d.filePath ? d.filePath.toLowerCase().includes(q) : false),
  );
  if (sub) return sub;

  if (!q.includes("/") && (q.includes("c4") || q.includes("container") || q.includes("architecture"))) {
    const c4 = docs.find((d) => d.category === "c4");
    if (c4) return c4;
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
  return t("nav.knowledge");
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
