import type { KnowledgeDoc } from "@/data/mock-desk-types";
import type { DeskOverlayMode } from "@/features/desk/desk-overlay-stage";
import {
  findKnowledgeDoc,
  normalizeKnowledgeDocQuery,
  type DeskSheet,
} from "@/features/desk/sliding-desk";
import type { StreamEntity } from "@/lib/stream-items";

export function serializeSheetToOpenParam(sheet: DeskSheet): string | null {
  switch (sheet.kind) {
    case "entity":
      return `entity:${sheet.code}`;
    case "diff":
      return `diff:${sheet.code}`;
    case "spec":
      return `plan:${sheet.code}`;
    case "c4":
      return `c4:${sheet.nodeId}`;
    case "doc":
      return `doc:${sheet.docQuery}`;
    default:
      return null;
  }
}

export type HashDeepLinkTarget =
  | { kind: "task"; code: string; number: number }
  | { kind: "day" }
  | { kind: "chat" }
  | { kind: "coordinator"; tab?: "dispatches" | "runners" }
  | { kind: "msg"; id: number }
  | { kind: "review"; id: number };

export function parseHashDeepLink(hash: string): HashDeepLinkTarget | null {
  const raw = hash.trim().replace(/^#/, "").trim();
  if (!raw) return null;

  if (/^day$/i.test(raw)) {
    return { kind: "day" };
  }

  if (/^chat$/i.test(raw)) {
    return { kind: "chat" };
  }

  const coordMatch = raw.match(/^coordinator(?:\/(dispatches|runners))?$/i);
  if (coordMatch) {
    const rawTab = coordMatch[1]?.toLowerCase();
    return rawTab === "dispatches" || rawTab === "runners"
      ? { kind: "coordinator", tab: rawTab }
      : { kind: "coordinator" };
  }

  const taskMatch = raw.match(/^(?:task|vrn)-(\d+)$/i);
  if (taskMatch) {
    const num = Number(taskMatch[1]);
    if (Number.isFinite(num) && num > 0) {
      return { kind: "task", code: `VRN-${num}`, number: num };
    }
  }

  const msgMatch = raw.match(/^msg-(\d+)$/i);
  if (msgMatch) {
    const id = Number(msgMatch[1]);
    if (Number.isFinite(id) && id > 0) {
      return { kind: "msg", id };
    }
  }

  const reviewMatch = raw.match(/^review-(\d+)$/i);
  if (reviewMatch) {
    const id = Number(reviewMatch[1]);
    if (Number.isFinite(id) && id > 0) {
      return { kind: "review", id };
    }
  }

  return null;
}

function isTaskStreamEntity(entity: StreamEntity): boolean {
  const upper = entity.code.toUpperCase();
  if (upper.startsWith("MAIL-") || upper.startsWith("PROP-")) return false;
  if (entity.taskItem || entity.liveRef?.taskId) return true;
  return entity.kind === "work" || entity.kind === "group" || upper.startsWith("VRN-");
}

export function resolveHashDeepLinkEntity(
  target: HashDeepLinkTarget,
  entities: StreamEntity[],
): StreamEntity | null {
  if (target.kind === "day" || target.kind === "chat" || target.kind === "coordinator") return null;
  if (target.kind === "task") {
    const upper = target.code.toUpperCase();
    const taskEntities = entities.filter(isTaskStreamEntity);
    return (
      taskEntities.find((e) => e.code.toUpperCase() === upper) ??
      taskEntities.find((e) => e.number === target.number) ??
      null
    );
  }
  if (target.kind === "msg") {
    return (
      entities.find(
        (e) =>
          e.letters.some((l) => l.id === target.id) ||
          e.liveRef?.letterId === target.id ||
          e.inboxItem?.threadLetters?.some((l) => l.id === target.id) ||
          e.inboxItem?.messages?.some(
            (m) => m.id === String(target.id) || m.id === `msg-${target.id}`,
          ) ||
          e.code === `MAIL-${target.id}` ||
          e.id === `msg-${target.id}`,
      ) ?? null
    );
  }
  if (target.kind === "review") {
    return (
      entities.find(
        (e) =>
          e.history.some((h) => h.id === target.id) ||
          e.liveRef?.requestId === target.id ||
          e.reviewItem?.requestId === target.id ||
          e.reviewItem?.id === `rev-${target.id}` ||
          e.reviewItem?.id === `review-${target.id}` ||
          e.parts.some((p) => p.requestId === target.id) ||
          e.inboxItem?.id === `live-req-${target.id}` ||
          e.id === `review-${target.id}` ||
          e.id === `rev-${target.id}`,
      ) ?? null
    );
  }
  return null;
}

function canonicalizeDocSheet(query: string, docs: KnowledgeDoc[]): DeskSheet {
  const normalized = normalizeKnowledgeDocQuery(query) || query;
  const canonical = findKnowledgeDoc(docs, normalized)?.code ?? normalized;
  return { id: `doc:${canonical.toLowerCase()}`, kind: "doc", docQuery: canonical };
}

export function parseDeepLinkOpenParam(docs: KnowledgeDoc[] = []): DeskSheet | null {
  if (typeof window === "undefined") return null;
  const raw = new URLSearchParams(window.location.search).get("open")?.trim();
  if (!raw) return null;
  const colonIdx = raw.indexOf(":");
  if (colonIdx < 0) {
    const lower = raw.toLowerCase();
    if (lower === "c4") {
      return canonicalizeDocSheet("C4 · Container Map", docs);
    }
    if (lower === "coordinator") {
      return null;
    }
    if (/^adr-\d{3,4}$/i.test(raw)) {
      return canonicalizeDocSheet(raw.toUpperCase(), docs);
    }
    if (/^vrn-\d+$/i.test(raw)) {
      const code = raw.toUpperCase();
      return { id: `entity:${code}`, kind: "entity", code };
    }
    return canonicalizeDocSheet(raw, docs);
  }
  const prefix = raw.slice(0, colonIdx).toLowerCase();
  const value = raw.slice(colonIdx + 1).trim();
  if (!value) return null;
  if (prefix === "c4") {
    return { id: `c4:${value}`, kind: "c4", nodeId: value };
  }
  if (prefix === "adr") {
    return canonicalizeDocSheet(value.toUpperCase(), docs);
  }
  if (prefix === "spec") {
    const rawQuery = value.includes("/")
      ? value
      : `openspec/specs/${value}/spec.md`;
    const canonical =
      findKnowledgeDoc(docs, rawQuery)?.code ??
      findKnowledgeDoc(docs, value)?.code ??
      rawQuery;
    return { id: `doc:${canonical.toLowerCase()}`, kind: "doc", docQuery: canonical };
  }
  if (prefix === "doc") {
    return canonicalizeDocSheet(value, docs);
  }
  if (prefix === "diff") {
    const code = value.toUpperCase();
    return { id: `diff:${code}`, kind: "diff", code };
  }
  if (prefix === "plan") {
    const code = value.toUpperCase();
    return { id: `spec:${code}`, kind: "spec", code };
  }
  if (prefix === "entity" || prefix === "task") {
    const code = value.toUpperCase();
    return { id: `entity:${code}`, kind: "entity", code };
  }
  return null;
}

export function isCoordinatorOpenParam(): boolean {
  if (typeof window === "undefined") return false;
  return new URLSearchParams(window.location.search).get("open")?.trim().toLowerCase() === "coordinator";
}

export function parseInitialOverlayDeepLink(): DeskOverlayMode {
  if (typeof window === "undefined") return null;
  if (isCoordinatorOpenParam()) return { kind: "coordinator" };
  const target = parseHashDeepLink(window.location.hash);
  if (target?.kind === "coordinator") {
    return { kind: "coordinator", tab: target.tab };
  }
  if (target?.kind === "day") {
    return { kind: "today" };
  }
  if (target?.kind === "chat") {
    return { kind: "chat" };
  }
  return null;
}

export function clearOverlayDeepLinkHash(): void {
  if (typeof window === "undefined") return;
  const hash = window.location.hash.trim();
  if (!/^#(?:day|chat|coordinator(?:\/(?:dispatches|runners))?)$/i.test(hash)) return;
  try {
    window.history.replaceState(
      window.history.state,
      "",
      `${window.location.pathname}${window.location.search}`,
    );
  } catch {}
}
