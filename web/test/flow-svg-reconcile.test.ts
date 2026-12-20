import { afterEach, describe, expect, it } from "bun:test";
import {
  reconcileFlowPorts,
  reconcileFlowWires,
} from "@/features/desk/flow/flow-svg-reconcile";
import type {
  ComputedPort,
  ComputedWire,
  PortDomHandle,
  WireDomHandle,
} from "@/features/desk/flow/flow-types";

interface FakeAnimation {
  onfinish: (() => void) | null;
  oncancel: (() => void) | null;
}

class FakeSvgElement {
  readonly tagName: string;
  readonly attrs = new Map<string, string>();
  readonly style: Record<string, string> = {};
  readonly children: FakeSvgElement[] = [];
  parentNode: FakeSvgElement | null = null;
  animations: Array<{ keyframes: unknown[]; options: unknown; handle: FakeAnimation }> = [];

  constructor(tagName: string) {
    this.tagName = tagName;
  }

  setAttribute(name: string, value: string): void {
    this.attrs.set(name, value);
  }

  setAttributeNS(_ns: string | null, name: string, value: string): void {
    this.attrs.set(name, value);
  }

  getAttribute(name: string): string | null {
    return this.attrs.get(name) ?? null;
  }

  removeAttribute(name: string): void {
    this.attrs.delete(name);
  }

  appendChild<T extends FakeSvgElement>(child: T): T {
    if (child.parentNode) child.parentNode.removeChild(child);
    child.parentNode = this;
    this.children.push(child);
    return child;
  }

  insertBefore<T extends FakeSvgElement>(child: T, ref: FakeSvgElement | null): T {
    if (child.parentNode) child.parentNode.removeChild(child);
    child.parentNode = this;
    if (!ref) {
      this.children.push(child);
      return child;
    }
    const idx = this.children.indexOf(ref);
    if (idx === -1) this.children.push(child);
    else this.children.splice(idx, 0, child);
    return child;
  }

  removeChild(child: FakeSvgElement): void {
    const idx = this.children.indexOf(child);
    if (idx >= 0) {
      this.children.splice(idx, 1);
      child.parentNode = null;
    }
  }

  remove(): void {
    this.parentNode?.removeChild(this);
  }

  animate(keyframes: unknown[], options: unknown): FakeAnimation {
    const handle: FakeAnimation = { onfinish: null, oncancel: null };
    this.animations.push({ keyframes, options, handle });
    return handle;
  }
}

const originalDocument = globalThis.document;

function installFakeSvgDocument() {
  (globalThis as unknown as { document: unknown }).document = {
    createElementNS(_ns: string, tag: string) {
      return new FakeSvgElement(tag);
    },
  };
}

afterEach(() => {
  (globalThis as unknown as { document: unknown }).document = originalDocument;
});

function makeWire(overrides: Partial<ComputedWire> = {}): ComputedWire {
  return {
    id: "w-1",
    domKey: "a->b",
    kind: "stream-entity",
    tone: "neutral",
    state: "illuminated",
    dashed: false,
    isArch: false,
    spanCount: 1,
    geomOpacity: 1,
    staggerIndex: 0,
    srcPortId: "p-src",
    tgtPortId: "p-tgt",
    d: "M 0 0 C 20 0, 20 40, 40 40",
    x1: 0,
    y1: 0,
    x2: 40,
    y2: 40,
    sourceSheetIdx: 0,
    targetSheetIdx: 1,
    ...overrides,
  };
}

function makePort(overrides: Partial<ComputedPort> = {}): ComputedPort {
  return {
    id: "p-1",
    x: 12.34,
    y: 45.67,
    tone: "neutral",
    state: "focused",
    isGhost: false,
    geomOpacity: 0.94,
    ...overrides,
  };
}

describe("reconcileFlowWires", () => {
  it("creates gutter and arch wire handles, reuses existing DOM nodes on update, and manages pulse/dash", () => {
    installFakeSvgDocument();
    const wiresLayer = new FakeSvgElement("g") as unknown as SVGGElement;
    const archesLayer = new FakeSvgElement("g") as unknown as SVGGElement;
    const exitingWiresLayer = new FakeSvgElement("g") as unknown as SVGGElement;
    const exitingArchesLayer = new FakeSvgElement("g") as unknown as SVGGElement;
    const wireHandles = new Map<string, WireDomHandle>();
    const cleaned: string[] = [];
    const retired: Array<{ key: string; layer: SVGGElement }> = [];
    const pathSeqRef = { current: 0 };

    const baseOpts = {
      wiresLayer,
      archesLayer,
      exitingWiresLayer,
      exitingArchesLayer,
      reducedMotion: false,
      immediate: false,
      animateDrawIn: true,
      transitionCss: "stroke 120ms ease",
      uid: "test",
      pathSeqRef,
      easeLuxury: "cubic-bezier(0.22, 1, 0.36, 1)",
      cleanupGhost: (key: string) => cleaned.push(key),
      retireToGhost: (key: string, el: SVGElement, layer: SVGGElement) => {
        retired.push({ key, layer });
        (layer as unknown as FakeSvgElement).appendChild(el as unknown as FakeSvgElement);
      },
    };

    const w1 = makeWire({ id: "w1", domKey: "k1", isArch: false, state: "illuminated", dashed: false });
    const w2 = makeWire({ id: "w2", domKey: "k2", isArch: true, state: "idle", dashed: true });
    reconcileFlowWires([w1, w2], wireHandles, baseOpts);

    expect(wireHandles.size).toBe(2);
    expect(cleaned).toEqual(["w:k1", "w:k2"]);
    expect((wiresLayer as unknown as FakeSvgElement).children).toHaveLength(1);
    expect((archesLayer as unknown as FakeSvgElement).children).toHaveLength(1);

    const h1 = wireHandles.get("k1")!;
    const h2 = wireHandles.get("k2")!;
    const h1Core = h1.corePath as unknown as FakeSvgElement;
    const h2Core = h2.corePath as unknown as FakeSvgElement;

    // Illuminated solid wire gets WAAPI draw-in + pulse group, and clears pathLength on finish
    expect(h1.pulseGroup).not.toBeNull();
    expect(h1Core.getAttribute("pathLength")).toBe("100");
    h1Core.animations[0].handle.onfinish?.();
    expect(h1Core.getAttribute("pathLength")).toBeNull();

    // Dashed wire gets stroke-dasharray and no pathLength
    expect(h2Core.getAttribute("stroke-dasharray")).toBe("3 4");
    expect(h2Core.getAttribute("pathLength")).toBeNull();

    // Reconcile update reuses same handles, updates d/opacity, and removes pulse under reducedMotion
    const w1Updated = makeWire({
      id: "w1",
      domKey: "k1",
      d: "M 10 10 L 80 80",
      geomOpacity: 0.54,
      state: "illuminated",
    });
    reconcileFlowWires([w1Updated, w2], wireHandles, { ...baseOpts, reducedMotion: true });

    expect(wireHandles.get("k1")).toBe(h1);
    expect(h1Core.getAttribute("d")).toBe("M 10 10 L 80 80");
    expect((h1.group as unknown as FakeSvgElement).style.opacity).toBe("0.5");
    expect(h1.pulseGroup).toBeNull();

    // Remove w2 -> retired to exitingArchesLayer and id stripped
    reconcileFlowWires([w1Updated], wireHandles, baseOpts);
    expect(wireHandles.has("k2")).toBe(false);
    expect(h2Core.getAttribute("id")).toBeNull();
    expect(retired).toEqual([{ key: "w:k2", layer: exitingArchesLayer }]);

    // Remove w1 with immediate=true -> removed directly without ghost retirement
    reconcileFlowWires([], wireHandles, { ...baseOpts, immediate: true });
    expect(wireHandles.size).toBe(0);
    expect((wiresLayer as unknown as FakeSvgElement).children).toHaveLength(0);
    expect(retired).toHaveLength(1);
  });

  it("synchronizes DOM child order when wire ordering changes", () => {
    installFakeSvgDocument();
    const wiresLayer = new FakeSvgElement("g") as unknown as SVGGElement;
    const archesLayer = new FakeSvgElement("g") as unknown as SVGGElement;
    const exiting = new FakeSvgElement("g") as unknown as SVGGElement;
    const wireHandles = new Map<string, WireDomHandle>();
    const opts = {
      wiresLayer,
      archesLayer,
      exitingWiresLayer: exiting,
      exitingArchesLayer: exiting,
      reducedMotion: true,
      immediate: true,
      animateDrawIn: false,
      transitionCss: "none",
      uid: "ord",
      pathSeqRef: { current: 0 },
      easeLuxury: "ease",
      cleanupGhost: () => {},
      retireToGhost: () => {},
    };

    const wa = makeWire({ id: "wa", domKey: "a" });
    const wb = makeWire({ id: "wb", domKey: "b" });
    reconcileFlowWires([wa, wb], wireHandles, opts);
    expect(
      (wiresLayer as unknown as FakeSvgElement).children.map((c) => c.getAttribute("data-flow-wire")),
    ).toEqual(["wa", "wb"]);

    reconcileFlowWires([wb, wa], wireHandles, opts);
    expect(
      (wiresLayer as unknown as FakeSvgElement).children.map((c) => c.getAttribute("data-flow-wire")),
    ).toEqual(["wb", "wa"]);
  });
});

describe("reconcileFlowPorts", () => {
  it("creates, updates, reorders, and retires/removes SVG port circles", () => {
    installFakeSvgDocument();
    const portsLayer = new FakeSvgElement("g") as unknown as SVGGElement;
    const exitingPortsLayer = new FakeSvgElement("g") as unknown as SVGGElement;
    const portHandles = new Map<string, PortDomHandle>();
    const cleaned: string[] = [];
    const retired: string[] = [];

    const opts = {
      portsLayer,
      exitingPortsLayer,
      reducedMotion: false,
      immediate: false,
      transitionCss: "opacity 120ms ease",
      cleanupGhost: (key: string) => cleaned.push(key),
      retireToGhost: (key: string, el: SVGElement, layer: SVGGElement) => {
        retired.push(key);
        (layer as unknown as FakeSvgElement).appendChild(el as unknown as FakeSvgElement);
      },
    };

    const p1 = makePort({ id: "p1", x: 10.24, y: 20.76, geomOpacity: 0.86 });
    const p2 = makePort({ id: "p2", x: 30, y: 40, state: "idle" });
    reconcileFlowPorts([p1, p2], portHandles, opts);

    expect(portHandles.size).toBe(2);
    expect(cleaned).toEqual(["p:p1", "p:p2"]);
    const c1 = portHandles.get("p1")!.circle as unknown as FakeSvgElement;
    expect(c1.getAttribute("cx")).toBe("10.2");
    expect(c1.getAttribute("cy")).toBe("20.8");
    expect(c1.getAttribute("class")).toBe("desk-flow-enter");
    expect(c1.style.opacity).toBe("0.9");

    // Reorder and move p1 -> reuses same circle node and updates coords
    reconcileFlowPorts([p2, makePort({ id: "p1", x: 99, y: 88 })], portHandles, opts);
    expect(portHandles.get("p1")!.circle as unknown as FakeSvgElement).toBe(c1);
    expect(c1.getAttribute("cx")).toBe("99");
    expect((portsLayer as unknown as FakeSvgElement).children[1]).toBe(c1);

    // Retire p2 non-immediately -> calls retireToGhost and moves to exitingPortsLayer
    reconcileFlowPorts([makePort({ id: "p1", x: 99, y: 88 })], portHandles, opts);
    expect(portHandles.has("p2")).toBe(false);
    expect(retired).toEqual(["p:p2"]);
    expect((exitingPortsLayer as unknown as FakeSvgElement).children).toHaveLength(1);

    // Remove p1 immediately -> removes circle from portsLayer without retiring
    reconcileFlowPorts([], portHandles, { ...opts, immediate: true });
    expect(portHandles.size).toBe(0);
    expect((portsLayer as unknown as FakeSvgElement).children).toHaveLength(0);
    expect(retired).toEqual(["p:p2"]);
  });
});
