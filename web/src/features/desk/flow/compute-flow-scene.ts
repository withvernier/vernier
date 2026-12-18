import type { DeskSheet } from "@/features/desk/sliding-desk";
import {
  buildBezierPath,
  buildOverlapArchPath,
  buildTrunkBranchPath,
  round1,
  type FlowTone,
} from "@/features/desk/flow-geometry";
import {
  type WireState,
  type ComputedWire,
  type ComputedPort,
  type FlowScene,
  STATE_PRIORITY,
} from "./flow-types";
import { createFlowWireRouting } from "./flow-wire-routing";
import type { RawFlowWire } from "./flow-types";
import { measureFlow } from "./measure-flow";
import { routeSheetWires } from "./sheet-wire-routes";
import { routeGhostWires } from "./ghost-wire-routes";

function collectFlowPorts(
  wires: ComputedWire[],
  width: number,
  height: number,
): ComputedPort[] {
  const portMap = new Map<string, ComputedPort>();
  const spatialBucketToId = new Map<string, string>();
  const registerPort = (
    semanticId: string,
    x: number,
    y: number,
    tone: FlowTone,
    state: WireState,
    isGhost: boolean,
    geomOpacity: number,
  ) => {
    if (x < -2 || x > width + 2 || y < 0 || y > height) return;
    const bx = Math.round(x / 2) * 2;
    const by = Math.round(y / 2) * 2;
    const bucketKey = `${bx}:${by}`;
    const existingId = portMap.has(semanticId)
      ? semanticId
      : spatialBucketToId.get(bucketKey);
    const existing = existingId ? portMap.get(existingId) : undefined;
    if (!existing) {
      portMap.set(semanticId, {
        id: semanticId,
        x,
        y,
        tone,
        state,
        isGhost,
        geomOpacity,
      });
      spatialBucketToId.set(bucketKey, semanticId);
    } else {
      existing.geomOpacity = Math.max(existing.geomOpacity, geomOpacity);
      if (STATE_PRIORITY[state] > STATE_PRIORITY[existing.state]) {
        existing.state = state;
        existing.tone = tone;
        existing.isGhost = isGhost;
      } else if (
        STATE_PRIORITY[state] === STATE_PRIORITY[existing.state] &&
        existing.tone === "neutral" &&
        tone !== "neutral"
      ) {
        existing.tone = tone;
      }
    }
  };

  for (const wire of wires) {
    const isGhost = wire.kind === "anchor-ghost";
    registerPort(
      wire.srcPortId,
      wire.x1,
      wire.y1,
      wire.tone,
      wire.state,
      isGhost,
      wire.geomOpacity,
    );
    registerPort(
      wire.tgtPortId,
      wire.x2,
      wire.y2,
      wire.tone,
      wire.state,
      isGhost,
      wire.geomOpacity,
    );
  }

  return Array.from(portMap.values()).sort(
    (a, b) => STATE_PRIORITY[a.state] - STATE_PRIORITY[b.state],
  );
}

export function computeFlowScene(
  containerEl: HTMLDivElement,
  trackEl: HTMLDivElement,
  sheets: DeskSheet[],
  focusedSheetId: string,
  hoveredTargetId: string | null,
  ghostAnchorSheetId: string | null,
  prevWireModes: Map<string, "gutter" | "arch">,
): FlowScene {
  const containerRect = containerEl.getBoundingClientRect();
  const width = containerRect.width;
  const height = containerRect.height;

  if (width <= 0 || height <= 0 || sheets.length === 0) {
    return {
      width: Math.max(0, width),
      height: Math.max(0, height),
      maskRects: [],
      wires: [],
      ports: [],
      fingerprint: "empty",
    };
  }

  const measurement = measureFlow({
    containerRect,
    width,
    trackEl,
    sheets,
    hoveredTargetId,
  });
  const { maskRects, sheetBounds } = measurement;
  const routing = createFlowWireRouting(
    containerRect,
    sheetBounds,
    prevWireModes,
  );
  const { rawWires, archCountBySourceId, pushWireIfValid } = routing;

  routeSheetWires({ focusedSheetId, pushWireIfValid, measurement });
  routeGhostWires({
    containerRect,
    width,
    height,
    ghostAnchorSheetId,
    rawWires,
    archCountBySourceId,
    pushWireIfValid,
    measurement,
  });
  routing.pruneModes();

  // Resolve final wire states (dim non-matching wires gently when another wire is hovered).
  const hasAnyIlluminated = rawWires.some((w) => w.isIlluminated);
  const wires = rawWires.map((wire) => renderFlowWire(wire, hasAnyIlluminated));

  // Sort wires so illuminated paths always render on top of idle/dimmed ones.
  wires.sort((a, b) => STATE_PRIORITY[a.state] - STATE_PRIORITY[b.state]);

  // Semantic port IDs + 2px spatial deduplication (eliminates 60Hz port remounting during scroll!).
  const ports = collectFlowPorts(wires, width, height);

  // Build compact geometric fingerprint to detect when spring/width transitions have settled.
  const fingerprint =
    `${round1(width)}x${round1(height)}|` +
    maskRects.map((r) => `${r.x},${r.y},${r.width},${r.height}`).join(";") +
    "|" +
    wires.map((w) => `${w.id}:${w.d}:${w.state}`).join(";");

  return { width, height, maskRects, wires, ports, fingerprint };
}

function renderFlowWire(
  w: RawFlowWire,
  hasAnyIlluminated: boolean,
): ComputedWire {
  let state: WireState = "idle";
  if (w.isIlluminated) {
    state = "illuminated";
  } else if (hasAnyIlluminated) {
    state = "dimmed";
  } else if (w.isFocused) {
    state = "focused";
  }
  return {
    id: w.id,
    domKey: `${w.id}::${w.isArch ? "arch" : "gutter"}`,
    kind: w.kind,
    tone: w.tone,
    state,
    dashed: w.dashed,
    isArch: w.isArch,
    spanCount: w.spanCount,
    geomOpacity: w.geomOpacity,
    staggerIndex: w.staggerIndex,
    srcPortId: w.srcPortId,
    tgtPortId: w.tgtPortId,
    d: w.isArch
      ? buildOverlapArchPath(w.x1, w.y1, w.x2, w.y2, w.spanCount)
      : w.kind === "anchor-ghost"
        ? buildTrunkBranchPath(w.x1, w.y1, w.x2, w.y2)
        : buildBezierPath(w.x1, w.y1, w.x2, w.y2),
    x1: w.x1,
    y1: w.y1,
    x2: w.x2,
    y2: w.y2,
    sourceSheetIdx: w.sourceSheetIdx,
    targetSheetIdx: w.targetSheetIdx,
  };
}
