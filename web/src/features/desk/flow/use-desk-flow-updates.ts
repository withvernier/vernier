import * as React from "react";
import { getHoveredLinkSheet } from "@/lib/hover-link-store";
import { computeFlowScene } from "./compute-flow-scene";
import type { DeskFlowLinesProps } from "./flow-types";
import type { DeskFlowDom } from "./use-desk-flow-dom";
import {
  attachDeskFlowEvents,
  attachDeskFlowObservers,
} from "./flow-observers";
import {
  browserFlowFrameClock,
  createFlowFrameScheduler,
} from "./flow-frame-scheduler";

type FlowInput = Pick<
  DeskFlowLinesProps,
  "sheets" | "focusedSheetId" | "hoveredTargetId" | "ghostAnchorSheetId"
> & {
  disabled: boolean;
};

function readFlowScene(
  containerEl: HTMLDivElement,
  trackEl: HTMLDivElement,
  input: FlowInput,
  modes: DeskFlowDom["prevWireModesRef"]["current"],
) {
  if (input.disabled) return null;
  return computeFlowScene(
    containerEl,
    trackEl,
    input.sheets,
    input.focusedSheetId,
    input.hoveredTargetId,
    input.ghostAnchorSheetId,
    modes,
  );
}

function useFlowReducedMotion(
  {
    containerRef,
    trackRef,
  }: Pick<DeskFlowLinesProps, "containerRef" | "trackRef">,
  latestPropsRef: React.RefObject<FlowInput>,
  {
    applySceneToDom,
    reducedMotionRef,
    prevWireModesRef,
  }: Pick<
    DeskFlowDom,
    "applySceneToDom" | "reducedMotionRef" | "prevWireModesRef"
  >,
) {
  React.useEffect(() => {
    if (typeof window === "undefined" || !window.matchMedia) return;
    const mq = window.matchMedia("(prefers-reduced-motion: reduce)");
    reducedMotionRef.current = mq.matches;
    const onChange = (e: MediaQueryListEvent) => {
      reducedMotionRef.current = e.matches;
      const containerEl = containerRef.current;
      const trackEl = trackRef.current;
      if (!containerEl || !trackEl) return;
      const scene = readFlowScene(
        containerEl,
        trackEl,
        latestPropsRef.current,
        prevWireModesRef.current,
      );
      if (scene) applySceneToDom(scene);
    };
    mq.addEventListener("change", onChange);
    return () => mq.removeEventListener("change", onChange);
  }, [
    applySceneToDom,
    containerRef,
    trackRef,
    reducedMotionRef,
    prevWireModesRef,
    latestPropsRef,
  ]);
}

function resetDeskFlowDomState({
  wireHandlesRef,
  portHandlesRef,
  exitingHandlesRef,
  prevWireModesRef,
  hasInitialSceneRef,
  maskRectNodesRef,
  lastMaskKeyRef,
  lastSizeRef,
  cleanupGhost,
}: Pick<
  DeskFlowDom,
  | "wireHandlesRef"
  | "portHandlesRef"
  | "exitingHandlesRef"
  | "prevWireModesRef"
  | "hasInitialSceneRef"
  | "maskRectNodesRef"
  | "lastMaskKeyRef"
  | "lastSizeRef"
  | "cleanupGhost"
>) {
  for (const handle of wireHandlesRef.current.values()) {
    handle.group.remove();
  }
  wireHandlesRef.current.clear();
  for (const handle of portHandlesRef.current.values()) {
    handle.circle.remove();
  }
  portHandlesRef.current.clear();
  for (const k of Array.from(exitingHandlesRef.current.keys())) {
    cleanupGhost(k);
  }
  prevWireModesRef.current.clear();
  hasInitialSceneRef.current = false;
  for (const node of maskRectNodesRef.current) {
    node.remove();
  }
  maskRectNodesRef.current = [];
  lastMaskKeyRef.current = "";
  lastSizeRef.current = { w: -1, h: -1 };
}

function useLatestFlowInput({
  sheets,
  focusedSheetId,
  hoveredTargetId,
  ghostAnchorSheetId,
  disabled,
}: FlowInput) {
  // Latest props ref so passive scroll/resize handlers read fresh values with ZERO re-binding.
  const latestPropsRef = React.useRef({
    sheets,
    focusedSheetId,
    hoveredTargetId: hoveredTargetId ?? getHoveredLinkSheet(),
    ghostAnchorSheetId,
    disabled,
  });
  latestPropsRef.current = {
    sheets,
    focusedSheetId,
    hoveredTargetId: hoveredTargetId ?? getHoveredLinkSheet(),
    ghostAnchorSheetId,
    disabled,
  };
  return latestPropsRef;
}

function useTopologySettle(
  triggerSettleRef: React.RefObject<((durationMs?: number) => void) | null>,
  {
    disabled,
    sheets,
    ghostAnchorSheetId,
    ghostSyncKey,
    focusedSheetId,
  }: Pick<
    DeskFlowLinesProps,
    | "disabled"
    | "sheets"
    | "ghostAnchorSheetId"
    | "ghostSyncKey"
    | "focusedSheetId"
  >,
) {
  // Trigger settle when sheet topology, anchor, or ghost rail lens/expansion changes.
  React.useEffect(() => {
    if (disabled) return;
    triggerSettleRef.current?.(720);
  }, [disabled, sheets, ghostAnchorSheetId, ghostSyncKey, triggerSettleRef]);

  // Trigger crisp settle when focus changes (covers smooth horizontal scroll on focus!).
  React.useEffect(() => {
    if (disabled) return;
    triggerSettleRef.current?.(240);
  }, [disabled, focusedSheetId, triggerSettleRef]);
}

function attachFlowPipeline({
  containerEl,
  trackEl,
  scheduler,
  triggerSettleRef,
  syncRef,
  onHover,
  reset,
}: {
  containerEl: HTMLDivElement;
  trackEl: HTMLDivElement;
  scheduler: ReturnType<typeof createFlowFrameScheduler>;
  triggerSettleRef: React.RefObject<((durationMs?: number) => void) | null>;
  syncRef: DeskFlowLinesProps["syncRef"];
  onHover: (target: string | null) => void;
  reset: () => void;
}) {
  triggerSettleRef.current = scheduler.scheduleSettle;
  if (syncRef) syncRef.current = scheduler.scheduleSettle;

  const events = attachDeskFlowEvents(trackEl, {
    syncNow: scheduler.syncNow,
    scheduleSettle: scheduler.scheduleSettle,
    scheduleSingle: scheduler.scheduleSingle,
    onHover,
  });
  const detachObservers = attachDeskFlowObservers(
    containerEl,
    trackEl,
    scheduler.scheduleSettle,
  );
  const onVisibilityChange = () => {
    if (document.hidden) {
      scheduler.pause();
    } else {
      scheduler.resume();
    }
  };
  if (typeof document !== "undefined") {
    document.addEventListener("visibilitychange", onVisibilityChange);
  }
  scheduler.scheduleSettle(420);

  return () => {
    if (typeof document !== "undefined") {
      document.removeEventListener("visibilitychange", onVisibilityChange);
    }
    events.detachHover();
    triggerSettleRef.current = null;
    if (syncRef) syncRef.current = null;
    scheduler.cancelFrame();
    events.detachListeners();
    detachObservers();
    reset();
  };
}

export function useDeskFlowUpdates(
  props: DeskFlowLinesProps,
  dom: DeskFlowDom,
) {
  const {
    containerRef,
    trackRef,
    sheets,
    focusedSheetId,
    hoveredTargetId,
    ghostAnchorSheetId,
    ghostSyncKey = "",
    disabled = false,
    syncRef,
  } = props;
  const {
    reducedMotionRef,
    wireHandlesRef,
    portHandlesRef,
    exitingHandlesRef,
    prevWireModesRef,
    hasInitialSceneRef,
    maskRectNodesRef,
    lastMaskKeyRef,
    lastSizeRef,
    cleanupGhost,
    applySceneToDom,
  } = dom;

  const latestPropsRef = useLatestFlowInput({
    sheets,
    focusedSheetId,
    hoveredTargetId,
    ghostAnchorSheetId,
    disabled,
  });

  useFlowReducedMotion({ containerRef, trackRef }, latestPropsRef, {
    applySceneToDom,
    reducedMotionRef,
    prevWireModesRef,
  });

  // Scheduler ref so prop-change effects can trigger either a single frame or a spring settle loop.
  const triggerSettleRef = React.useRef<((durationMs?: number) => void) | null>(
    null,
  );
  const lastSettleStartRef = React.useRef<number>(0);

  // Main imperative observer & rAF lifecycle.
  React.useEffect(() => {
    if (disabled) return;
    const containerEl = containerRef.current;
    const trackEl = trackRef.current;
    if (!containerEl || !trackEl) return;

    const scheduler = createFlowFrameScheduler({
      clock: browserFlowFrameClock,
      readScene: () =>
        readFlowScene(
          containerEl,
          trackEl,
          latestPropsRef.current,
          prevWireModesRef.current,
        ),
      applyScene: applySceneToDom,
      lastSettleStartRef,
    });
    return attachFlowPipeline({
      containerEl,
      trackEl,
      scheduler,
      triggerSettleRef,
      syncRef,
      onHover: (target) => {
        latestPropsRef.current.hoveredTargetId = target;
      },
      reset: () =>
        resetDeskFlowDomState({
          wireHandlesRef,
          portHandlesRef,
          exitingHandlesRef,
          prevWireModesRef,
          hasInitialSceneRef,
          maskRectNodesRef,
          lastMaskKeyRef,
          lastSizeRef,
          cleanupGhost,
        }),
    });
  }, [
    disabled,
    containerRef,
    trackRef,
    applySceneToDom,
    syncRef,
    cleanupGhost,
    wireHandlesRef,
    portHandlesRef,
    exitingHandlesRef,
    prevWireModesRef,
    hasInitialSceneRef,
    maskRectNodesRef,
    lastMaskKeyRef,
    lastSizeRef,
    latestPropsRef,
  ]);

  useTopologySettle(triggerSettleRef, {
    disabled,
    sheets,
    ghostAnchorSheetId,
    ghostSyncKey,
    focusedSheetId,
  });
}
