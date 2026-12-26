import type {
  DeskInboxItem,
  DeskInputCheck,
  DeskItemRef,
  DeskOpenSpecFile,
  DeskResultRisk,
  DeskReviewItem,
  DeskTaskItem,
  DeskTaskPart,
  DeskTaskRun,
} from "@/api/use-desk-data";
import type {
  DeskOobCommit,
  DeskSessionMode,
  RiskLevel,
  TypedEvidenceCard,
} from "@/data/mock-desk-types";
import type { DecisionLevel } from "@/lib/color-coding";
import { t } from "@/lib/i18n";
import type { DeskThreadLetter, LetterDiscrepancy } from "@/lib/thread-tree";

import type { TaskActionability } from "@/api/desk/actionability";
import { isMergeBlocked, resolveCardStatus } from "@/api/desk/card-status";
import { humanStateLabel } from "./stream-entities";

export { buildStreamEntities, humanStateLabel } from "./stream-entities";

export interface StreamEntity {
  id: string;
  code: string;
  number: number;
  title: string;
  kind: "work" | "group" | "merge" | "question" | "review";
  level: DecisionLevel;
  risk: RiskLevel;
  riskReason: string;
  /** Origin of thread: internal CTX task vs external human colleague vs external AI */
  origin: "internal" | "external_human" | "external_ai";
  channelLabel?: string;
  senderKind?: string;
  suggestedTaskId?: string;
  auditFindings?: string[];
  quarantined?: boolean;
  resultRisk?: DeskResultRisk;
  systemArea?: string;
  isKnowledgeMaintenance?: boolean;
  authorityTag?: string;
  discrepancy?: LetterDiscrepancy;
  typedEvidenceCards?: TypedEvidenceCard[];
  oobCommit?: DeskOobCommit;
  sessionMode?: DeskSessionMode;
  /** True when awaiting human decision (L1/L2/L3/L4) */
  isPending: boolean;
  /** Decision/task status label & variant */
  state: string;
  closedStatus?: string | null;
  closedReason?: string | null;
  verdict?: string | null;
  unread: boolean;
  time: string;
  author: string;
  summary: string;
  branch: string;
  sha?: string;
  part?: string;
  parentTaskId: string | null;
  supersededBy?: string | null;
  lastActivityAt?: string;
  paths: string[];
  unblocks: string[];
  openspecChange?: string | null;
  openspecFiles: DeskOpenSpecFile[];
  parts: DeskTaskPart[];
  runs: DeskTaskRun[];
  inputChecks: DeskInputCheck[];
  history: DeskTaskItem["history"];
  letters: DeskThreadLetter[];
  timeline: DeskInboxItem["timeline"];
  markdownBody: string;
  liveRef?: DeskItemRef;
  /** Original references for mutations */
  inboxItem?: DeskInboxItem;
  /** Compatible pending merge items for this task when >= 2 branches can merge together */
  pendingMergeItems?: DeskInboxItem[];
  taskItem?: DeskTaskItem;
  reviewItem?: DeskReviewItem;
  /** True if entity belongs to active threads lens */
  hasConversation: boolean;
  /** True if entity has diff / OpenSpec / evidence to inspect in inline Дифф tab */
  hasDiff: boolean;
}

const PLAN_REVIEW_STATES = new Set(["plan_review", "plan_pending", "awaiting_plan"]);

export function isPlanReviewEntity(
  entity: StreamEntity,
  context: "pending-decision" | "stream-row" = "pending-decision",
): boolean {
  if (PLAN_REVIEW_STATES.has(entity.state.trim().toLowerCase())) return true;
  const ref = entity.liveRef;
  if (
    (context === "stream-row" || entity.isPending) &&
    ref?.requestId &&
    !ref.partKey &&
    !ref.merge &&
    !ref.critical &&
    !ref.options?.length
  ) {
    return true;
  }
  return context === "pending-decision" && !entity.part && !ref?.partKey;
}

export function entityBucket(e: StreamEntity): 0 | 1 | 2 | 3 {
  if (e.closedStatus || e.state === "dismissed") return 3;
  if (e.kind === "group") return 1;
  if (e.isPending) return 0;
  if (e.state === "evidence_complete" || e.state === "done") return 2;
  return 0;
}

export function parsePriorityPrefix(title: string): {
  priority?: "P0" | "P1" | "P2" | "P3";
  cleanTitle: string;
} {
  const m = title.match(/^\s*(P[0-3])\s*[·:\-–—]\s*(.+)$/);
  if (!m) return { cleanTitle: title };
  return {
    priority: m[1] as "P0" | "P1" | "P2" | "P3",
    cleanTitle: m[2].trim(),
  };
}

const COMPLETED_CLOSED_STATUSES = new Set(["done", "completed", "merged"]);

function isExcludedClosedChild(e: StreamEntity): boolean {
  const closed = (e.closedStatus ?? "").trim().toLowerCase();
  return closed.length > 0 && !COMPLETED_CLOSED_STATUSES.has(closed);
}

function isCompletedGroupChild(e: StreamEntity): boolean {
  const closed = (e.closedStatus ?? "").trim().toLowerCase();
  if (COMPLETED_CLOSED_STATUSES.has(closed)) return true;
  const state = e.state.trim().toLowerCase();
  return (
    state === "evidence_complete" ||
    state === "done" ||
    state === "completed" ||
    state === "merged"
  );
}

export function entityStateMeta(
  e: StreamEntity,
  actionability?: TaskActionability,
): {
  label: string;
  variant: "success" | "warning" | "danger" | "info" | "neutral";
} {
  const spec = resolveCardStatus(e, humanStateLabel, actionability);
  return { label: spec.label, variant: spec.variant };
}

export { isMergeBlocked };

export function computeEntityProgress(
  entity: StreamEntity,
  all: StreamEntity[],
): { done: number; total: number; percent: number } | null {
  if (entity.kind === "group" && entity.taskItem) {
    const kids = all.filter(
      (e) =>
        e.parentTaskId === entity.taskItem!.id && !isExcludedClosedChild(e),
    );
    if (kids.length === 0) return null;
    const done = kids.filter(isCompletedGroupChild).length;
    return {
      done,
      total: kids.length,
      percent: Math.round((done / kids.length) * 100),
    };
  }
  if (entity.parts.length > 0) {
    const done = entity.parts.filter(
      (p) =>
        p.state === "accepted" ||
        p.state === "approve" ||
        p.state === "approved",
    ).length;
    return {
      done,
      total: entity.parts.length,
      percent: Math.round((done / entity.parts.length) * 100),
    };
  }
  return null;
}

function deepDataEqual(a: unknown, b: unknown): boolean {
  if (Object.is(a, b)) return true;
  if (
    typeof a !== "object" ||
    typeof b !== "object" ||
    a === null ||
    b === null
  ) {
    return false;
  }
  if (Array.isArray(a)) {
    if (!Array.isArray(b) || a.length !== b.length) return false;
    for (let i = 0; i < a.length; i += 1) {
      if (!deepDataEqual(a[i], b[i])) return false;
    }
    return true;
  }
  if (Array.isArray(b)) return false;
  if (a instanceof Date || b instanceof Date) {
    return (
      a instanceof Date && b instanceof Date && a.getTime() === b.getTime()
    );
  }
  const objA = a as Record<string, unknown>;
  const objB = b as Record<string, unknown>;
  const keysA = Object.keys(objA);
  const keysB = Object.keys(objB);
  if (keysA.length !== keysB.length) return false;
  for (let i = 0; i < keysA.length; i += 1) {
    const key = keysA[i];
    if (!Object.hasOwn(objB, key)) return false;
    if (!deepDataEqual(objA[key], objB[key])) return false;
  }
  return true;
}

const ARCHIVED_ENTITY_STATES = new Set([
  "dismissed",
  "cancelled",
  "superseded",
  "closed",
  "done",
  "completed",
  "merged",
  "evidence_complete",
]);

function isClosedOrArchivedEntity(entity: StreamEntity): boolean {
  if (entity.isPending) return false;
  if (entity.pendingMergeItems && entity.pendingMergeItems.length > 0) {
    return false;
  }
  const closed = entity.closedStatus?.trim().toLowerCase() ?? "";
  if (closed.length > 0) return true;
  return ARCHIVED_ENTITY_STATES.has(entity.state.trim().toLowerCase());
}

function isSameClosedEntity(prev: StreamEntity, next: StreamEntity): boolean {
  if (
    prev.number !== next.number ||
    prev.kind !== next.kind ||
    prev.level !== next.level ||
    prev.risk !== next.risk ||
    prev.origin !== next.origin ||
    prev.time !== next.time ||
    prev.author !== next.author ||
    prev.branch !== next.branch ||
    prev.part !== next.part ||
    prev.parentTaskId !== next.parentTaskId ||
    prev.closedReason !== next.closedReason ||
    prev.supersededBy !== next.supersededBy ||
    prev.openspecChange !== next.openspecChange ||
    prev.hasConversation !== next.hasConversation ||
    prev.hasDiff !== next.hasDiff ||
    prev.markdownBody !== next.markdownBody ||
    prev.paths.length !== next.paths.length ||
    prev.unblocks.length !== next.unblocks.length ||
    prev.inputChecks.length !== next.inputChecks.length ||
    prev.openspecFiles.length !== next.openspecFiles.length ||
    prev.timeline.length !== next.timeline.length ||
    prev.inboxItem?.id !== next.inboxItem?.id ||
    prev.reviewItem?.id !== next.reviewItem?.id ||
    prev.reviewItem?.rev !== next.reviewItem?.rev ||
    prev.reviewItem?.state !== next.reviewItem?.state ||
    prev.liveRef?.requestId !== next.liveRef?.requestId ||
    prev.liveRef?.letterId !== next.liveRef?.letterId ||
    prev.oobCommit?.id !== next.oobCommit?.id ||
    prev.oobCommit?.status !== next.oobCommit?.status ||
    prev.resultRisk?.tier !== next.resultRisk?.tier
  ) {
    return false;
  }
  const letterCount = prev.letters.length;
  if (letterCount > 0) {
    const prevLast = prev.letters[letterCount - 1];
    const nextLast = next.letters[letterCount - 1];
    if (
      prevLast.id !== nextLast.id ||
      prevLast.createdAt !== nextLast.createdAt ||
      prevLast.status !== nextLast.status ||
      prevLast.answer !== nextLast.answer
    ) {
      return false;
    }
  }
  const historyCount = prev.history.length;
  if (historyCount > 0) {
    const prevFirst = prev.history[0];
    const nextFirst = next.history[0];
    if (
      prevFirst.id !== nextFirst.id ||
      prevFirst.decision !== nextFirst.decision ||
      prevFirst.commitSha !== nextFirst.commitSha
    ) {
      return false;
    }
  }
  return true;
}

function isSameStreamEntity(prev: StreamEntity, next: StreamEntity): boolean {
  if (prev === next) return true;
  if (
    prev.id !== next.id ||
    prev.code !== next.code ||
    prev.state !== next.state ||
    prev.isPending !== next.isPending ||
    prev.unread !== next.unread ||
    prev.title !== next.title ||
    prev.summary !== next.summary ||
    prev.sha !== next.sha ||
    prev.lastActivityAt !== next.lastActivityAt ||
    prev.closedStatus !== next.closedStatus ||
    prev.verdict !== next.verdict ||
    prev.letters.length !== next.letters.length ||
    prev.parts.length !== next.parts.length ||
    prev.runs.length !== next.runs.length ||
    prev.history.length !== next.history.length
  ) {
    return false;
  }
  if (isClosedOrArchivedEntity(prev) && isClosedOrArchivedEntity(next)) {
    return isSameClosedEntity(prev, next);
  }
  return deepDataEqual(prev, next);
}

/**
 * Reuses previous StreamEntity object references for unchanged items by code,
 * returning `prev` itself when length, order, and every entity match.
 */
export function reuseUnchangedEntities(
  prev: StreamEntity[],
  next: StreamEntity[],
): StreamEntity[] {
  if (prev === next) return prev;
  if (prev.length === 0) return next;
  let prevByCode: Map<string, StreamEntity> | null = null;
  let allSameInOrder = prev.length === next.length;
  let anyReused = false;
  const merged = new Array<StreamEntity>(next.length);
  for (let i = 0; i < next.length; i += 1) {
    const candidate = next[i];
    let existing: StreamEntity | undefined;
    if (i < prev.length && prev[i].code === candidate.code) {
      existing = prev[i];
    } else {
      if (prevByCode === null) {
        prevByCode = new Map<string, StreamEntity>();
        for (const item of prev) {
          prevByCode.set(item.code, item);
        }
      }
      existing = prevByCode.get(candidate.code);
    }
    if (existing && isSameStreamEntity(existing, candidate)) {
      merged[i] = existing;
      anyReused = true;
      if (allSameInOrder && prev[i] !== existing) {
        allSameInOrder = false;
      }
    } else {
      merged[i] = candidate;
      allSameInOrder = false;
    }
  }
  if (allSameInOrder) return prev;
  return anyReused ? merged : next;
}
