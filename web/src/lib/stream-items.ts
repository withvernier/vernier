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
  taskItem?: DeskTaskItem;
  reviewItem?: DeskReviewItem;
  /** True if entity belongs to active threads lens */
  hasConversation: boolean;
  /** True if entity has diff / OpenSpec / evidence to inspect in inline Дифф tab */
  hasDiff: boolean;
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

export function entityStateMeta(e: StreamEntity): {
  label: string;
  variant: "success" | "warning" | "danger" | "info" | "neutral";
} {
  if (e.closedStatus) {
    return {
      label: e.closedStatus === "superseded" ? t("state.superseded") : t("state.closed"),
      variant: "neutral",
    };
  }
  if (e.kind === "group") return { label: t("state.group"), variant: "neutral" };
  if (e.isPending) {
    if (e.level === "L4") return { label: t("state.toMerge"), variant: "success" };
    if (e.level === "L3") return { label: t("state.criticalL3"), variant: "danger" };
    if (e.level === "L1") return { label: t("state.awaitingAnswer"), variant: "info" };
    return { label: t("state.waitingDecision"), variant: "warning" };
  }
  if (e.state === "evidence_complete" || e.state === "done") {
    return { label: t("state.done"), variant: "success" };
  }
  if (e.state === "needs_plan")
    return { label: t("state.needsPlan"), variant: "warning" };
  if (e.state.includes("review")) return { label: t("state.inReview"), variant: "info" };
  if (e.state === "dismissed") return { label: t("state.dismissed"), variant: "neutral" };
  return { label: humanStateLabel(e.state, t("state.inProgress")), variant: "info" };
}

export function computeEntityProgress(
  entity: StreamEntity,
  all: StreamEntity[],
): { done: number; total: number; percent: number } | null {
  if (entity.kind === "group" && entity.taskItem) {
    const kids = all.filter(
      (e) => e.parentTaskId === entity.taskItem!.id && !e.closedStatus,
    );
    if (kids.length === 0) return null;
    const done = kids.filter(
      (k) => k.state === "evidence_complete" || k.state === "done",
    ).length;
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
