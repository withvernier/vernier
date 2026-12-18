import * as React from "react";
import type { DeskSheet } from "@/features/desk/sliding-desk";
import { type FlowTone } from "@/features/desk/flow-geometry";

export const SVG_NS = "http://www.w3.org/2000/svg";
export const XLINK_NS = "http://www.w3.org/1999/xlink";

export interface DeskFlowLinesProps {
  containerRef: React.RefObject<HTMLDivElement | null>;
  trackRef: React.RefObject<HTMLDivElement | null>;
  sheets: DeskSheet[];
  focusedSheetId: string;
  hoveredTargetId: string | null;
  ghostAnchorSheetId: string | null;
  /** Changes whenever the ghost rail lens/expansion/archive toggles so wires re-settle immediately. */
  ghostSyncKey?: string;
  disabled?: boolean;
  /** Optional imperative handle allowing parent motion callbacks to trigger zero-lag wire re-sync. */
  syncRef?: React.MutableRefObject<((durationMs?: number) => void) | null>;
}

export type WireKind = "stream-entity" | "sheet-sibling" | "anchor-ghost";
export type WireState = "dimmed" | "idle" | "focused" | "illuminated";

export interface MaskRect {
  x: number;
  y: number;
  width: number;
  height: number;
  rx: number;
}

export interface ComputedWire {
  id: string;
  domKey: string;
  kind: WireKind;
  tone: FlowTone;
  state: WireState;
  dashed: boolean;
  isArch: boolean;
  spanCount: number;
  geomOpacity: number;
  staggerIndex: number;
  srcPortId: string;
  tgtPortId: string;
  d: string;
  x1: number;
  y1: number;
  x2: number;
  y2: number;
  sourceSheetIdx: number;
  targetSheetIdx: number;
}

export interface ComputedPort {
  id: string;
  x: number;
  y: number;
  tone: FlowTone;
  state: WireState;
  isGhost: boolean;
  geomOpacity: number;
}

export interface FlowScene {
  width: number;
  height: number;
  maskRects: MaskRect[];
  wires: ComputedWire[];
  ports: ComputedPort[];
  fingerprint: string;
}

export interface SheetMeasure {
  sheet: DeskSheet;
  idx: number;
  el: HTMLElement;
  rect: DOMRect;
  visibleRight: number;
  collapsed: boolean;
  dragging: boolean;
}

export interface WireDomHandle {
  group: SVGGElement;
  haloPath: SVGPathElement;
  corePath: SVGPathElement;
  pulseGroup: SVGGElement | null;
  pathId: string;
  isArch: boolean;
  lastD: string;
  lastStyleKey: string;
  lastGeomOpacity: number;
}

export interface PortDomHandle {
  circle: SVGCircleElement;
  lastKey: string;
}

export interface ExitingGhostEntry {
  el: SVGElement;
  timerId: number;
  anim?: Animation;
}

export const STATE_PRIORITY: Record<WireState, number> = {
  dimmed: 0,
  idle: 1,
  focused: 2,
  illuminated: 3,
};


export type RawFlowWire = {
    id: string;
    kind: WireKind;
    tone: FlowTone;
    dashed: boolean;
    isArch: boolean;
    spanCount: number;
    geomOpacity: number;
    staggerIndex: number;
    srcPortId: string;
    tgtPortId: string;
    x1: number;
    y1: number;
    x2: number;
    y2: number;
    sourceSheetIdx: number;
    targetSheetIdx: number;
    isIlluminated: boolean;
    isFocused: boolean;
  };

export type FlowWireInput = {
    id: string;
    kind: WireKind;
    tone: FlowTone;
    dashed: boolean;
    sourceSheet: SheetMeasure;
    targetSheet?: SheetMeasure;
    targetSheetIdx: number;
    x1Viewport: number;
    y1Viewport: number;
    x2Viewport: number;
    y2Viewport: number;
    gap?: number;
    geomOpacity?: number;
    isIlluminated: boolean;
    isFocused: boolean;
    allowOverlapArch: boolean;
    staggerIndex?: number;
    srcPortId: string;
    tgtPortId: string;
  };
