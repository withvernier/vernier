import type {
  DecideBatchRequest,
  Integration,
  MergeBatchRequest,
  StateSnapshot,
} from "@/api/generated/model";
import type { StreamEntity } from "@/lib/stream-items";

const MAX_BATCH_ITEMS = 24;
const HEX_SHA40_RE = /^[0-9a-f]{40}$/i;

export interface ExcludedBatchBranch {
  plan: Integration;
  conflicts: string[];
  reason: string;
}

export interface CompatibleMergeBatch {
  repo: string;
  target: string;
  targetHead: string;
  updateCheckout: boolean;
  items: Integration[];
  excluded: ExcludedBatchBranch[];
  dryRunVerified: boolean;
  waiting?: Map<string, string[]>;
}

export interface GreenBatchCandidate {
  requestId: number;
  taskId: string;
  taskCode: string;
  partKey: string;
  title: string;
  riskTier: "low" | "medium";
  riskSource: string;
  branch?: string;
}

export interface GreenSelectionResult {
  candidates: GreenBatchCandidate[];
  excludedCount: number;
  rev: number;
}

interface SnapshotRiskEntry {
  tier?: string | null;
  source?: string | null;
}

interface SnapshotPartCritical {
  letter?: number;
  status?: string | null;
}

interface SnapshotPart {
  depends?: string[] | null;
  key?: string | null;
  state?: string | null;
  request?: number | null;
  critical?: SnapshotPartCritical | null;
  critical_l3?: boolean | null;
}

interface SnapshotReview {
  id?: number | null;
  key?: string | null;
  decision?: string | null;
  publication?: unknown;
  publish?: boolean | null;
  origin?: string | null;
  checkout?: { branch?: string | null } | null;
  result_risk?: SnapshotRiskEntry | null;
}

interface SnapshotTask {
  state?: string;
  verdict?: string;
  id?: string | null;
  number?: number | null;
  title?: string | null;
  repo?: string | null;
  branch?: string | null;
  origin?: string | null;
  closed_status?: string | null;
  parts?: SnapshotPart[] | null;
  history?: SnapshotReview[] | null;
}

interface SnapshotLetter {
  id?: number | null;
  task?: string | null;
  critical?: unknown;
  provenance?: {
    sender_kind?: string | null;
    channel?: string | null;
    status?: string | null;
  } | null;
}

interface SnapshotRawData {
  rev?: number | null;
  tasks?: SnapshotTask[] | null;
  letters?: SnapshotLetter[] | null;
}

export function makeBatchCommandId(prefix: string): string {
  if (typeof crypto !== "undefined" && typeof crypto.randomUUID === "function") {
    return `${prefix}-${crypto.randomUUID()}`;
  }
  return `${prefix}-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`;
}

export function isValidHexSHA40(value?: string | null): boolean {
  return typeof value === "string" && HEX_SHA40_RE.test(value.trim());
}

function isExternalTag(value?: string | null): boolean {
  const s = (value ?? "").trim().toLowerCase();
  return s.startsWith("external_") || s === "external";
}

function isHighRiskTier(value?: string | null): boolean {
  const s = (value ?? "").trim().toLowerCase();
  return s === "high" || s === "riskhigh";
}

function normalizeSafeTier(value?: string | null): "low" | "medium" | null {
  const s = (value ?? "").trim().toLowerCase();
  if (s === "low" || s === "medium") return s;
  return null;
}

function isUnknownRiskSource(value?: string | null): boolean {
  return (value ?? "").trim().toLowerCase() === "unknown";
}

export function getSnapshotRev(snapshot?: StateSnapshot): number {
  const raw = (snapshot?.data ?? {}) as SnapshotRawData;
  return typeof raw.rev === "number" && Number.isFinite(raw.rev) ? raw.rev : 0;
}

interface RawMergeBatchGroup {
  repo: string;
  target: string;
  targetHead: string;
  updateCheckout: boolean;
  candidates: Integration[];
}

function planHasDryRunSignal(plan: Integration): boolean {
  return (
    plan.batchCompatible === true ||
    (Array.isArray(plan.batchConflicts) && plan.batchConflicts.length > 0) ||
    Boolean(plan.batchReason?.trim())
  );
}

function finalizeMergeBatchGroup(
  group: RawMergeBatchGroup,
  minCount: number,
): CompatibleMergeBatch | null {
  const dryRunVerified = group.candidates.some(planHasDryRunSignal);
  let items: Integration[];
  let excluded: ExcludedBatchBranch[];
  if (dryRunVerified) {
    items = group.candidates
      .filter((plan) => plan.batchCompatible === true)
      .slice(0, MAX_BATCH_ITEMS);
    excluded = group.candidates
      .filter((plan) => plan.batchCompatible !== true)
      .map((plan) => ({
        plan,
        conflicts: Array.isArray(plan.batchConflicts)
          ? plan.batchConflicts.filter((file): file is string => Boolean(file?.trim()))
          : [],
        reason:
          plan.batchReason?.trim() ||
          "Исключена из пакета по результату dry-run merge-tree",
      }));
  } else {
    items = group.candidates.slice(0, MAX_BATCH_ITEMS);
    excluded = [];
  }
  if (items.length < minCount) return null;
  return {
    repo: group.repo,
    target: group.target,
    targetHead: group.targetHead,
    updateCheckout: group.updateCheckout,
    items,
    excluded,
    dryRunVerified,
  };
}

/**
 * Selects compatible L4 branches ready for atomic POST /api/git/merge-batch.
 * Mirrors internal/desk/merge_batch.go (selectBatchPlans + normalizedItems) fail-closed
 * and respects contactless merge-tree dry-run annotations when provided by /api/state.
 */
export function selectCompatibleMergeBatch(
  snapshot?: StateSnapshot,
  minCount = 2,
): CompatibleMergeBatch | null {
  const merges = Array.isArray(snapshot?.merges) ? snapshot.merges : [];
  if (merges.length < minCount) return null;

  const projectKey = snapshot?.project?.trim() ?? "";
  const groups = new Map<string, RawMergeBatchGroup>();

  for (const plan of merges) {
    const repo = plan.repo?.trim() ?? "";
    const target = plan.target?.trim() ?? "";
    const source = plan.source?.trim() ?? "";
    const targetHead = plan.targetHead?.trim() ?? "";
    const sha = plan.sha?.trim() ?? "";

    if (!plan.canMerge) continue;
    if (plan.mergeBlocked?.trim()) continue;
    if (Array.isArray(plan.conflicts) && plan.conflicts.length > 0) continue;
    if (Array.isArray(plan.warnings) && plan.warnings.length > 0) continue;
    if (!repo || !target || !source) continue;
    if (projectKey && repo !== projectKey) continue;
    if (!isValidHexSHA40(targetHead) || !isValidHexSHA40(sha)) continue;

    const updateCheckout = Boolean(plan.updateCheckout);
    const key = `${repo}::${target}::${targetHead}::${updateCheckout ? "1" : "0"}`;
    let group = groups.get(key);
    if (!group) {
      group = { repo, target, targetHead, updateCheckout, candidates: [] };
      groups.set(key, group);
    }
    if (group.candidates.some((it) => it.source?.trim() === source)) continue;
    group.candidates.push(plan);
  }

  let best: CompatibleMergeBatch | null = null;
  for (const rawGroup of groups.values()) {
    const candidate = finalizeMergeBatchGroup(rawGroup, minCount);
    if (candidate && (!best || candidate.items.length > best.items.length)) {
      best = candidate;
    }
  }
  if (best) best.waiting = waitingForCompletion(snapshot?.data, best);
  return best;
}

// Only whole-task dependencies can wait on a merge. VRN-N:R1 is satisfied
// by accepting R1, regardless of whether that commit reached the target.
function waitingForCompletion(data: unknown, batch: CompatibleMergeBatch) {
  const waiting = new Map<string, string[]>();
  const tasks = (data as SnapshotRawData | null)?.tasks;
  if (!Array.isArray(tasks)) return waiting;
  const included = new Set(batch.items.flatMap((item) => item.tasks ?? []));
  for (const task of tasks) {
    if (task?.state !== "results_due" || task.verdict !== "approve" ||
      !task.number || !Array.isArray(task.parts)) continue;
    for (const part of task.parts) {
      if (!part?.key || !["missing", "stale", "resubmit", "returned"].includes(part.state ?? "")) continue;
      if (!Array.isArray(part.depends)) continue;
      for (const dep of new Set(part.depends)) {
        if (!included.has(dep)) continue;
        const parts = waiting.get(dep) ?? [];
        parts.push(`VRN-${task.number}:${part.key}`);
        waiting.set(dep, parts);
      }
    }
  }
  return waiting;
}

export function buildMergeBatchPayload(
  batch: CompatibleMergeBatch,
  rev: number,
  options?: { cleanupWorktree?: boolean; commandId?: string },
): MergeBatchRequest {
  return {
    command_id: options?.commandId ?? makeBatchCommandId("merge-batch"),
    rev,
    repo: batch.repo,
    target: batch.target,
    targetHead: batch.targetHead,
    items: batch.items.slice(0, MAX_BATCH_ITEMS).map((m) => ({
      source: (m.source ?? "").trim(),
      sha: m.sha.trim(),
      ...(m.syncHead?.trim() ? { syncHead: m.syncHead.trim() } : {}),
    })),
    updateCheckout: batch.updateCheckout,
    confirm_l4: true,
    cleanup_worktree: options?.cleanupWorktree ?? false,
  };
}

function resolveCandidateRisk(
  task: SnapshotTask,
  requestId: number,
  review: SnapshotReview,
  risks: Record<string, SnapshotRiskEntry>,
  entity?: StreamEntity,
): { tier: "low" | "medium"; source: string } | null {
  if (entity) {
    if (isHighRiskTier(entity.risk) || isHighRiskTier(entity.resultRisk?.tier)) {
      return null;
    }
  }
  const rr = review.result_risk;
  if (rr && (isHighRiskTier(rr.tier) || isUnknownRiskSource(rr.source))) {
    return null;
  }
  const profile = risks[`review:${requestId}`];
  if (profile) {
    if (isHighRiskTier(profile.tier) || isUnknownRiskSource(profile.source)) {
      return null;
    }
    const safeTier = normalizeSafeTier(profile.tier);
    if (!safeTier) return null;
    return { tier: safeTier, source: (profile.source ?? "plan").trim() || "plan" };
  }
  // Fail-closed: mirrors validateBatchItemRisk in internal/desk/decisions.go
  if ((task.repo ?? "").trim() !== "") {
    return null;
  }
  const taskRisk = task.id ? risks[`task:${task.id}`] ?? risks[task.id] : undefined;
  if (taskRisk && (isHighRiskTier(taskRisk.tier) || isUnknownRiskSource(taskRisk.source))) {
    return null;
  }
  const fallbackTier = normalizeSafeTier(rr?.tier ?? taskRisk?.tier ?? entity?.risk ?? "low");
  if (!fallbackTier) return null;
  return { tier: fallbackTier, source: (rr?.source ?? taskRisk?.source ?? "plan").trim() || "plan" };
}

function isTaskBlockedForBatch(
  task: SnapshotTask,
  entity: StreamEntity | undefined,
  externalTaskIds: Set<string>,
): boolean {
  if (task.closed_status?.trim()) return true;
  if (isExternalTag(task.origin)) return true;
  if (task.id && externalTaskIds.has(task.id)) return true;
  for (const p of task.parts ?? []) {
    if (
      p.critical &&
      (p.critical.status === "pending" || p.critical.status === "unauthorized")
    ) {
      return true;
    }
  }
  if (entity) {
    if (entity.origin !== "internal" || isExternalTag(entity.origin)) return true;
    if (entity.quarantined || entity.level === "L3" || entity.liveRef?.critical) return true;
    if (entity.discrepancy) return true;
  }
  return false;
}

/**
 * Selects ONLY safe ("green") pending review items for atomic POST /api/decisions/batch.
 * Fail-closed: NEVER includes high risk / RiskHigh, critical_l3 / critical,
 * Publish / Jira publication drafts, external_* origin, unknown risk source,
 * or repo-backed items without an explicit verified risk profile.
 */
export function selectGreenBatchCandidates(
  snapshot?: StateSnapshot,
  entities?: StreamEntity[],
): GreenSelectionResult {
  const rev = getSnapshotRev(snapshot);
  const raw = (snapshot?.data ?? {}) as SnapshotRawData;
  const tasks = Array.isArray(raw.tasks) ? raw.tasks : [];
  const letters = Array.isArray(raw.letters) ? raw.letters : [];
  const risks = (snapshot?.risks ?? {}) as Record<string, SnapshotRiskEntry>;

  const criticalLetters = new Set<number>();
  const externalTaskIds = new Set<string>();
  for (const l of letters) {
    if (typeof l.id === "number" && l.critical != null) {
      criticalLetters.add(l.id);
    }
    const prov = l.provenance;
    if (
      l.task &&
      prov &&
      (isExternalTag(prov.sender_kind) ||
        isExternalTag(prov.channel) ||
        prov.status === "quarantined")
    ) {
      externalTaskIds.add(l.task);
    }
  }

  const entityByKey = new Map<string, StreamEntity>();
  for (const e of entities ?? []) {
    entityByKey.set(e.code, e);
    if (e.taskItem?.id) entityByKey.set(e.taskItem.id, e);
  }

  const seenReq = new Set<number>();
  const candidates: GreenBatchCandidate[] = [];
  let excludedCount = 0;

  for (const task of tasks) {
    const taskId = task.id?.trim() ?? "";
    const taskCode = typeof task.number === "number" ? `VRN-${task.number}` : taskId;
    if (!taskId) continue;

    const entity = entityByKey.get(taskCode) ?? entityByKey.get(taskId);
    const taskBlocked = isTaskBlockedForBatch(task, entity, externalTaskIds);

    const reviewById = new Map<number, SnapshotReview>();
    for (const h of task.history ?? []) {
      if (typeof h.id === "number") reviewById.set(h.id, h);
    }

    for (const part of task.parts ?? []) {
      const reqId = typeof part.request === "number" ? part.request : 0;
      if (part.state !== "review" || reqId <= 0) continue;
      if (seenReq.has(reqId)) continue;
      seenReq.add(reqId);

      const review = reviewById.get(reqId);
      const partKey = part.key?.trim() ?? "";
      if (!review || !partKey || review.key !== partKey || Boolean(review.decision)) {
        excludedCount++;
        continue;
      }
      if (
        taskBlocked ||
        criticalLetters.has(reqId) ||
        part.critical != null ||
        Boolean(part.critical_l3) ||
        review.publication != null ||
        Boolean(review.publish) ||
        isExternalTag(review.origin)
      ) {
        excludedCount++;
        continue;
      }

      const safeRisk = resolveCandidateRisk(task, reqId, review, risks, entity);
      if (!safeRisk) {
        excludedCount++;
        continue;
      }

      if (candidates.length < MAX_BATCH_ITEMS) {
        candidates.push({
          requestId: reqId,
          taskId,
          taskCode,
          partKey,
          title: task.title?.trim() || taskCode,
          riskTier: safeRisk.tier,
          riskSource: safeRisk.source,
          branch: review.checkout?.branch?.trim() || task.branch?.trim() || undefined,
        });
      }
    }
  }

  return { candidates, excludedCount, rev };
}

export function buildDecideBatchPayload(
  selected: GreenBatchCandidate[],
  rev: number,
  commandId?: string,
): DecideBatchRequest {
  return {
    command_id: commandId ?? makeBatchCommandId("decide-batch"),
    rev,
    decisions: selected.slice(0, MAX_BATCH_ITEMS).map((item) => ({
      id: item.requestId,
      task: item.taskId,
      verdict: "approve",
    })),
  };
}
