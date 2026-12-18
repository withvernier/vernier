import {
  computeVisibleRightEdges,
  expandHoveredTargetIds,
  inferGhostTargetId,
  parseGhostTone,
  round1,
  type FlowTone,
  type SheetHorizontalBounds,
} from "@/features/desk/flow-geometry";
import { type MaskRect, type SheetMeasure } from "./flow-types";
import type { DeskFlowLinesProps } from "./flow-types";

interface MeasuredGhost {
  id: string;
  el: HTMLElement;
  rect: DOMRect;
  tone: FlowTone;
  targetId: string | null;
}

function buildFlowMaskRects(
  measuredSheets: SheetMeasure[],
  measuredGhosts: MeasuredGhost[],
  containerRect: DOMRect,
  width: number,
  ghostColumnRect: DOMRect | null,
): MaskRect[] {
  const maskRects: MaskRect[] = [];
  for (const m of measuredSheets) {
    const mx = m.rect.left - containerRect.left + 1;
    const my = m.rect.top - containerRect.top + 1;
    const mw = Math.max(0, m.visibleRight - m.rect.left - 2);
    const mh = Math.max(0, m.rect.height - 2);
    if (mw > 0 && mx + mw >= -4 && mx <= width + 4) {
      maskRects.push({
        x: round1(mx),
        y: round1(my),
        width: round1(mw),
        height: round1(mh),
        rx: 15,
      });
    }
  }
  const ghostClipTopLocal = ghostColumnRect
    ? ghostColumnRect.top - containerRect.top
    : 0;
  const ghostClipBottomLocal = ghostColumnRect
    ? ghostColumnRect.bottom - containerRect.top
    : Number.POSITIVE_INFINITY;
  for (const g of measuredGhosts) {
    const mx = g.rect.left - containerRect.left + 1;
    const rawTop = g.rect.top - containerRect.top + 1;
    const rawBottom = g.rect.bottom - containerRect.top - 1;
    const my = Math.max(rawTop, ghostClipTopLocal);
    const mBottom = Math.min(rawBottom, ghostClipBottomLocal);
    const mw = Math.max(0, g.rect.width - 2);
    const mh = Math.max(0, mBottom - my);
    if (mh > 2 && mx + mw >= -4 && mx <= width + 4) {
      maskRects.push({
        x: round1(mx),
        y: round1(my),
        width: round1(mw),
        height: round1(mh),
        rx: 15,
      });
    }
  }
  return maskRects;
}

export function measureFlow({
  containerRect,
  width,
  trackEl,
  sheets,
  hoveredTargetId,
}: {
  containerRect: DOMRect;
  width: number;
  trackEl: HTMLDivElement;
  sheets: DeskFlowLinesProps["sheets"];
  hoveredTargetId: DeskFlowLinesProps["hoveredTargetId"];
}) {
  // Batch-read all LIVE sheet rects first to avoid layout thrashing.
  // Skip exiting AnimatePresence popLayout nodes via dataset/inline styles (zero per-frame getComputedStyle!)
  // so wires NEVER attach to or get masked by an outgoing sheet fading out behind the new one.
  const sheetDomMap = new Map<string, HTMLElement>();
  const sheetNodes = trackEl.querySelectorAll<HTMLElement>("[data-sheet-id]");
  for (const node of sheetNodes) {
    const id = node.dataset.sheetId;
    if (!id) continue;
    if (node.dataset.exiting === "true") continue;
    if (
      node.style.position === "absolute" ||
      node.style.pointerEvents === "none" ||
      node.style.opacity === "0"
    ) {
      continue;
    }
    sheetDomMap.set(id, node);
  }

  const measuredSheets: SheetMeasure[] = [];
  const sheetById = new Map<string, SheetMeasure>();
  for (let idx = 0; idx < sheets.length; idx++) {
    const sheet = sheets[idx];
    const el = sheetDomMap.get(sheet.id);
    if (!el) continue;
    const rect = el.getBoundingClientRect();
    if (rect.width < 4 || rect.height < 4) continue;
    const m: SheetMeasure = {
      sheet,
      idx,
      el,
      rect,
      visibleRight: rect.right,
      collapsed: el.dataset.collapsed === "true",
      dragging: el.dataset.dragging === "true",
    };
    measuredSheets.push(m);
    sheetById.set(sheet.id, m);
  }

  // Compute each sheet's ACTUAL visible right edge after sticky paper-deck clip-path & drag lift
  // without exposing a tucked 640px sheet tail as a bogus mask cutout erasing neighbor gutter wires.
  const computedVisibleRights = computeVisibleRightEdges(
    measuredSheets.map((m) => ({
      left: m.rect.left,
      right: m.rect.right,
      dragging: m.dragging,
    })),
  );
  const sheetBounds: SheetHorizontalBounds[] = measuredSheets.map((m, i) => {
    m.visibleRight = computedVisibleRights[i] ?? m.rect.right;
    return {
      idx: m.idx,
      left: m.rect.left,
      right: m.rect.right,
      visibleRight: m.visibleRight,
      dragging: m.dragging,
    };
  });

  // Read Ghost Scroll Viewport & Ghost Cards (use inner scrollable list so fixed header never clips wires!).
  const ghostColumnEl = trackEl.querySelector<HTMLElement>("[data-ghost-column]");
  const ghostScrollEl =
    trackEl.querySelector<HTMLElement>("[data-ghost-scroll]") ?? ghostColumnEl;
  const ghostColumnRect = ghostScrollEl ? ghostScrollEl.getBoundingClientRect() : null;
  const ghostCardNodes = trackEl.querySelectorAll<HTMLElement>("[data-flow-ghost-id]");
  const measuredGhosts: MeasuredGhost[] = [];

  for (const cardEl of ghostCardNodes) {
    const ghostId = cardEl.dataset.flowGhostId;
    if (!ghostId) continue;
    const rect = cardEl.getBoundingClientRect();
    if (rect.width < 4 || rect.height < 4) continue;
    measuredGhosts.push({
      id: ghostId,
      el: cardEl,
      rect,
      tone: parseGhostTone(cardEl.dataset.flowGhostTone, ghostId),
      targetId: inferGhostTargetId(ghostId, cardEl.dataset.flowGhostTarget),
    });
  }

  // Expand hovered target ID across ghost IDs and their canonical targetIds for bidirectional resonance.
  const activeHoverIds = expandHoveredTargetIds(hoveredTargetId, measuredGhosts);

  // Build SVG mask punch-outs using each sheet's ACTUAL visible width (never its clipped tucked tail!)
  // so no Bezier wire can paint over text inside cards AND buried sheets never erase wires in open gaps.
  const maskRects = buildFlowMaskRects(
    measuredSheets,
    measuredGhosts,
    containerRect,
    width,
    ghostColumnRect,
  );

  return {
    measuredSheets,
    sheetById,
    sheetBounds,
    ghostColumnRect,
    measuredGhosts,
    activeHoverIds,
    maskRects,
  };
}

export type FlowMeasurement = ReturnType<typeof measureFlow>;
