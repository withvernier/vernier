import type { StreamEntity } from "@/lib/stream-items";
import { collectEntityPaths, isOpenEntity, pathsOverlap } from "./paths";
import type { EntityGate, PreFlightBlocker, StreamCollision } from "./types";

interface OpenEntitySnapshot {
  code: string;
  isOobMail: boolean;
  hasOob: boolean;
  requireExactFile: boolean;
  isLive: boolean;
  fromSimplePaths: boolean;
  rawPaths: string[];
  normPaths: string[];
}

interface CollisionCacheEntry {
  openSnapshots: OpenEntitySnapshot[];
  result: StreamCollision[];
}

const RECENT_SNAPSHOT_LIMIT = 4;
const COLLISION_PATH_SAMPLE_LIMIT = 4;
const collisionsCache = new WeakMap<StreamEntity[], StreamCollision[]>();
// Timeline blockers need the full overlap even when stream rows use a sample.
const fullPathsByCollision = new WeakMap<StreamCollision, string[]>();
const recentSnapshots: CollisionCacheEntry[] = [];

function normalizePath(p: string): string {
  return p.replace(/^\.\//, "").trim();
}

function isOobMailEntity(e: StreamEntity): boolean {
  return Boolean(e.oobCommit) && (e.code.startsWith("MAIL-") || !e.taskItem);
}

function isLiveEntity(e: StreamEntity): boolean {
  return (
    e.runs.length > 0 ||
    Boolean(e.liveRef?.merge) ||
    (e.isPending && (e.level === "L4" || Boolean(e.part)))
  );
}

function hasPartsOrOobFiles(e: StreamEntity): boolean {
  return e.parts.length > 0 || (e.oobCommit?.files?.length ?? 0) > 0;
}

function stringArraysEqual(a: readonly string[], b: readonly string[]): boolean {
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    if (a[i] !== b[i]) return false;
  }
  return true;
}

function exactFileOverlap(p1: string, p2: string): string | null {
  const a = normalizePath(p1);
  const b = normalizePath(p2);
  if (!a || !b || a.endsWith("/") || b.endsWith("/")) return null;
  return a === b ? a : null;
}

function collectSharedPaths(
  paList: readonly string[],
  pbList: readonly string[],
  requireExactFile: boolean,
): string[] {
  const shared = new Set<string>();
  for (const pa of paList) {
    for (const pb of pbList) {
      if (requireExactFile) {
        const match = exactFileOverlap(pa, pb);
        if (match) shared.add(match);
      } else if (pathsOverlap(pa, pb)) {
        shared.add(pa.length >= pb.length ? pa : pb);
      }
    }
  }
  return [...shared];
}

function collectSimplePaths(inputPaths: readonly string[]): {
  rawPaths: string[];
  fromSimplePaths: boolean;
} {
  if (inputPaths.length === 0) {
    return { rawPaths: [], fromSimplePaths: true };
  }
  if (inputPaths.length === 1) {
    const p = inputPaths[0];
    if (normalizePath(p)) {
      return { rawPaths: [p], fromSimplePaths: true };
    }
    return { rawPaths: [], fromSimplePaths: false };
  }
  const set = new Set<string>();
  for (const p of inputPaths) {
    if (normalizePath(p)) set.add(p);
  }
  const rawPaths = [...set];
  return { rawPaths, fromSimplePaths: rawPaths.length === inputPaths.length };
}

function buildEntitySnapshot(
  entity: StreamEntity,
  precollectedRaw?: string[],
  fromSimplePaths = false,
): OpenEntitySnapshot {
  let rawPaths: string[];
  let simple = fromSimplePaths;
  if (precollectedRaw !== undefined) {
    rawPaths = precollectedRaw;
  } else if (hasPartsOrOobFiles(entity)) {
    rawPaths = collectEntityPaths(entity);
    simple = false;
  } else {
    const collected = collectSimplePaths(entity.paths);
    rawPaths = collected.rawPaths;
    simple = collected.fromSimplePaths;
  }

  const normPaths: string[] = [];
  for (const p of rawPaths) {
    const norm = normalizePath(p);
    if (norm) normPaths.push(norm);
  }

  const hasOob = Boolean(entity.oobCommit);
  const isMailCode = entity.code.startsWith("MAIL-");
  return {
    code: entity.code,
    isOobMail: hasOob && (isMailCode || !entity.taskItem),
    hasOob,
    requireExactFile: hasOob || isMailCode,
    isLive: isLiveEntity(entity),
    fromSimplePaths: simple,
    rawPaths,
    normPaths,
  };
}

function scalarFieldsMatch(
  openEntities: readonly StreamEntity[],
  snapshots: readonly OpenEntitySnapshot[],
): boolean {
  if (openEntities.length !== snapshots.length) return false;
  for (let i = 0; i < openEntities.length; i++) {
    const entity = openEntities[i];
    const snap = snapshots[i];
    if (
      entity.code !== snap.code ||
      Boolean(entity.oobCommit) !== snap.hasOob ||
      isOobMailEntity(entity) !== snap.isOobMail ||
      isLiveEntity(entity) !== snap.isLive
    ) {
      return false;
    }
  }
  return true;
}

function matchOrRebuildSnapshots(
  openEntities: readonly StreamEntity[],
  cached: CollisionCacheEntry,
): OpenEntitySnapshot[] | null {
  const prev = cached.openSnapshots;
  for (let i = 0; i < openEntities.length; i++) {
    const entity = openEntities[i];
    const snap = prev[i];
    if (!hasPartsOrOobFiles(entity)) {
      const inputPaths = entity.paths;
      if (snap.fromSimplePaths && stringArraysEqual(inputPaths, snap.rawPaths)) {
        continue;
      }
      const collected = collectSimplePaths(inputPaths);
      if (stringArraysEqual(collected.rawPaths, snap.rawPaths)) {
        continue;
      }
      const rebuilt = prev.slice(0, i);
      rebuilt.push(
        buildEntitySnapshot(entity, collected.rawPaths, collected.fromSimplePaths),
      );
      for (let j = i + 1; j < openEntities.length; j++) {
        rebuilt.push(buildEntitySnapshot(openEntities[j]));
      }
      return rebuilt;
    }

    const rawPaths = collectEntityPaths(entity);
    if (stringArraysEqual(rawPaths, snap.rawPaths)) {
      continue;
    }
    const rebuilt = prev.slice(0, i);
    rebuilt.push(buildEntitySnapshot(entity, rawPaths, false));
    for (let j = i + 1; j < openEntities.length; j++) {
      rebuilt.push(buildEntitySnapshot(openEntities[j]));
    }
    return rebuilt;
  }
  return null;
}

function addCandidatePair(
  pairs: Map<number, Set<number>>,
  lo: number,
  hi: number,
): void {
  let set = pairs.get(lo);
  if (!set) {
    set = new Set<number>();
    pairs.set(lo, set);
  }
  set.add(hi);
}

function pushUniqueIndex(
  buckets: Map<string, number[]>,
  key: string,
  idx: number,
): void {
  const bucket = buckets.get(key);
  if (!bucket) {
    buckets.set(key, [idx]);
  } else if (bucket[bucket.length - 1] !== idx) {
    bucket.push(idx);
  }
}

function indexSnapshotPaths(snapshots: readonly OpenEntitySnapshot[]): {
  byExactPath: Map<string, number[]>;
  byDirPrefix: Map<string, number[]>;
} {
  const byExactPath = new Map<string, number[]>();
  const byDirPrefix = new Map<string, number[]>();

  for (let idx = 0; idx < snapshots.length; idx++) {
    for (const norm of snapshots[idx].normPaths) {
      pushUniqueIndex(byExactPath, norm, idx);
      if (norm.endsWith("/")) {
        pushUniqueIndex(byDirPrefix, norm, idx);
      }
    }
  }
  return { byExactPath, byDirPrefix };
}

function addDirPrefixPairsForPath(
  idx: number,
  norm: string,
  byDirPrefix: Map<string, number[]>,
  pairs: Map<number, Set<number>>,
): void {
  let slash = norm.indexOf("/");
  while (slash !== -1 && slash < norm.length - 1) {
    const owners = byDirPrefix.get(norm.slice(0, slash + 1));
    if (owners) {
      for (const ownerIdx of owners) {
        if (ownerIdx === idx) continue;
        if (ownerIdx < idx) addCandidatePair(pairs, ownerIdx, idx);
        else addCandidatePair(pairs, idx, ownerIdx);
      }
    }
    slash = norm.indexOf("/", slash + 1);
  }
}

function findCandidatePairs(
  snapshots: readonly OpenEntitySnapshot[],
): Map<number, Set<number>> {
  const { byExactPath, byDirPrefix } = indexSnapshotPaths(snapshots);
  const pairs = new Map<number, Set<number>>();

  for (const bucket of byExactPath.values()) {
    if (bucket.length < 2) continue;
    for (let a = 0; a < bucket.length; a++) {
      for (let b = a + 1; b < bucket.length; b++) {
        addCandidatePair(pairs, bucket[a], bucket[b]);
      }
    }
  }

  if (byDirPrefix.size > 0) {
    for (let idx = 0; idx < snapshots.length; idx++) {
      for (const norm of snapshots[idx].normPaths) {
        addDirPrefixPairsForPath(idx, norm, byDirPrefix, pairs);
      }
    }
  }

  return pairs;
}

function computeCollisionsFromSnapshots(
  snapshots: readonly OpenEntitySnapshot[],
): StreamCollision[] {
  const candidatePairs = findCandidatePairs(snapshots);
  if (candidatePairs.size === 0) return [];

  const collisions: StreamCollision[] = [];
  const seen = new Set<string>();
  const loIndices = [...candidatePairs.keys()].sort((a, b) => a - b);

  for (const lo of loIndices) {
    const a = snapshots[lo];
    const hiIndices = [...(candidatePairs.get(lo) ?? [])].sort((x, y) => x - y);
    for (const hi of hiIndices) {
      const b = snapshots[hi];
      if (a.isOobMail && b.isOobMail) continue;

      const hasOob = a.hasOob || b.hasOob;
      const isOobPair = a.isOobMail || b.isOobMail;
      const requireExactFile = a.requireExactFile || b.requireExactFile;

      const shared = collectSharedPaths(a.rawPaths, b.rawPaths, requireExactFile);
      if (shared.length === 0) continue;

      const key =
        a.code <= b.code ? `${a.code}::${b.code}` : `${b.code}::${a.code}`;
      if (seen.has(key)) continue;
      seen.add(key);

      const isLive = a.isLive || b.isLive;
      const kind: StreamCollision["kind"] = isOobPair
        ? "oob_overlap"
        : isLive
          ? "active_run"
          : hasOob
            ? "oob_overlap"
            : "planned_overlap";

      const collision: StreamCollision = {
        id: key,
        aCode: a.code,
        bCode: b.code,
        sharedPaths: shared.slice(0, COLLISION_PATH_SAMPLE_LIMIT),
        kind,
      };
      if (shared.length > COLLISION_PATH_SAMPLE_LIMIT) {
        fullPathsByCollision.set(collision, shared);
      }
      collisions.push(collision);
    }
  }

  const rank = { active_run: 0, oob_overlap: 1, planned_overlap: 2 } as const;
  return collisions.sort(
    (x, y) =>
      rank[x.kind] - rank[y.kind] || y.sharedPaths.length - x.sharedPaths.length,
  );
}

function promoteRecentSnapshot(index: number): void {
  if (index <= 0) return;
  const [entry] = recentSnapshots.splice(index, 1);
  recentSnapshots.unshift(entry);
}

function recordRecentSnapshot(entry: CollisionCacheEntry): void {
  recentSnapshots.unshift(entry);
  if (recentSnapshots.length > RECENT_SNAPSHOT_LIMIT) {
    recentSnapshots.length = RECENT_SNAPSHOT_LIMIT;
  }
}

export function detectStreamCollisions(entities: StreamEntity[]): StreamCollision[] {
  const cached = collisionsCache.get(entities);
  if (cached) return cached;

  const openEntities = entities.filter(
    (entity) =>
      isOpenEntity(entity) ||
      (entity.state.trim().toLowerCase() === "evidence_complete" &&
        !entity.supersededBy &&
        entity.kind !== "group" &&
        resolveEntityGate(entity) === "merge_airlock"),
  );
  let openSnapshots: OpenEntitySnapshot[] | null = null;

  for (let idx = 0; idx < recentSnapshots.length; idx++) {
    const candidate = recentSnapshots[idx];
    if (!scalarFieldsMatch(openEntities, candidate.openSnapshots)) continue;
    const rebuilt = matchOrRebuildSnapshots(openEntities, candidate);
    if (rebuilt === null) {
      promoteRecentSnapshot(idx);
      collisionsCache.set(entities, candidate.result);
      return candidate.result;
    }
    openSnapshots = rebuilt;
    break;
  }

  if (openSnapshots === null) {
    openSnapshots = openEntities.map((e) => buildEntitySnapshot(e));
  }

  const result = computeCollisionsFromSnapshots(openSnapshots);
  recordRecentSnapshot({ openSnapshots, result });
  collisionsCache.set(entities, result);
  return result;
}

const PLAN_APPROVAL_STATES = new Set([
  "plan_review",
  "plan_pending",
  "awaiting_plan",
]);

function hasExplicitPartReviewRequest(entity: StreamEntity): boolean {
  return Boolean(
    entity.liveRef?.partKey?.trim() ||
      entity.inboxItem?.part?.trim() ||
      entity.liveRef?.evidence?.length,
  );
}

function isPendingPlanApprovalRequest(entity: StreamEntity): boolean {
  const ref = entity.liveRef;
  if (
    hasExplicitPartReviewRequest(entity) ||
    ref?.merge ||
    ref?.critical ||
    ref?.options?.length
  ) {
    return false;
  }
  const state = entity.state.trim().toLowerCase();
  if (PLAN_APPROVAL_STATES.has(state)) return true;
  return Boolean(entity.level === "L2" && ref?.requestId);
}

export function resolveEntityGate(entity: StreamEntity): EntityGate {
  if (
    entity.closedStatus ||
    entity.state === "done" ||
    entity.state === "approved"
  ) {
    return "closed";
  }
  if (
    entity.isPending &&
    (entity.liveRef?.merge || entity.kind === "merge" || entity.level === "L4")
  ) {
    return "merge_airlock";
  }
  if (entity.state === "evidence_complete") return "closed";
  if (entity.isPending) {
    if (entity.code.startsWith("PROP-") || entity.origin !== "internal") {
      return "proposal";
    }
    if (isPendingPlanApprovalRequest(entity)) {
      return "plan";
    }
    if (hasExplicitPartReviewRequest(entity) || entity.part || entity.reviewItem) {
      return "part_review";
    }
    if (entity.level === "L2") return "plan";
    return "part_review";
  }
  return "active_work";
}

function mergeBlockerReason(merge: NonNullable<StreamEntity["liveRef"]>["merge"]): string {
  const target = merge?.target?.trim();
  const destination = target ? ` в ${target}` : "";
  if (merge?.mergeBlocked || merge?.canMerge === false) {
    return `Слияние${destination} заблокировано`;
  }
  if (merge?.canMerge === true && target) {
    return `Готово к слиянию${destination} — лучше влить сначала`;
  }
  return `Ожидает слияния${destination}`;
}

/**
 * Finds live higher-priority tasks (active worktrees / L4 merges / pending reviews)
 * whose write paths overlap this entity — useful both for L2 Plan Pre-Flight and Active Work "Who Holds This".
 */
export function computeEntityBlockers(
  entity: StreamEntity,
  allEntities: StreamEntity[],
): PreFlightBlocker[] {
  const collisions = detectStreamCollisions(allEntities);
  const byCode = new Map(allEntities.map((e) => [e.code, e]));
  const blockers: PreFlightBlocker[] = [];

  for (const col of collisions) {
    if (col.aCode !== entity.code && col.bCode !== entity.code) continue;
    const otherCode = col.aCode === entity.code ? col.bCode : col.aCode;
    const peer = byCode.get(otherCode);
    if (!peer) continue;
    const peerGate = resolveEntityGate(peer);
    // Prioritize peers that are ahead in lifecycle (merge_airlock, part_review, or running worktree)
    const peerAhead =
      peerGate === "merge_airlock" ||
      (peer.isPending && !entity.isPending) ||
      (peer.runs.length > 0 && entity.runs.length === 0);
    if (!peerAhead && col.kind === "planned_overlap") continue;
    if (!peerAhead && entity.isPending && !peer.isPending) continue;

    blockers.push({
      peerCode: peer.code,
      peerTitle: peer.taskItem?.title || peer.title,
      peerGate,
      sharedPaths: fullPathsByCollision.get(col) ?? col.sharedPaths,
      reason:
        peerGate === "merge_airlock"
          ? mergeBlockerReason(peer.liveRef?.merge)
          : peer.isPending
            ? "Ждёт решения по тем же файлам"
            : "Активный worktree агента правит те же пути",
    });
  }

  return blockers;
}
