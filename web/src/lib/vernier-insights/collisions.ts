import type { StreamEntity } from "@/lib/stream-items";
import { collectEntityPaths, isOpenEntity, pathsOverlap } from "./paths";
import type { EntityGate, PreFlightBlocker, StreamCollision } from "./types";

const collisionsCache = new WeakMap<StreamEntity[], StreamCollision[]>();

function isOobMailEntity(e: StreamEntity): boolean {
  return Boolean(e.oobCommit) && (e.code.startsWith("MAIL-") || !e.taskItem);
}

function exactFileOverlap(p1: string, p2: string): string | null {
  const a = p1.replace(/^\.\//, "").trim();
  const b = p2.replace(/^\.\//, "").trim();
  if (!a || !b || a.endsWith("/") || b.endsWith("/")) return null;
  return a === b ? a : null;
}

function collectSharedPaths(
  paList: string[],
  pbList: string[],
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

export function detectStreamCollisions(entities: StreamEntity[]): StreamCollision[] {
  const cached = collisionsCache.get(entities);
  if (cached) return cached;

  const open = entities.filter(isOpenEntity);
  const collisions: StreamCollision[] = [];
  const seen = new Set<string>();

  for (let i = 0; i < open.length; i++) {
    const a = open[i];
    const paList = collectEntityPaths(a);
    if (paList.length === 0) continue;

    for (let j = i + 1; j < open.length; j++) {
      const b = open[j];
      const pbList = collectEntityPaths(b);
      if (pbList.length === 0) continue;

      const aOobMail = isOobMailEntity(a);
      const bOobMail = isOobMailEntity(b);
      if (aOobMail && bOobMail) continue;

      const hasOob = Boolean(a.oobCommit || b.oobCommit);
      const isOobPair = aOobMail || bOobMail;
      const requireExactFile =
        hasOob || a.code.startsWith("MAIL-") || b.code.startsWith("MAIL-");

      const shared = collectSharedPaths(paList, pbList, requireExactFile);
      if (shared.length === 0) continue;

      const key = [a.code, b.code].sort().join("::");
      if (seen.has(key)) continue;
      seen.add(key);

      const isLive =
        a.runs.length > 0 ||
        b.runs.length > 0 ||
        Boolean(a.liveRef?.merge || b.liveRef?.merge) ||
        (a.isPending && a.level === "L4") ||
        (b.isPending && b.level === "L4") ||
        (a.isPending && Boolean(a.part)) ||
        (b.isPending && Boolean(b.part));

      const kind: StreamCollision["kind"] = isOobPair
        ? "oob_overlap"
        : isLive
          ? "active_run"
          : hasOob
            ? "oob_overlap"
            : "planned_overlap";

      collisions.push({
        id: key,
        aCode: a.code,
        bCode: b.code,
        sharedPaths: shared.slice(0, 4),
        kind,
      });
    }
  }

  const rank = { active_run: 0, oob_overlap: 1, planned_overlap: 2 } as const;
  const result = collisions.sort(
    (x, y) => rank[x.kind] - rank[y.kind] || y.sharedPaths.length - x.sharedPaths.length,
  );
  collisionsCache.set(entities, result);
  return result;
}

export function resolveEntityGate(entity: StreamEntity): EntityGate {
  if (
    entity.closedStatus ||
    entity.state === "evidence_complete" ||
    entity.state === "done" ||
    entity.state === "approved"
  ) {
    return "closed";
  }
  if (entity.isPending) {
    if (entity.liveRef?.merge || entity.kind === "merge" || entity.level === "L4") {
      return "merge_airlock";
    }
    if (entity.code.startsWith("PROP-") || entity.origin !== "internal") {
      return "proposal";
    }
    if (entity.part || entity.reviewItem || entity.liveRef?.evidence?.length) {
      return "part_review";
    }
    if (entity.level === "L2") return "plan";
    return "part_review";
  }
  return "active_work";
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
      sharedPaths: col.sharedPaths,
      reason:
        peerGate === "merge_airlock"
          ? "Готово к слиянию в main — лучше влить сначала"
          : peer.isPending
            ? "Ждёт решения по тем же файлам"
            : "Активный worktree агента правит те же пути",
    });
  }

  return blockers;
}
