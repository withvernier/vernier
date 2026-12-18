import { toneToCssVar } from "@/features/desk/flow-geometry";
import { SVG_NS, XLINK_NS, type ComputedWire, type ComputedPort } from "./flow-types";

export function getWireVisualStyle(wire: ComputedWire): {
  stroke: string;
  strokeWidth: number;
  strokeOpacity: number;
  dashArray: string;
  haloOpacity: number;
  showPulse: boolean;
} {
  const stroke = toneToCssVar(wire.tone);
  const isNeutral = wire.tone === "neutral";
  const isDanger = wire.tone === "danger";
  const isGhostWire = wire.kind === "anchor-ghost";

  // 1. Fiber-Optic Hover Spotlight: full semantic color + solid curve + traveling pulse
  if (wire.state === "illuminated") {
    return {
      stroke,
      strokeWidth: 1.9,
      strokeOpacity: 0.96,
      dashArray: "none",
      haloOpacity: isNeutral ? 0.12 : isDanger ? 0.24 : 0.2,
      showPulse: true,
    };
  }

  // 2. Clean Attenuation: non-hovered wires step quietly out of the way
  if (wire.state === "dimmed") {
    return {
      stroke: isDanger ? stroke : "var(--border-strong)",
      strokeWidth: 1.0,
      strokeOpacity: isDanger ? 0.16 : 0.08,
      dashArray: wire.dashed ? "3 4" : "none",
      haloOpacity: 0,
      showPulse: false,
    };
  }

  // 3. Active Conflicts ALWAYS remain clear solid terracotta even at rest
  if (isDanger) {
    return {
      stroke,
      strokeWidth: 1.55,
      strokeOpacity: 0.78,
      dashArray: "none",
      haloOpacity: 0.1,
      showPulse: false,
    };
  }

  // 4. Resting Right-Rail Ghost Wires: whisper-quiet achromatic hairline (no rainbow broom!)
  if (isGhostWire) {
    return {
      stroke: "var(--border-strong)",
      strokeWidth: 1.05,
      strokeOpacity: 0.32,
      dashArray: "3 4",
      haloOpacity: 0,
      showPulse: false,
    };
  }

  // 5. Open Spatial Trail between open sheets (Поток -> Задача -> Дифф)
  if (wire.state === "focused") {
    return {
      stroke: isNeutral ? "var(--foreground-secondary)" : stroke,
      strokeWidth: 1.4,
      strokeOpacity: isNeutral ? 0.46 : 0.56,
      dashArray: wire.dashed ? "3 4" : "none",
      haloOpacity: 0.06,
      showPulse: false,
    };
  }

  return {
    stroke: isNeutral ? "var(--border-strong)" : stroke,
    strokeWidth: wire.dashed ? 1.1 : 1.25,
    strokeOpacity: wire.dashed ? 0.24 : 0.34,
    dashArray: wire.dashed ? "3 4" : "none",
    haloOpacity: 0,
    showPulse: false,
  };
}

export function getPortVisualStyle(port: ComputedPort): {
  r: number;
  fill: string;
  fillOpacity: number;
  stroke: string;
  strokeWidth: number;
  strokeOpacity: number;
} {
  const color = toneToCssVar(port.tone);
  const isNeutral = port.tone === "neutral";
  const isDanger = port.tone === "danger";

  if (port.state === "illuminated") {
    return {
      r: 4.1,
      fill: color,
      fillOpacity: 1,
      stroke: "var(--surface)",
      strokeWidth: 1.75,
      strokeOpacity: 1,
    };
  }

  if (port.state === "dimmed") {
    return {
      r: 2.0,
      fill: "var(--surface)",
      fillOpacity: 0.85,
      stroke: isDanger ? color : "var(--border-strong)",
      strokeWidth: 1.0,
      strokeOpacity: 0.14,
    };
  }

  if (isDanger) {
    return {
      r: 3.2,
      fill: color,
      fillOpacity: 1,
      stroke: "var(--surface)",
      strokeWidth: 1.6,
      strokeOpacity: 1,
    };
  }

  if (port.isGhost) {
    return {
      r: 2.3,
      fill: "var(--surface)",
      fillOpacity: 1,
      stroke: "var(--border-strong)",
      strokeWidth: 1.2,
      strokeOpacity: 0.48,
    };
  }

  if (port.state === "focused") {
    return {
      r: 2.8,
      fill: "var(--surface)",
      fillOpacity: 1,
      stroke: isNeutral ? "var(--foreground-secondary)" : color,
      strokeWidth: 1.5,
      strokeOpacity: isNeutral ? 0.58 : 0.72,
    };
  }

  return {
    r: 2.5,
    fill: "var(--surface)",
    fillOpacity: 1,
    stroke: isNeutral ? "var(--border-strong)" : color,
    strokeWidth: 1.25,
    strokeOpacity: 0.42,
  };
}

export function createPulseGroup(pathId: string, color: string): SVGGElement {
  const pulseG = document.createElementNS(SVG_NS, "g");
  pulseG.setAttribute("pointer-events", "none");

  const outer = document.createElementNS(SVG_NS, "circle");
  outer.setAttribute("r", "4.8");
  outer.setAttribute("fill", color);
  outer.setAttribute("fill-opacity", "0.24");

  const inner = document.createElementNS(SVG_NS, "circle");
  inner.setAttribute("r", "2.2");
  inner.setAttribute("fill", color);
  inner.setAttribute("fill-opacity", "0.95");

  const anim = document.createElementNS(SVG_NS, "animateMotion");
  anim.setAttribute("dur", "1.45s");
  anim.setAttribute("repeatCount", "indefinite");
  anim.setAttribute("keyPoints", "0;1");
  anim.setAttribute("keyTimes", "0;1");
  anim.setAttribute("calcMode", "spline");
  anim.setAttribute("keySplines", "0.42 0 0.22 1");

  const mpath = document.createElementNS(SVG_NS, "mpath");
  mpath.setAttribute("href", `#${pathId}`);
  mpath.setAttributeNS(XLINK_NS, "xlink:href", `#${pathId}`);

  anim.appendChild(mpath);
  pulseG.appendChild(outer);
  pulseG.appendChild(inner);
  pulseG.appendChild(anim);
  return pulseG;
}
