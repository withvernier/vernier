import { round1 } from "@/features/desk/flow-geometry";
import {
  SVG_NS,
  type ComputedPort,
  type ComputedWire,
  type PortDomHandle,
  type WireDomHandle,
} from "./flow-types";
import {
  getWireVisualStyle,
  getPortVisualStyle,
  createPulseGroup,
} from "./flow-svg-style";

type FlowTransitions = {
  reducedMotion: boolean;
  immediate: boolean;
  transitionCss: string;
  cleanupGhost: (key: string) => void;
  retireToGhost: (
    key: string,
    el: SVGElement,
    layer: SVGGElement,
    reducedMotion: boolean,
    durationMs: number,
  ) => void;
};

type WireLayers = {
  wiresLayer: SVGGElement;
  archesLayer: SVGGElement;
  exitingWiresLayer: SVGGElement;
  exitingArchesLayer: SVGGElement;
};

type WireHandleOptions = Pick<
  FlowTransitions,
  "reducedMotion" | "transitionCss" | "cleanupGhost"
> &
  Pick<WireLayers, "wiresLayer" | "archesLayer"> & {
    uid: string;
    pathSeqRef: { current: number };
    easeLuxury: string;
  };

function animateWireDrawIn(
  handle: WireDomHandle,
  wire: ComputedWire,
  easeLuxury: string,
) {
  if (!wire.dashed) {
    handle.corePath.setAttribute("pathLength", "100");
    handle.haloPath.setAttribute("pathLength", "100");
    const dur = wire.isArch ? 195 : 235;
    for (const p of [handle.corePath, handle.haloPath]) {
      const anim = p.animate(
        [
          { strokeDasharray: "100 104", strokeDashoffset: 102, opacity: 0 },
          {
            strokeDasharray: "100 104",
            strokeDashoffset: 80,
            opacity: 1,
            offset: 0.2,
          },
          { strokeDasharray: "100 104", strokeDashoffset: 0, opacity: 1 },
        ],
        { duration: dur, easing: easeLuxury },
      );
      const clearPathLength = () => p.removeAttribute("pathLength");
      anim.onfinish = clearPathLength;
      anim.oncancel = clearPathLength;
    }
  } else {
    const delayMs = Math.min(wire.staggerIndex, 5) * 22;
    handle.corePath.animate(
      [
        { strokeDashoffset: 16, opacity: 0 },
        { strokeDashoffset: 0, opacity: 1 },
      ],
      { duration: 230, delay: delayMs, easing: easeLuxury, fill: "backwards" },
    );
  }
}

function syncLayerOrder(layer: SVGGElement, ordered: Element[]) {
  for (let i = 0; i < ordered.length; i++) {
    const node = ordered[i];
    const curAtSlot = layer.children[i] ?? null;
    if (curAtSlot !== node) {
      layer.insertBefore(node, curAtSlot);
    }
  }
}

function createWireHandle(
  wire: ComputedWire,
  opts: WireHandleOptions,
): WireDomHandle {
  const {
    cleanupGhost,
    uid,
    pathSeqRef,
    reducedMotion,
    easeLuxury,
    transitionCss,
    archesLayer,
    wiresLayer,
  } = opts;
  cleanupGhost(`w:${wire.domKey}`);
  const pathId = `dfp-${uid}-${++pathSeqRef.current}`;
  const group = document.createElementNS(SVG_NS, "g");
  group.setAttribute("data-flow-wire", wire.id);

  const haloPath = document.createElementNS(SVG_NS, "path");
  haloPath.setAttribute("fill", "none");
  haloPath.setAttribute("stroke-linecap", "round");
  haloPath.setAttribute("stroke-width", "5.5");
  haloPath.style.transition = reducedMotion
    ? "none"
    : `stroke-opacity 200ms ${easeLuxury}`;

  const corePath = document.createElementNS(SVG_NS, "path");
  corePath.setAttribute("id", pathId);
  corePath.setAttribute("fill", "none");
  corePath.setAttribute("stroke-linecap", "round");
  corePath.style.transition = transitionCss;

  group.appendChild(haloPath);
  group.appendChild(corePath);
  const targetLayer = wire.isArch ? archesLayer : wiresLayer;
  targetLayer.appendChild(group);
  return {
    group,
    haloPath,
    corePath,
    pulseGroup: null,
    pathId,
    isArch: wire.isArch,
    lastD: "",
    lastStyleKey: "",
    lastGeomOpacity: -1,
  };
}

function updateWireHandle(
  handle: WireDomHandle,
  wire: ComputedWire,
  reducedMotion: boolean,
) {
  const vis = getWireVisualStyle(wire);
  const showPulse = vis.showPulse && !reducedMotion;
  const styleKey = `${vis.stroke}|${vis.strokeWidth}|${vis.strokeOpacity}|${vis.dashArray}|${vis.haloOpacity}|${showPulse ? 1 : 0}`;
  if (handle.lastD !== wire.d) {
    handle.haloPath.setAttribute("d", wire.d);
    handle.corePath.setAttribute("d", wire.d);
    handle.lastD = wire.d;
  }

  const geomOp = round1(wire.geomOpacity);
  if (handle.lastGeomOpacity !== geomOp) {
    handle.group.style.opacity = String(geomOp);
    handle.lastGeomOpacity = geomOp;
  }

  if (handle.lastStyleKey !== styleKey) {
    handle.haloPath.setAttribute("stroke", vis.stroke);
    handle.haloPath.setAttribute("stroke-opacity", String(vis.haloOpacity));

    handle.corePath.setAttribute("stroke", vis.stroke);
    handle.corePath.setAttribute("stroke-width", String(vis.strokeWidth));
    handle.corePath.setAttribute("stroke-opacity", String(vis.strokeOpacity));
    if (vis.dashArray === "none") {
      handle.corePath.removeAttribute("stroke-dasharray");
    } else {
      // Strip any residual pathLength before applying CSS pixel dashes (Safari/WebKit scaling bug).
      handle.corePath.removeAttribute("pathLength");
      handle.haloPath.removeAttribute("pathLength");
      handle.corePath.setAttribute("stroke-dasharray", vis.dashArray);
    }

    if (showPulse) {
      if (handle.pulseGroup) {
        handle.pulseGroup.remove();
      }
      const pulse = createPulseGroup(handle.pathId, vis.stroke);
      handle.group.appendChild(pulse);
      handle.pulseGroup = pulse;
    } else if (handle.pulseGroup) {
      handle.pulseGroup.remove();
      handle.pulseGroup = null;
    }

    handle.lastStyleKey = styleKey;
  }
}

export function reconcileFlowWires(
  wires: ComputedWire[],
  wireHandles: Map<string, WireDomHandle>,
  opts: FlowTransitions &
    WireLayers &
    WireHandleOptions & { animateDrawIn: boolean },
) {
  const {
    wiresLayer,
    archesLayer,
    exitingWiresLayer,
    exitingArchesLayer,
    reducedMotion,
    immediate,
    animateDrawIn,
    easeLuxury,
    retireToGhost,
  } = opts;
  const nextWireKeys = new Set<string>();
  const desiredGutterNodes: SVGGElement[] = [];
  const desiredArchNodes: SVGGElement[] = [];
  for (const wire of wires) {
    const domKey = wire.domKey;
    nextWireKeys.add(domKey);
    let handle = wireHandles.get(domKey);
    const isNewHandle = !handle;
    if (!handle) {
      handle = createWireHandle(wire, opts);
      wireHandles.set(domKey, handle);
    }
    updateWireHandle(handle, wire, reducedMotion);

    // Choreographed WAAPI draw-in for newly appearing wires (cleanly removes pathLength for Safari/WebKit!)
    if (
      isNewHandle &&
      animateDrawIn &&
      typeof handle.corePath.animate === "function"
    ) {
      animateWireDrawIn(handle, wire, easeLuxury);
    } else if (isNewHandle && !reducedMotion && !immediate) {
      handle.group.setAttribute("class", "desk-flow-enter");
    }

    if (wire.isArch) {
      desiredArchNodes.push(handle.group);
    } else {
      desiredGutterNodes.push(handle.group);
    }
  }
  for (const [domKey, handle] of wireHandles) {
    if (!nextWireKeys.has(domKey)) {
      if (handle.pulseGroup) {
        handle.pulseGroup.remove();
        handle.pulseGroup = null;
      }
      handle.corePath.removeAttribute("id");
      wireHandles.delete(domKey);
      if (immediate) {
        handle.group.remove();
      } else {
        retireToGhost(
          `w:${domKey}`,
          handle.group,
          handle.isArch ? exitingArchesLayer : exitingWiresLayer,
          reducedMotion,
          135,
        );
      }
    }
  }

  syncLayerOrder(wiresLayer, desiredGutterNodes);
  syncLayerOrder(archesLayer, desiredArchNodes);
}

export function reconcileFlowPorts(
  ports: ComputedPort[],
  portHandles: Map<string, PortDomHandle>,
  opts: FlowTransitions & {
    portsLayer: SVGGElement;
    exitingPortsLayer: SVGGElement;
  },
) {
  const {
    portsLayer,
    exitingPortsLayer,
    reducedMotion,
    immediate,
    transitionCss,
    cleanupGhost,
    retireToGhost,
  } = opts;
  const nextPortIds = new Set<string>();
  const desiredPortNodes: SVGCircleElement[] = [];

  for (const port of ports) {
    nextPortIds.add(port.id);
    const vis = getPortVisualStyle(port);
    const cx = round1(port.x);
    const cy = round1(port.y);
    const op = round1(port.geomOpacity);
    const key = `${cx},${cy}|${op}|${vis.r}|${vis.fill}|${vis.fillOpacity}|${vis.stroke}|${vis.strokeWidth}|${vis.strokeOpacity}`;

    let handle = portHandles.get(port.id);
    if (!handle) {
      cleanupGhost(`p:${port.id}`);
      const circle = document.createElementNS(SVG_NS, "circle");
      circle.style.transition = transitionCss;
      if (!reducedMotion && !immediate) {
        circle.setAttribute("class", "desk-flow-enter");
      }
      portsLayer.appendChild(circle);
      handle = { circle, lastKey: "" };
      portHandles.set(port.id, handle);
    }

    if (handle.lastKey !== key) {
      handle.circle.setAttribute("cx", String(cx));
      handle.circle.setAttribute("cy", String(cy));
      handle.circle.setAttribute("r", String(vis.r));
      handle.circle.setAttribute("fill", vis.fill);
      handle.circle.setAttribute("fill-opacity", String(vis.fillOpacity));
      handle.circle.setAttribute("stroke", vis.stroke);
      handle.circle.setAttribute("stroke-width", String(vis.strokeWidth));
      handle.circle.setAttribute("stroke-opacity", String(vis.strokeOpacity));
      handle.circle.style.opacity = String(op);
      handle.lastKey = key;
    }

    desiredPortNodes.push(handle.circle);
  }

  for (const [id, handle] of portHandles) {
    if (!nextPortIds.has(id)) {
      portHandles.delete(id);
      if (immediate) {
        handle.circle.remove();
      } else {
        retireToGhost(
          `p:${id}`,
          handle.circle,
          exitingPortsLayer,
          reducedMotion,
          120,
        );
      }
    }
  }

  syncLayerOrder(portsLayer, desiredPortNodes);
}
