import type { KnowledgeDoc } from "@/data/mock-desk-types";
import type { StreamEntity } from "@/lib/stream-items";
import { taskKeyRegex } from "@/lib/task-prefix";
import { detectStreamCollisions } from "./collisions";
import { computeEntityBlastRadius, entityPriorityScore, isOpenEntity } from "./paths";
import type { CausalWaveEdge, CausalWaveLayout, CausalWaveNode } from "./types";

function resolveCausalTargetCode(
  rawTarget: string,
  byCode: Map<string, StreamEntity>,
  byCodeUpper: Map<string, string>,
  taskPrefix?: string,
): string | null {
  const trimmed = rawTarget.trim();
  if (!trimmed) return null;
  if (byCode.has(trimmed)) return trimmed;
  const directUpper = byCodeUpper.get(trimmed.toUpperCase());
  if (directUpper) return directUpper;

  if (taskPrefix?.trim()) {
    const prefixed = trimmed.match(taskKeyRegex(taskPrefix))?.[0]?.toUpperCase();
    if (prefixed) {
      const hit = byCodeUpper.get(prefixed);
      if (hit) return hit;
    }
  }

  const extracted = trimmed.match(taskKeyRegex())?.[0]?.toUpperCase();
  return extracted ? (byCodeUpper.get(extracted) ?? null) : null;
}

function collectCausalWaveEdges(
  entities: StreamEntity[],
  open: StreamEntity[],
  byCode: Map<string, StreamEntity>,
  taskPrefix?: string,
): CausalWaveEdge[] {
  const collisions = detectStreamCollisions(entities);
  const edges: CausalWaveEdge[] = [];
  const edgeKeys = new Set<string>();
  const byCodeUpper = new Map(open.map((e) => [e.code.toUpperCase(), e.code]));

  for (const e of open) {
    for (const rawTarget of e.unblocks) {
      const targetCode = resolveCausalTargetCode(rawTarget, byCode, byCodeUpper, taskPrefix);
      if (!targetCode || targetCode === e.code) continue;
      const key = `unb:${e.code}->${targetCode}`;
      if (edgeKeys.has(key)) continue;
      edgeKeys.add(key);
      edges.push({ id: key, fromCode: e.code, toCode: targetCode, kind: "unblocks", label: "разблокирует", sharedPaths: [] });
    }
    for (const part of e.parts) {
      for (const inp of part.inputs ?? []) {
        const sourceCode = inp.task
          ? resolveCausalTargetCode(inp.task, byCode, byCodeUpper, taskPrefix)
          : null;
        if (!sourceCode || sourceCode === e.code) continue;
        const key = `unb:${sourceCode}->${e.code}`;
        if (edgeKeys.has(key)) continue;
        edgeKeys.add(key);
        edges.push({ id: key, fromCode: sourceCode, toCode: e.code, kind: "unblocks", label: `вход ${inp.part || ""}`.trim(), sharedPaths: [] });
      }
    }
  }

  for (const col of collisions) {
    const a = byCode.get(col.aCode);
    const b = byCode.get(col.bCode);
    if (!a || !b) continue;
    const sa = entityPriorityScore(a);
    const sb = entityPriorityScore(b);
    const [from, to] = sa > sb || (sa === sb && a.number > b.number) ? [a, b] : [b, a];
    const kind = col.kind === "planned_overlap" ? "planned_overlap" : "active_collision";
    const key = `${kind}:${from.code}->${to.code}`;
    if (edgeKeys.has(key)) continue;
    edgeKeys.add(key);

    const cleanFirst = (col.sharedPaths[0] ?? "").replace(/\/$/, "");
    const shortPath = cleanFirst.split("/").slice(-2).join("/") || "общие пути";
    edges.push({
      id: key,
      fromCode: from.code,
      toCode: to.code,
      kind,
      label: col.sharedPaths.length > 1 ? `${shortPath} +${col.sharedPaths.length - 1}` : shortPath,
      sharedPaths: col.sharedPaths,
    });
  }

  return edges;
}

export function buildCausalWavesGraph(
  entities: StreamEntity[],
  docs: KnowledgeDoc[],
  taskPrefix?: string,
): CausalWaveLayout {
  const open = entities.filter(isOpenEntity);
  const byCode = new Map(open.map((e) => [e.code, e]));
  const edges = collectCausalWaveEdges(entities, open, byCode, taskPrefix);

  const primary = edges.filter((e) => e.kind !== "planned_overlap");
  const outMap = new Map<string, number>();
  const inMap = new Map<string, number>();
  for (const ed of primary) {
    outMap.set(ed.fromCode, (outMap.get(ed.fromCode) ?? 0) + 1);
    inMap.set(ed.toCode, (inMap.get(ed.toCode) ?? 0) + 1);
  }

  const drivers: StreamEntity[] = [];
  const blocked: StreamEntity[] = [];
  const independent: StreamEntity[] = [];

  for (const e of open) {
    const outC = outMap.get(e.code) ?? 0;
    const inC = inMap.get(e.code) ?? 0;
    if (outC > 0 && inC === 0) drivers.push(e);
    else if (inC > 0) blocked.push(e);
    else if (e.isPending || e.oobCommit) drivers.push(e);
    else independent.push(e);
  }

  drivers.sort((a, b) => (outMap.get(b.code) ?? 0) - (outMap.get(a.code) ?? 0) || entityPriorityScore(b) - entityPriorityScore(a));
  blocked.sort((a, b) => (inMap.get(b.code) ?? 0) - (inMap.get(a.code) ?? 0) || b.number - a.number);
  independent.sort((a, b) => b.runs.length - a.runs.length || b.number - a.number);

  const nodeW = 242;
  const nodeH = 74;
  const gapY = 16;
  const topPad = 48;
  const laneX = { drivers: 24, blocked: 416, independent: 736 };
  const nodes: CausalWaveNode[] = [];

  const place = (list: StreamEntity[], lane: CausalWaveNode["lane"], x: number) => {
    list.forEach((entity, idx) => {
      const br = computeEntityBlastRadius(entity, docs);
      nodes.push({
        code: entity.code,
        entity,
        lane,
        x,
        y: topPad + idx * (nodeH + gapY),
        w: nodeW,
        h: nodeH,
        c4Ids: br.c4Nodes.slice(0, 3).map((n) => n.id),
        outCount: outMap.get(entity.code) ?? 0,
        inCount: inMap.get(entity.code) ?? 0,
      });
    });
  };

  place(drivers, "drivers", laneX.drivers);
  place(blocked, "blocked", laneX.blocked);
  place(independent, "independent", laneX.independent);

  const maxRows = Math.max(1, drivers.length, blocked.length, independent.length);
  return {
    nodes,
    edges,
    width: laneX.independent + nodeW + 24,
    height: Math.max(360, topPad + maxRows * (nodeH + gapY) + 28),
    laneX,
  };
}
