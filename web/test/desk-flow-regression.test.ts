import { describe, expect, it } from "bun:test";
import { createFlowFrameScheduler } from "@/features/desk/flow/flow-frame-scheduler";
import { attachDeskFlowObservers } from "@/features/desk/flow/flow-observers";
import type { FlowScene } from "@/features/desk/flow/flow-types";
import { computeFlowScene } from "@/features/desk/flow/compute-flow-scene";
import type { DeskSheet } from "@/features/desk/sliding-desk";

const stream: DeskSheet = { id: "stream", kind: "stream" };
const task: DeskSheet = { id: "entity:VRN-42", kind: "entity", code: "VRN-42" };
const spec: DeskSheet = {
  id: "spec:VRN-42",
  kind: "spec",
  code: "VRN-42",
  fromSheetId: task.id,
};
function rect(
  left: number,
  top: number,
  width: number,
  height: number,
): DOMRect {
  return {
    left,
    top,
    width,
    height,
    right: left + width,
    bottom: top + height,
  } as DOMRect;
}
function sheet(
  id: string,
  left: number,
  top: number,
  width: number,
  exiting = false,
) {
  return {
    dataset: { sheetId: id, exiting: String(exiting) },
    style: {},
    querySelector: () => null,
    getBoundingClientRect: () => rect(left, top, width, 460),
  };
}
function ghost(id: string, top: number, tone: string) {
  return {
    dataset: {
      flowGhostId: id,
      flowGhostTone: tone,
      flowGhostTarget: "entity:VRN-99",
    },
    getBoundingClientRect: () => rect(900, top, 130, 48),
  };
}
function scene(reverse = false, tucked = false) {
  const sheets = reverse ? [task, stream, spec] : [stream, task, spec];
  const nodes = [
    sheet(stream.id, reverse ? 365 : 120, 115, 215),
    sheet(task.id, reverse ? 120 : tucked ? 290 : 365, 115, 210),
    sheet(spec.id, 610, 118, 245),
    sheet(spec.id, 865, 170, 55, true),
  ];
  const ghostNodes = [
    ghost("ghost-danger", 171, "danger"),
    ghost("ghost-c4", 218, "c4"),
    ghost("ghost-clipped", 115, "neutral"),
  ];
  const container = { getBoundingClientRect: () => rect(100, 100, 1000, 520) };
  const track = {
    querySelectorAll: (selector: string) =>
      selector === "[data-sheet-id]" ? nodes : ghostNodes,
    querySelector: () => ({
      getBoundingClientRect: () => rect(886, 160, 150, 300),
    }),
  };
  const modes = new Map<string, "arch" | "gutter">([["old", "arch"]]);
  const result = computeFlowScene(
    container as HTMLDivElement,
    track as unknown as HTMLDivElement,
    sheets,
    task.id,
    "entity:VRN-99",
    spec.id,
    modes,
  );
  return {
    wires: result.wires.map(({ id, d, state, geomOpacity, dashed }) => [
      id,
      d,
      state,
      geomOpacity,
      dashed,
    ]),
    ports: result.ports.map(({ id, x, y, state }) => [id, x, y, state]),
    mask: result.maskRects,
    modes: [...modes],
  };
}

const dangerRoute = [
  "wire:ghost:spec:VRN-42->ghost-danger",
  "M 755 118.5 C 780.2 118.5, 776.6 95, 800 95",
  "illuminated",
  1,
  false,
];
const c4Route = [
  "wire:ghost:spec:VRN-42->ghost-c4",
  "M 755 118.5 C 780.2 118.5, 776.6 142, 800 142",
  "illuminated",
  1,
  true,
];

describe("Desk Flow scene geometry at the current rendering boundary", () => {
  it("uses header ports, one shared ghost port, stable wire order and clipped masks", () => {
    const normal = scene();
    expect(normal.wires).toEqual([
      [
        "wire:stream->entity:VRN-42",
        "M 235 39 C 251.8 39, 248.2 39, 265 39",
        "dimmed",
        1,
        false,
      ],
      [
        "wire:entity:VRN-42->spec:VRN-42",
        "M 475 39 C 494.6 39, 490.4 42, 510 42",
        "dimmed",
        1,
        false,
      ],
      dangerRoute,
      c4Route,
    ]);
    expect(normal.ports).toEqual([
      ["port:hdr-out:stream", 235, 39, "dimmed"],
      ["port:hdr-in:entity:VRN-42", 265, 39, "dimmed"],
      ["port:hdr-out:entity:VRN-42", 475, 39, "dimmed"],
      ["port:hdr-in:spec:VRN-42", 510, 42, "dimmed"],
      ["port:ghost-hub:spec:VRN-42", 755, 118.5, "illuminated"],
      ["port:ghost-in:ghost-danger", 800, 95, "illuminated"],
      ["port:ghost-in:ghost-c4", 800, 142, "illuminated"],
    ]);
    expect(normal.mask).toEqual([
      { x: 21, y: 16, width: 213, height: 458, rx: 15 },
      { x: 266, y: 16, width: 208, height: 458, rx: 15 },
      { x: 511, y: 19, width: 243, height: 458, rx: 15 },
      { x: 801, y: 72, width: 128, height: 46, rx: 15 },
      { x: 801, y: 119, width: 128, height: 46, rx: 15 },
    ]);
    expect(normal.modes).toEqual(normal.wires.map(([id]) => [id, "gutter"]));
  });

  it("reverses an open gutter and suppresses routes through intervening or tucked sheets", () => {
    const reversed = scene(true);
    expect(reversed.wires).toEqual([
      [
        "wire:stream->entity:VRN-42",
        "M 265 39 C 245.4 39, 249.6 39, 230 39",
        "dimmed",
        1,
        false,
      ],
      dangerRoute,
      c4Route,
    ]);
    expect(reversed.ports.slice(0, 2)).toEqual([
      ["port:hdr-out:stream", 265, 39, "dimmed"],
      ["port:hdr-out:entity:VRN-42", 230, 39, "dimmed"],
    ]);
    const tucked = scene(false, true);
    expect(tucked.wires).toEqual([
      [
        "wire:entity:VRN-42->spec:VRN-42",
        "M 400 39 C 461.6 39, 448.4 42, 510 42",
        "dimmed",
        1,
        false,
      ],
      dangerRoute,
      c4Route,
    ]);
    expect(tucked.mask[0]).toEqual({
      x: 21,
      y: 16,
      width: 170,
      height: 458,
      rx: 15,
    });
    expect(tucked.modes).toEqual(tucked.wires.map(([id]) => [id, "gutter"]));
  });
});

it("coalesces requests, settles stable geometry and cancels queued frames on cleanup", () => {
  let now = 0;
  let nextId = 0;
  const frames = new Map<number, FrameRequestCallback>();
  const applied: (boolean | undefined)[] = [];
  const current: FlowScene = {
    width: 100,
    height: 200,
    maskRects: [],
    wires: [],
    ports: [],
    fingerprint: "stable",
  };
  const scheduler = createFlowFrameScheduler({
    clock: {
      now: () => now,
      request: (callback) => {
        frames.set(++nextId, callback);
        return nextId;
      },
      cancel: (id) => {
        frames.delete(id);
      },
    },
    readScene: () => current,
    applyScene: (_, immediate) => {
      applied.push(immediate);
    },
    lastSettleStartRef: { current: 0 },
  });
  const flush = (time: number) => {
    expect(frames.size).toBe(1);
    const [id, callback] = [...frames][0];
    frames.delete(id);
    now = time;
    callback(time);
  };

  scheduler.scheduleSettle(420);
  scheduler.scheduleSingle();
  scheduler.syncNow();
  expect(applied).toEqual([true]);
  for (const ms of [16, 32, 48, 64, 80, 96, 112, 128, 144, 160]) flush(ms);
  expect(frames.size).toBe(0);
  expect(applied.filter((immediate) => immediate === undefined)).toHaveLength(
    10,
  );

  scheduler.scheduleSettle(90);
  expect(frames.size).toBe(1);
  scheduler.cancelFrame();
  expect(frames.size).toBe(0);
});

class ObserverFixture {
  static instances: ObserverFixture[] = [];
  readonly nodes = new Map<object, MutationObserverInit | undefined>();
  disconnected = 0;

  constructor(readonly notify: () => void) {
    ObserverFixture.instances.push(this);
  }

  observe(target: object, options?: MutationObserverInit) {
    this.nodes.set(target, options);
  }

  unobserve(target: object) {
    this.nodes.delete(target);
  }

  disconnect() {
    this.disconnected++;
    this.nodes.clear();
  }
}

class FlowElementFixture {
  children: FlowElementFixture[] = [];

  constructor(readonly attribute?: string) {}

  hasAttribute(name: string) {
    return this.attribute === name;
  }

  querySelectorAll() {
    return this.children;
  }
}

it("reconciles resize and mutation targets and disconnects all observers", () => {
  const fixtures = {
    HTMLElement: FlowElementFixture,
    ResizeObserver: ObserverFixture,
    MutationObserver: ObserverFixture,
  };
  const originals = Object.keys(fixtures).map(
    (name) =>
      [name, Object.getOwnPropertyDescriptor(globalThis, name)] as const,
  );
  for (const [name, value] of Object.entries(fixtures)) {
    Object.defineProperty(globalThis, name, {
      configurable: true,
      writable: true,
      value,
    });
  }

  try {
    ObserverFixture.instances = [];
    const container = new FlowElementFixture();
    const track = new FlowElementFixture();
    const outgoing = new FlowElementFixture("data-sheet-id");
    const rail = new FlowElementFixture("data-ghost-column");
    track.children = [outgoing];
    const settle: number[] = [];
    const stop = attachDeskFlowObservers(
      container as unknown as HTMLDivElement,
      track as unknown as HTMLDivElement,
      (duration) => {
        if (duration !== undefined) settle.push(duration);
      },
    );
    const [resize, childMutations, trackMutations] = ObserverFixture.instances;
    expect([...resize.nodes.keys()]).toEqual([container, track, outgoing]);
    expect(childMutations.nodes.get(outgoing)?.attributes).toBe(true);
    track.children = [rail];
    trackMutations.notify();
    expect([...resize.nodes.keys()]).toEqual([container, track, rail]);
    expect(childMutations.nodes.has(outgoing)).toBe(false);
    expect(childMutations.nodes.get(rail)?.childList).toBe(true);
    resize.notify();
    childMutations.notify();
    expect(settle).toEqual([420, 280, 420]);

    stop();
    expect(
      ObserverFixture.instances.every((observer) => observer.nodes.size === 0),
    ).toBe(true);
    expect([
      resize.disconnected,
      childMutations.disconnected,
      trackMutations.disconnected,
    ]).toEqual([1, 3, 1]);
  } finally {
    for (const [name, descriptor] of originals) {
      if (descriptor) Object.defineProperty(globalThis, name, descriptor);
      else Reflect.deleteProperty(globalThis, name);
    }
  }
});
