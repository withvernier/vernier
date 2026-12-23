import type { StreamEntity } from "@/lib/stream-items";
import type { GraphNodeIndex } from "./graph-nodes";
import type { GraphBuildInputs, GraphWriter } from "./graph-writer";
import {
  isEntityArchived,
  isOobSignalResolved,
  normalizeCollisionPath,
  normalizeReportedOverlapPath,
} from "./rules";

type CollisionInputs = Pick<GraphBuildInputs, "entities"> &
  Pick<GraphWriter, "nodesById" | "addEdge"> &
  Pick<GraphNodeIndex, "entityById" | "entityByTaskUuid">;

const ISO_TIMESTAMP_RE =
  /^\d{4}-\d{2}-\d{2}(?:[T ]\d{2}:\d{2}(?::\d{2}(?:\.\d+)?)?(?:Z|[+-]\d{2}:?\d{2})?)?$/;

function parseIsoTimestampMs(raw?: string | null): number | null {
  if (!raw) return null;
  const trimmed = raw.trim();
  if (!ISO_TIMESTAMP_RE.test(trimmed)) return null;
  const ms = Date.parse(trimmed);
  return Number.isFinite(ms) ? ms : null;
}

function resolveOobCommitTimeMs(ent: StreamEntity): number | null {
  const oob = ent.oobCommit;
  if (!oob) return null;
  return (
    parseIsoTimestampMs(oob.committedAt) ?? parseIsoTimestampMs(oob.detectedAt)
  );
}

function resolveTaskCreatedTimeMs(ent: StreamEntity): number | null {
  let earliest: number | null = null;
  const consider = (raw?: string | null) => {
    const ms = parseIsoTimestampMs(raw);
    if (ms !== null && (earliest === null || ms < earliest)) {
      earliest = ms;
    }
  };
  for (const letter of ent.letters ?? []) consider(letter.createdAt);
  for (const letter of ent.taskItem?.letters ?? []) consider(letter.createdAt);
  for (const letter of ent.inboxItem?.threadLetters ?? []) {
    consider(letter.createdAt);
  }
  for (const h of ent.history ?? []) {
    consider(h.rawAt);
    consider(h.at);
  }
  for (const h of ent.taskItem?.history ?? []) {
    consider(h.rawAt);
    consider(h.at);
  }
  consider(ent.lastActivityAt);
  consider(ent.taskItem?.lastActivityAt);
  consider(ent.time);
  return earliest;
}

function hasReportedOobOverlap(
  oobEnt: StreamEntity,
  taskEnt: StreamEntity,
): boolean {
  const overlaps = oobEnt.oobCommit?.activeTaskOverlaps ?? [];
  if (overlaps.length === 0) return false;
  const taskCode = taskEnt.code.toUpperCase();
  const taskUuid = taskEnt.taskItem?.id?.trim();
  for (const overlap of overlaps) {
    const rawKey = (overlap.taskKey ?? "").trim().toUpperCase();
    if (rawKey && rawKey === taskCode) return true;
    const rawId = overlap.taskId?.trim();
    if (rawId && (rawId === taskUuid || rawId.toUpperCase() === taskCode)) {
      return true;
    }
  }
  return false;
}

function shouldSuppressStaleOobOverlap(
  oobEnt: StreamEntity,
  taskEnt: StreamEntity,
): boolean {
  if (hasReportedOobOverlap(oobEnt, taskEnt)) return false;
  const oobTime = resolveOobCommitTimeMs(oobEnt);
  const taskCreatedTime = resolveTaskCreatedTimeMs(taskEnt);
  if (oobTime === null || taskCreatedTime === null) return false;
  return oobTime < taskCreatedTime;
}

function indexActiveFiles(entities: CollisionInputs["entities"]) {
  const activeTasksByFile = new Map<string, Set<string>>();
  const oobOnlyCodes = new Set<string>();
  const oobLocatorByCode = new Map<string, string>();
  const activeEntityByCode = new Map<string, StreamEntity>();
  for (const ent of entities) {
    const isExternal =
      ent.origin === "external_human" || ent.origin === "external_ai";
    const isOobSignal = Boolean(ent.oobCommit);
    const isOobResolved = isOobSignalResolved(ent);
    const isPureOob = isOobSignal && (isExternal || !ent.taskItem);
    if (
      (!isOobSignal && isExternal) ||
      (isPureOob && isOobResolved) ||
      ent.kind === "group" ||
      ent.supersededBy ||
      isEntityArchived(ent)
    ) {
      continue;
    }
    const code = ent.code.toUpperCase();
    activeEntityByCode.set(code, ent);
    if (isPureOob) {
      oobOnlyCodes.add(code);
    }
    if (ent.oobCommit?.commitSha && !isOobResolved) {
      oobLocatorByCode.set(code, ent.oobCommit.commitSha.slice(0, 8));
    }
    const rawPaths = [
      ...ent.paths,
      ...(!isOobResolved ? (ent.oobCommit?.files ?? []) : []),
      ...ent.parts.flatMap((p) => p.paths ?? []),
      ...ent.openspecFiles.map((f) => f.path),
    ];
    const uniqueFiles = new Set<string>();
    for (const rawPath of rawPaths) {
      const normalized = normalizeCollisionPath(rawPath);
      if (normalized) uniqueFiles.add(normalized);
    }
    for (const filePath of uniqueFiles) {
      let codes = activeTasksByFile.get(filePath);
      if (!codes) {
        codes = new Set<string>();
        activeTasksByFile.set(filePath, codes);
      }
      codes.add(code);
    }
  }
  return {
    activeTasksByFile,
    oobOnlyCodes,
    oobLocatorByCode,
    activeEntityByCode,
  };
}

function findFileOverlaps(
  activeTasksByFile: Map<string, Set<string>>,
  oobOnlyCodes: Set<string>,
  activeEntityByCode: ReadonlyMap<string, StreamEntity>,
) {
  const overlappingFilesByPair = new Map<string, string[]>();
  const oobOverlapPairs = new Set<string>();
  for (const [filePath, codesSet] of activeTasksByFile) {
    if (codesSet.size < 2) continue;
    const sortedCodes = Array.from(codesSet).sort((a, b) => a.localeCompare(b));
    for (let i = 0; i < sortedCodes.length; i++) {
      for (let j = i + 1; j < sortedCodes.length; j++) {
        const a = sortedCodes[i];
        const b = sortedCodes[j];
        const aIsOob = oobOnlyCodes.has(a);
        const bIsOob = oobOnlyCodes.has(b);
        // Pure OOB signals collide against active tasks, not noisily against each other
        if (aIsOob && bIsOob) continue;
        if (aIsOob || bIsOob) {
          const oobEnt = activeEntityByCode.get(aIsOob ? a : b);
          const taskEnt = activeEntityByCode.get(aIsOob ? b : a);
          if (
            oobEnt &&
            taskEnt &&
            shouldSuppressStaleOobOverlap(oobEnt, taskEnt)
          ) {
            continue;
          }
        }
        const pairKey = `${a}|${b}`;
        let list = overlappingFilesByPair.get(pairKey);
        if (!list) {
          list = [];
          overlappingFilesByPair.set(pairKey, list);
        }
        list.push(filePath);
        if (aIsOob || bIsOob) {
          oobOverlapPairs.add(pairKey);
        }
      }
    }
  }
  return { overlappingFilesByPair, oobOverlapPairs };
}

type FileOverlaps = ReturnType<typeof findFileOverlaps>;

function mergeReportedOverlaps(
  { entities, entityById, entityByTaskUuid, nodesById }: CollisionInputs,
  { overlappingFilesByPair, oobOverlapPairs }: FileOverlaps,
): void {
  for (const ent of entities) {
    if (
      !ent.oobCommit ||
      ent.supersededBy ||
      isEntityArchived(ent) ||
      isOobSignalResolved(ent)
    ) {
      continue;
    }
    const code = ent.code.toUpperCase();
    for (const overlap of ent.oobCommit.activeTaskOverlaps ?? []) {
      const rawKey = (overlap.taskKey ?? "").trim().toUpperCase();
      const targetEnt =
        (rawKey ? entityById.get(rawKey) : undefined) ??
        (overlap.taskId ? entityByTaskUuid.get(overlap.taskId) : undefined);
      if (
        targetEnt &&
        (targetEnt.supersededBy || isEntityArchived(targetEnt))
      ) {
        continue;
      }
      const targetCode = targetEnt?.code.toUpperCase() ?? (rawKey || undefined);
      if (!targetCode || targetCode === code) continue;
      if (!nodesById.has(`task:${targetCode}`)) continue;
      const [a, b] =
        code.localeCompare(targetCode) <= 0
          ? [code, targetCode]
          : [targetCode, code];
      const pairKey = `${a}|${b}`;
      let list = overlappingFilesByPair.get(pairKey);
      if (!list) {
        list = [];
        overlappingFilesByPair.set(pairKey, list);
      }
      for (const rawP of overlap.overlappingPaths ?? []) {
        const normalized = normalizeReportedOverlapPath(rawP);
        if (normalized) list.push(normalized);
      }
      oobOverlapPairs.add(pairKey);
    }
  }
}

function addOverlapEdges(
  { overlappingFilesByPair, oobOverlapPairs }: FileOverlaps,
  oobLocatorByCode: ReadonlyMap<string, string>,
  addEdge: GraphWriter["addEdge"],
): void {
  for (const [pairKey, files] of overlappingFilesByPair) {
    const [codeA, codeB] = pairKey.split("|");
    const sortedFiles = Array.from(new Set(files)).sort((a, b) =>
      a.localeCompare(b),
    );
    const isOobPair = oobOverlapPairs.has(pairKey);
    const reason =
      sortedFiles.length === 0
        ? "прямой коммит пересекается с активной задачей"
        : sortedFiles.length === 1
          ? `параллельная правка: ${sortedFiles[0]}`
          : `параллельная правка: ${sortedFiles[0]} (+${sortedFiles.length - 1})`;
    addEdge({
      from: `task:${codeA}`,
      to: `task:${codeB}`,
      kind: "concurrent_touch",
      forwardLabel: reason,
      reverseLabel: reason,
      tier: "conflict",
      tone: "warning",
      reason,
      weight: isOobPair ? 0.98 : 0.96,
      provenance: {
        source: isOobPair ? "git_oob_watcher" : "collision_radar",
        locator:
          sortedFiles[0] ??
          oobLocatorByCode.get(codeA) ??
          oobLocatorByCode.get(codeB),
      },
      integrity: "trusted",
      confidentiality: "public",
    });
  }
}

export function addCollisionEdges(inputs: CollisionInputs): void {
  const {
    activeTasksByFile,
    oobOnlyCodes,
    oobLocatorByCode,
    activeEntityByCode,
  } = indexActiveFiles(inputs.entities);
  const overlaps = findFileOverlaps(
    activeTasksByFile,
    oobOnlyCodes,
    activeEntityByCode,
  );
  mergeReportedOverlaps(inputs, overlaps);
  addOverlapEdges(overlaps, oobLocatorByCode, inputs.addEdge);
}
