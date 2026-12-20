import { AnimatePresence } from "motion/react";
import { DeskFlowLines } from "@/features/desk/desk-flow-lines";
import { cn } from "@/lib/cn";
import type { SlidingDeskProps } from "./sliding/desk-props";
import { useSlidingDesk } from "./sliding/use-sliding-desk";
import { renderDeskPane } from "./sliding/render-desk-pane";
import { DeskConnectionsRail } from "./sliding/desk-connections-rail";
import { DeskSpinePreview } from "./sliding/desk-spine-preview";
import { DeskDecisionDialogs } from "./sliding/desk-decision-dialogs";
export {
  findKnowledgeDoc,
  isIndexedKnowledgeDocPath,
  normalizeKnowledgeDocQuery,
  sheetClusterKey,
  sheetShortLabel,
  sheetAccentClass,
  type DeskSheet,
} from "./sliding/desk-sheets";

export function SlidingDesk(props: SlidingDeskProps) {
  // The initial project can change when the first server snapshot arrives.
  // Read its own drafts before the persistence effect can overwrite them.
  return <ProjectDesk key={props.projectKey} {...props} />;
}

function ProjectDesk(props: SlidingDeskProps) {
  const {
    sheets,
    focusedSheetId,
    linkedSheetId,
  } = props;
  const state = useSlidingDesk(props);
  const {
    showAllConnections,
    showArchivedConnections,
    containerRef,
    fadeShellRef,
    trackRef,
    flowSyncRef,
    overlayOpen,
    ghostContext,
    rightRunwayW,
  } = state;

  return (
    <div
      ref={containerRef}
      className="relative flex h-full min-h-0 flex-1 flex-col overflow-hidden"
    >
      {/* Right-edge soft fade shell wrapping SVG wires + horizontal track (keeps dot-grid & floating overlays crisp!) */}
      <div
        ref={fadeShellRef}
        data-fade-right="false"
        className="desk-track-fade-shell relative flex min-h-0 flex-1 overflow-hidden"
      >
      {/* Spatial Bezier Flow Lines: active on desktop side-by-side layout (>= 860px); off on compact single-sheet viewports */}
      <DeskFlowLines
        containerRef={fadeShellRef}
        trackRef={trackRef}
        sheets={sheets}
        focusedSheetId={focusedSheetId}
        hoveredTargetId={linkedSheetId}
        ghostAnchorSheetId={ghostContext.anchorSheetId}
        ghostSyncKey={`${ghostContext.key}:${showAllConnections}:${showArchivedConnections}`}
        disabled={overlayOpen || state.trackWidth < 860}
        syncRef={flowSyncRef}
      />
      {/* Pure Horizontal Sliding Panes Track — Native Sticky Stacking + Responsive Snap on Small Screens */}
      <div
        ref={trackRef}
        data-desk-track="true"
        inert={overlayOpen || undefined}
        aria-hidden={overlayOpen}
        className={cn(
          "relative flex min-h-0 flex-1 overflow-x-auto overflow-y-hidden transition-[transform,opacity,filter] duration-[260ms] ease-[var(--ease-silk)]",
          state.trackWidth < 768
            ? "px-3 pt-2.5 pb-3 gap-3 snap-x snap-mandatory"
            : "px-4 pt-4 pb-4 gap-6",
          overlayOpen && props.overlayMode !== "search" && "pointer-events-none scale-[0.97] opacity-15 blur-[3px]",
        )}
      >
        <AnimatePresence initial={false} mode="popLayout">
          {sheets.map((sheet, idx) => renderDeskPane(props, state, { sheet, idx }))}
        </AnimatePresence>

        <DeskConnectionsRail props={props} state={state} />

        {/* Exact right-edge scroll runway: stops right when the last sheet reaches its spine stop so Ghost Cards NEVER slide under it! */}
        {rightRunwayW > 0 && (
          <div
            aria-hidden="true"
            className="shrink-0 pointer-events-none"
            style={{ width: `${rightRunwayW}px` }}
          />
        )}
      </div>
      </div>

      <DeskSpinePreview state={state} />
      <DeskDecisionDialogs props={props} state={state} />
    </div>
  );
}
