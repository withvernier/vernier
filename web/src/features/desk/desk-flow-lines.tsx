import * as React from "react";
import { type DeskFlowLinesProps } from "./flow/flow-types";
import { useDeskFlowDom } from "./flow/use-desk-flow-dom";
import { useDeskFlowUpdates } from "./flow/use-desk-flow-updates";
export type { FlowTone } from "@/features/desk/flow-geometry";
export type { DeskFlowLinesProps } from "./flow/flow-types";

export function DeskFlowLines(props: DeskFlowLinesProps): React.ReactElement | null {
  const { sheets, disabled = false } = props;
  const dom = useDeskFlowDom();
  useDeskFlowUpdates(props, dom);
  const {
    maskId,
    svgRef,
    maskRef,
    maskBgRef,
    maskCutoutsRef,
    exitingWiresLayerRef,
    wiresLayerRef,
    exitingArchesLayerRef,
    archesLayerRef,
    exitingPortsLayerRef,
    portsLayerRef,
  } = dom;

  if (disabled) return null;

  // Sit above all sheets (10 + idx), ghost column (10 + len), and settling/dragging sheets (37/38)
  // while remaining strictly below overlay stage (z-40), peek previews, popovers, and dialogs (z-50).
  const overlayZIndex = Math.min(39, Math.max(39, 12 + sheets.length));

  return (
    <svg
      ref={svgRef}
      aria-hidden="true"
      data-desk-flow-lines="true"
      style={{ zIndex: overlayZIndex }}
      className="pointer-events-none absolute inset-0 h-full w-full overflow-hidden select-none"
    >
      <defs>
        <mask
          ref={maskRef}
          id={maskId}
          maskUnits="userSpaceOnUse"
          x="-20"
          y="-20"
          width="41"
          height="41"
        >
          <rect ref={maskBgRef} x="-20" y="-20" width="41" height="41" fill="white" />
          <g ref={maskCutoutsRef} />
        </mask>
      </defs>

      {/* Layer 1: Gutter Bezier curves & exiting ghosts — strictly masked OUTSIDE all sheet & ghost card interiors */}
      <g ref={exitingWiresLayerRef} mask={`url(#${maskId})`} />
      <g ref={wiresLayerRef} mask={`url(#${maskId})`} />

      {/* Layer 1b: Top-corridor Overlap Arches & exiting ghosts — visible even when sheets stack/overlap */}
      <g ref={exitingArchesLayerRef} />
      <g ref={archesLayerRef} />

      {/* Layer 2: Crisp architectural terminal port dots right on outer card borders */}
      <g ref={exitingPortsLayerRef} />
      <g ref={portsLayerRef} />
    </svg>
  );
}
