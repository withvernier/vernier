import type { PlanCheck } from "@/api/generated/model";
import type { C4Node, KnowledgeDoc, MockDiffFile } from "@/data/mock-desk-types";
import type { StreamEntity } from "@/lib/stream-items";
import type { AnnotatedDiffFile, EntityBlastRadius } from "./types";

const GENERATED_RE =
  /(\.sql\.go$|(^|\/)(dbgen|generated|internal\/desk\/ui)\/|(^|\/)(openapi\.json|bun\.lockb?|go\.sum|package-lock\.json|yarn\.lock|pnpm-lock\.yaml)$|\.min\.[^/]+$)/i;

export function isGeneratedDiffPath(filePath: string): boolean {
  const clean = filePath.replace(/^(\.\/)+/, "").replace(/^\/+/, "");
  return GENERATED_RE.test(clean);
}
const CRITICAL_RE = /(security|hook|sql\/|migrations|writecheck|taint|principal|eval|merge|architecture\.yaml)/i;
const TEST_RE = /(_test\.go$|\.test\.tsx?$|\.spec\.tsx?$|^e2e\/)/i;
const ACCEPTED_PART_STATES = new Set([
  "accepted",
  "approve",
  "approved",
  "merged",
  "done",
  "completed",
  "evidence_complete",
]);
const CLOSED_ENTITY_STATES = new Set([
  "evidence_complete",
  "done",
  "completed",
  "approved",
  "closed",
  "cancelled",
  "canceled",
  "superseded",
  "merged",
  "dismissed",
]);
const RESOLVED_OOB_STATUSES = new Set([
  "acknowledged",
  "dismissed",
  "resolved",
]);
const PENDING_MERGE_STATES = new Set([
  "merge_due",
  "awaiting_merge",
  "merge_ready",
  "merge_pending",
  "ready_to_merge",
]);

function normalizePath(p: string): string {
  return p.replace(/^\.\//, "").trim();
}

export function isAcceptedPartState(state?: string | null): boolean {
  return ACCEPTED_PART_STATES.has((state ?? "").trim().toLowerCase());
}

function isPendingMergeEntity(e: StreamEntity): boolean {
  const state = (e.state ?? "").trim().toLowerCase();
  return (
    e.kind === "merge" ||
    e.level === "L4" ||
    Boolean(e.liveRef?.merge) ||
    PENDING_MERGE_STATES.has(state)
  );
}

export function extractC4Nodes(docs: KnowledgeDoc[]): C4Node[] {
  const out: C4Node[] = [];
  const seen = new Set<string>();
  for (const d of docs) {
    for (const n of d.c4Nodes ?? []) {
      if (!seen.has(n.id)) {
        seen.add(n.id);
        out.push(n);
      }
    }
  }
  return out;
}

export function pathsOverlap(p1: string, p2: string): boolean {
  const a = p1.replace(/^\.\//, "").trim();
  const b = p2.replace(/^\.\//, "").trim();
  if (!a || !b) return false;
  if (a === b) return true;
  if (a.endsWith("/") && b.startsWith(a)) return true;
  if (b.endsWith("/") && a.startsWith(b)) return true;
  return false;
}

export function collectEntityPaths(e: StreamEntity): string[] {
  const set = new Set<string>();
  const hasParts = e.parts.length > 0;
  const activeParts = hasParts
    ? e.parts.filter((part) => !isAcceptedPartState(part.state))
    : [];
  const keepAcceptedForPendingMerge =
    hasParts && activeParts.length === 0 && isPendingMergeEntity(e);

  const activePartNorms = new Set<string>();
  const acceptedOnlyNorms = new Set<string>();
  if (hasParts && !keepAcceptedForPendingMerge) {
    for (const part of activeParts) {
      for (const p of part.paths ?? []) {
        const norm = normalizePath(p);
        if (norm) activePartNorms.add(norm);
      }
    }
    for (const part of e.parts) {
      if (!isAcceptedPartState(part.state)) continue;
      for (const p of part.paths ?? []) {
        const norm = normalizePath(p);
        if (norm && !activePartNorms.has(norm)) {
          acceptedOnlyNorms.add(norm);
        }
      }
    }
  }

  for (const p of e.paths) {
    const norm = normalizePath(p);
    if (!norm || acceptedOnlyNorms.has(norm)) continue;
    set.add(p);
  }
  const partsToInclude = keepAcceptedForPendingMerge ? e.parts : activeParts;
  for (const part of partsToInclude) {
    for (const p of part.paths ?? []) set.add(p);
  }
  for (const f of e.oobCommit?.files ?? []) set.add(f);
  return [...set];
}

export function matchC4ForPath(filePath: string, c4Nodes: C4Node[]): C4Node | undefined {
  const clean = filePath.replace(/^\.\//, "");
  for (const node of c4Nodes) {
    for (const prefix of node.codePaths ?? []) {
      const p = prefix.replace(/\/$/, "");
      if (clean === p || clean.startsWith(`${p}/`) || p.startsWith(`${clean.replace(/\/$/, "")}/`)) {
        return node;
      }
    }
  }
  return undefined;
}

export function computeEntityBlastRadius(entity: StreamEntity, docs: KnowledgeDoc[]): EntityBlastRadius {
  const c4Nodes = extractC4Nodes(docs);
  const paths = collectEntityPaths(entity);
  const matched = new Map<string, C4Node>();
  const boundaries = new Set<string>();

  for (const p of paths) {
    const node = matchC4ForPath(p, c4Nodes);
    if (node) matched.set(node.id, node);
    if (/(\.sql$|migrations|dbgen\/|tables\.sql)/i.test(p)) boundaries.add("SQL");
    if (/(internal\/security|internal\/hook|principal\.go|taint\.go)/i.test(p)) boundaries.add("Security");
    if (/^(openspec\/|docs\/adr\/)/i.test(p)) boundaries.add("Spec/ADR");
    if (/(openapi\.json|\/api\/generated|internal\/desk\/ui\/)/i.test(p)) boundaries.add("OpenAPI/UI");
  }

  for (const c4Id of entity.oobCommit?.affectedC4 ?? []) {
    const node = c4Nodes.find((n) => n.id === c4Id);
    if (node) matched.set(node.id, node);
  }

  return { c4Nodes: [...matched.values()], boundaries: [...boundaries] };
}

export function classifyAndSortDiffFiles(
  files: MockDiffFile[],
  planCheck: PlanCheck | null | undefined,
  docs: KnowledgeDoc[],
): AnnotatedDiffFile[] {
  const outsideSet = new Set(planCheck?.outside ?? []);
  const c4Nodes = extractC4Nodes(docs);

  const annotated: AnnotatedDiffFile[] = files.map((file) => {
    const isOutsidePlan = outsideSet.has(file.filePath);
    const isGenerated = isGeneratedDiffPath(file.filePath);
    const isTest = TEST_RE.test(file.filePath);
    const isCritical = CRITICAL_RE.test(file.filePath);
    const c4Node = matchC4ForPath(file.filePath, c4Nodes);

    let bucket: AnnotatedDiffFile["bucket"] = 2;
    let bucketLabel = "Код";
    if (isOutsidePlan) {
      bucket = 0;
      bucketLabel = "≠ Вне плана";
    } else if (isGenerated) {
      bucket = 4;
      bucketLabel = "Сгенерировано";
    } else if (isCritical && !isTest) {
      bucket = 1;
      bucketLabel = "Критичный контур";
    } else if (isTest) {
      bucket = 3;
      bucketLabel = "Тесты";
    }

    return { file, bucket, bucketLabel, isOutsidePlan, isGenerated, c4Node };
  });

  annotated.sort((a, b) => {
    if (a.bucket !== b.bucket) return a.bucket - b.bucket;
    return b.file.additions + b.file.deletions - (a.file.additions + a.file.deletions);
  });
  return annotated;
}

export function isOpenEntity(e: StreamEntity): boolean {
  if (e.closedStatus || e.supersededBy || e.kind === "group") return false;
  const state = (e.state ?? "").trim().toLowerCase();
  if (CLOSED_ENTITY_STATES.has(state)) return false;
  if (e.oobCommit && !e.taskItem) {
    const oobStatus = (e.oobCommit.status ?? "").trim().toLowerCase();
    if (RESOLVED_OOB_STATUSES.has(oobStatus)) return false;
    if (!e.isPending && RESOLVED_OOB_STATUSES.has(state)) return false;
  }
  return true;
}

export function entityPriorityScore(e: StreamEntity): number {
  let s = 0;
  if (e.isPending) s += 100;
  if (e.level === "L4") s += 40;
  if (e.level === "L1") s += 35;
  if (e.level === "L3") s += 30;
  if (e.level === "L2") s += 25;
  if (e.oobCommit) s += 50;
  if (e.runs.length > 0) s += 20;
  return s;
}

export function pluralRu(n: number, one: string, few: string, many: string): string {
  const abs = Math.abs(n) % 100;
  const last = abs % 10;
  if (abs >= 11 && abs <= 14) return `${n} ${many}`;
  if (last === 1) return `${n} ${one}`;
  if (last >= 2 && last <= 4) return `${n} ${few}`;
  return `${n} ${many}`;
}
