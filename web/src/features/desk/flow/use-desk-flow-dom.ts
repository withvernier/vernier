import * as React from "react";
import { round1 } from "@/features/desk/flow-geometry";
import {
  SVG_NS,
  type FlowScene,
  type MaskRect,
  type WireDomHandle,
  type PortDomHandle,
  type ExitingGhostEntry,
} from "./flow-types";
import { reconcileFlowPorts, reconcileFlowWires } from "./flow-svg-reconcile";

function reconcileMaskCutouts(
  maskCutouts: SVGGElement,
  rectPool: SVGRectElement[],
  maskRects: MaskRect[],
) {
  for (let i = 0; i < maskRects.length; i++) {
    const mr = maskRects[i];
    let node = rectPool[i];
    if (!node) {
      node = document.createElementNS(SVG_NS, "rect");
      node.setAttribute("fill", "black");
      maskCutouts.appendChild(node);
      rectPool.push(node);
    }
    node.setAttribute("x", String(mr.x));
    node.setAttribute("y", String(mr.y));
    node.setAttribute("width", String(mr.width));
    node.setAttribute("height", String(mr.height));
    node.setAttribute("rx", String(mr.rx));
    node.setAttribute("ry", String(mr.rx));
  }
  while (rectPool.length > maskRects.length) {
    const extra = rectPool.pop();
    extra?.remove();
  }
}

function useFlowLayers() {
  const svgRef = React.useRef<SVGSVGElement | null>(null);
  const maskRef = React.useRef<SVGMaskElement | null>(null);
  const maskBgRef = React.useRef<SVGRectElement | null>(null);
  const maskCutoutsRef = React.useRef<SVGGElement | null>(null);
  const exitingWiresLayerRef = React.useRef<SVGGElement | null>(null);
  const wiresLayerRef = React.useRef<SVGGElement | null>(null);
  const exitingArchesLayerRef = React.useRef<SVGGElement | null>(null);
  const archesLayerRef = React.useRef<SVGGElement | null>(null);
  const exitingPortsLayerRef = React.useRef<SVGGElement | null>(null);
  const portsLayerRef = React.useRef<SVGGElement | null>(null);

  return {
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
  };
}

function useFlowDomResources() {
  const reducedMotionRef = React.useRef<boolean>(false);
  const wireHandlesRef = React.useRef<Map<string, WireDomHandle>>(new Map());
  const portHandlesRef = React.useRef<Map<string, PortDomHandle>>(new Map());
  const exitingHandlesRef = React.useRef<Map<string, ExitingGhostEntry>>(
    new Map(),
  );
  const prevWireModesRef = React.useRef<Map<string, "gutter" | "arch">>(
    new Map(),
  );
  const hasInitialSceneRef = React.useRef<boolean>(false);
  const maskRectNodesRef = React.useRef<SVGRectElement[]>([]);
  const lastMaskKeyRef = React.useRef<string>("");
  const lastSizeRef = React.useRef<{ w: number; h: number }>({ w: -1, h: -1 });
  const pathSeqRef = React.useRef<number>(0);

  const cleanupGhost = React.useCallback((key: string) => {
    const entry = exitingHandlesRef.current.get(key);
    if (!entry) return;
    window.clearTimeout(entry.timerId);
    entry.anim?.cancel();
    entry.el.remove();
    exitingHandlesRef.current.delete(key);
  }, []);

  const retireToGhost = React.useCallback(
    (
      key: string,
      el: SVGElement,
      exitLayer: SVGGElement,
      reducedMotion: boolean,
      durationMs = 155,
    ) => {
      cleanupGhost(key);
      if (reducedMotion || typeof el.animate !== "function") {
        el.remove();
        return;
      }
      const startOpacity = Number(window.getComputedStyle(el).opacity) || 1;
      el.classList.remove("desk-flow-enter");
      exitLayer.appendChild(el);
      const done = () => cleanupGhost(key);
      const anim = el.animate([{ opacity: startOpacity }, { opacity: 0 }], {
        duration: durationMs,
        easing: "cubic-bezier(0.32, 0, 0.67, 0)",
        fill: "forwards",
      });
      anim.onfinish = done;
      const timerId = window.setTimeout(done, durationMs + 80);
      exitingHandlesRef.current.set(key, { el, timerId, anim });
    },
    [cleanupGhost],
  );

  return {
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
    pathSeqRef,
    retireToGhost,
  };
}

type FlowLayers = ReturnType<typeof useFlowLayers>;
type FlowDomResources = ReturnType<typeof useFlowDomResources>;

function getMountedFlowLayers({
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
}: FlowLayers) {
  const svg = svgRef.current;
  const maskEl = maskRef.current;
  const maskBg = maskBgRef.current;
  const maskCutouts = maskCutoutsRef.current;
  const exitingWiresLayer = exitingWiresLayerRef.current;
  const wiresLayer = wiresLayerRef.current;
  const exitingArchesLayer = exitingArchesLayerRef.current;
  const archesLayer = archesLayerRef.current;
  const exitingPortsLayer = exitingPortsLayerRef.current;
  const portsLayer = portsLayerRef.current;
  if (
    !svg ||
    !maskEl ||
    !maskBg ||
    !maskCutouts ||
    !exitingWiresLayer ||
    !wiresLayer ||
    !exitingArchesLayer ||
    !archesLayer ||
    !exitingPortsLayer ||
    !portsLayer
  ) {
    return;
  }
  return {
    svg,
    maskEl,
    maskBg,
    maskCutouts,
    exitingWiresLayer,
    wiresLayer,
    exitingArchesLayer,
    archesLayer,
    exitingPortsLayer,
    portsLayer,
  };
}

type MountedFlowLayers = NonNullable<ReturnType<typeof getMountedFlowLayers>>;

function reconcileFlowScene(
  scene: FlowScene,
  immediate: boolean,
  uid: string,
  layers: MountedFlowLayers,
  resources: Pick<
    FlowDomResources,
    | "reducedMotionRef"
    | "lastSizeRef"
    | "lastMaskKeyRef"
    | "maskRectNodesRef"
    | "cleanupGhost"
    | "retireToGhost"
    | "hasInitialSceneRef"
    | "wireHandlesRef"
    | "portHandlesRef"
    | "pathSeqRef"
  >,
) {
  const {
    svg,
    maskEl,
    maskBg,
    maskCutouts,
    exitingWiresLayer,
    wiresLayer,
    exitingArchesLayer,
    archesLayer,
    exitingPortsLayer,
    portsLayer,
  } = layers;
  const {
    reducedMotionRef,
    lastSizeRef,
    lastMaskKeyRef,
    maskRectNodesRef,
    cleanupGhost,
    retireToGhost,
    hasInitialSceneRef,
    wireHandlesRef,
    portHandlesRef,
    pathSeqRef,
  } = resources;
  const reducedMotion = reducedMotionRef.current;
  const easeLuxury = "cubic-bezier(0.22, 1, 0.36, 1)";
  const transitionCss = reducedMotion
    ? "none"
    : `stroke-opacity 200ms ${easeLuxury}, stroke-width 200ms ${easeLuxury}, fill-opacity 200ms ${easeLuxury}, r 180ms ${easeLuxury}`;

  // 1. Update SVG viewport dimensions only when resized.
  const w = round1(scene.width);
  const h = round1(scene.height);
  if (lastSizeRef.current.w !== w || lastSizeRef.current.h !== h) {
    lastSizeRef.current = { w, h };
    const safeW = Math.max(1, w);
    const safeH = Math.max(1, h);
    svg.setAttribute("viewBox", `0 0 ${safeW} ${safeH}`);
    maskEl.setAttribute("width", String(safeW + 40));
    maskEl.setAttribute("height", String(safeH + 40));
    maskBg.setAttribute("width", String(safeW + 40));
    maskBg.setAttribute("height", String(safeH + 40));
  }

  // 2. Reconcile mask cutout rects ONLY when sheet/ghost bounds actually changed (avoids 20MB Retina mask re-raster on vertical scroll/hover!).
  const maskKey = scene.maskRects
    .map((r) => `${r.x},${r.y},${r.width},${r.height}`)
    .join(";");
  if (lastMaskKeyRef.current !== maskKey) {
    lastMaskKeyRef.current = maskKey;
    reconcileMaskCutouts(
      maskCutouts,
      maskRectNodesRef.current,
      scene.maskRects,
    );
  }

  const transitions = {
    reducedMotion,
    immediate,
    transitionCss,
    cleanupGhost,
    retireToGhost,
  };
  const animateDrawIn =
    hasInitialSceneRef.current && !reducedMotion && !immediate;
  reconcileFlowWires(scene.wires, wireHandlesRef.current, {
    ...transitions,
    wiresLayer,
    archesLayer,
    exitingWiresLayer,
    exitingArchesLayer,
    animateDrawIn,
    easeLuxury,
    uid,
    pathSeqRef,
  });
  reconcileFlowPorts(scene.ports, portHandlesRef.current, {
    ...transitions,
    portsLayer,
    exitingPortsLayer,
  });
  if (scene.wires.length > 0) {
    hasInitialSceneRef.current = true;
  }
}

function useApplyFlowScene(
  uid: string,
  layers: FlowLayers,
  resources: FlowDomResources,
) {
  const {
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
  } = layers;
  const {
    reducedMotionRef,
    lastSizeRef,
    lastMaskKeyRef,
    maskRectNodesRef,
    cleanupGhost,
    retireToGhost,
    hasInitialSceneRef,
    wireHandlesRef,
    portHandlesRef,
    pathSeqRef,
  } = resources;

  return React.useCallback(
    (scene: FlowScene, immediate = false) => {
      const mounted = getMountedFlowLayers({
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
      });
      if (!mounted) return;
      reconcileFlowScene(scene, immediate, uid, mounted, {
        reducedMotionRef,
        lastSizeRef,
        lastMaskKeyRef,
        maskRectNodesRef,
        cleanupGhost,
        retireToGhost,
        hasInitialSceneRef,
        wireHandlesRef,
        portHandlesRef,
        pathSeqRef,
      });
    },
    [
      uid,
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
      reducedMotionRef,
      lastSizeRef,
      lastMaskKeyRef,
      maskRectNodesRef,
      cleanupGhost,
      retireToGhost,
      hasInitialSceneRef,
      wireHandlesRef,
      portHandlesRef,
      pathSeqRef,
    ],
  );
}

export function useDeskFlowDom() {
  const rawUid = React.useId();
  const uid = React.useMemo(
    () => rawUid.replace(/[^a-zA-Z0-9_-]/g, ""),
    [rawUid],
  );
  const maskId = `desk-flow-mask-${uid}`;

  const layers = useFlowLayers();
  const resources = useFlowDomResources();
  const applySceneToDom = useApplyFlowScene(uid, layers, resources);
  const { pathSeqRef, retireToGhost, ...domResources } = resources;
  return { maskId, ...layers, ...domResources, applySceneToDom };
}

export type DeskFlowDom = ReturnType<typeof useDeskFlowDom>;
