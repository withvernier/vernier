import type {
  ComputedPort,
  ComputedWire,
  FlowScene,
  MaskRect,
} from "./flow-types";

export const FLOW_SETTLE_DELTA_PX = 0.5;
export const FLOW_SETTLE_STABLE_FRAMES = 2;
export const FLOW_SETTLE_MIN_ELAPSED_MS = 160;

type FlowFrameClock = {
  now: () => number;
  request: (callback: FrameRequestCallback) => number;
  cancel: (id: number) => void;
};

export const browserFlowFrameClock: FlowFrameClock = {
  now: () => performance.now(),
  request: (callback) => window.requestAnimationFrame(callback),
  cancel: (id) => window.cancelAnimationFrame(id),
};

function defaultIsHidden(): boolean {
  return typeof document !== "undefined" && Boolean(document.hidden);
}

function withinDelta(a: number, b: number, maxDelta: number): boolean {
  return Math.abs(a - b) < maxDelta;
}

function areMaskRectsStable(
  prev: MaskRect[],
  next: MaskRect[],
  maxDelta: number,
): boolean {
  if (prev.length !== next.length) return false;
  for (let i = 0; i < prev.length; i += 1) {
    const a = prev[i];
    const b = next[i];
    if (
      !withinDelta(a.x, b.x, maxDelta) ||
      !withinDelta(a.y, b.y, maxDelta) ||
      !withinDelta(a.width, b.width, maxDelta) ||
      !withinDelta(a.height, b.height, maxDelta) ||
      !withinDelta(a.rx, b.rx, maxDelta)
    ) {
      return false;
    }
  }
  return true;
}

function areWiresStable(
  prev: ComputedWire[],
  next: ComputedWire[],
  maxDelta: number,
): boolean {
  if (prev.length !== next.length) return false;
  for (let i = 0; i < prev.length; i += 1) {
    const a = prev[i];
    const b = next[i];
    if (
      a.id !== b.id ||
      a.domKey !== b.domKey ||
      a.state !== b.state ||
      a.tone !== b.tone ||
      a.dashed !== b.dashed ||
      a.isArch !== b.isArch ||
      !withinDelta(a.x1, b.x1, maxDelta) ||
      !withinDelta(a.y1, b.y1, maxDelta) ||
      !withinDelta(a.x2, b.x2, maxDelta) ||
      !withinDelta(a.y2, b.y2, maxDelta) ||
      !withinDelta(a.geomOpacity, b.geomOpacity, 0.01)
    ) {
      return false;
    }
  }
  return true;
}

function arePortsStable(
  prev: ComputedPort[],
  next: ComputedPort[],
  maxDelta: number,
): boolean {
  if (prev.length !== next.length) return false;
  for (let i = 0; i < prev.length; i += 1) {
    const a = prev[i];
    const b = next[i];
    if (
      a.id !== b.id ||
      a.state !== b.state ||
      a.tone !== b.tone ||
      !withinDelta(a.x, b.x, maxDelta) ||
      !withinDelta(a.y, b.y, maxDelta)
    ) {
      return false;
    }
  }
  return true;
}

export function isFlowSceneGeometryStable(
  prev: FlowScene | null,
  next: FlowScene,
  maxDeltaPx = FLOW_SETTLE_DELTA_PX,
): boolean {
  if (!prev) return false;
  if (prev.fingerprint === next.fingerprint) return true;
  if (
    !withinDelta(prev.width, next.width, maxDeltaPx) ||
    !withinDelta(prev.height, next.height, maxDeltaPx)
  ) {
    return false;
  }
  const bothEmpty =
    prev.maskRects.length === 0 &&
    next.maskRects.length === 0 &&
    prev.wires.length === 0 &&
    next.wires.length === 0 &&
    prev.ports.length === 0 &&
    next.ports.length === 0;
  if (bothEmpty) return false;
  return (
    areMaskRectsStable(prev.maskRects, next.maskRects, maxDeltaPx) &&
    areWiresStable(prev.wires, next.wires, maxDeltaPx) &&
    arePortsStable(prev.ports, next.ports, maxDeltaPx)
  );
}

export function createFlowFrameScheduler({
  clock,
  readScene,
  applyScene,
  lastSettleStartRef,
  isHidden = defaultIsHidden,
  minElapsedMs = FLOW_SETTLE_MIN_ELAPSED_MS,
  stableFramesThreshold = FLOW_SETTLE_STABLE_FRAMES,
  maxDeltaPx = FLOW_SETTLE_DELTA_PX,
}: {
  clock: FlowFrameClock;
  readScene: () => FlowScene | null;
  applyScene: (scene: FlowScene, immediate?: boolean) => void;
  lastSettleStartRef: { current: number };
  isHidden?: () => boolean;
  minElapsedMs?: number;
  stableFramesThreshold?: number;
  maxDeltaPx?: number;
}) {
  let rafId = 0;
  let settleUntil = 0;
  let stableFrames = 0;
  let anchorScene: FlowScene | null = null;
  let pausedWhileHidden = false;
  let pausedSettleDurationMs = 0;

  const cancelFrame = () => {
    if (rafId) {
      clock.cancel(rafId);
      rafId = 0;
    }
  };

  const deferWhileHidden = (remainingMs: number) => {
    pausedWhileHidden = true;
    if (remainingMs > 0) {
      pausedSettleDurationMs = Math.max(pausedSettleDurationMs, remainingMs);
    }
  };

  const measureFrame = (now: number) => {
    rafId = 0;
    if (isHidden()) {
      deferWhileHidden(Math.max(0, settleUntil - now));
      return;
    }
    const scene = readScene();
    if (!scene) return;
    applyScene(scene);

    if (now < settleUntil) {
      if (isFlowSceneGeometryStable(anchorScene, scene, maxDeltaPx)) {
        stableFrames += 1;
      } else {
        stableFrames = 0;
        anchorScene = scene;
      }
      // Do not allow early-exit until minElapsedMs have elapsed (preserves staggered ghost reveals).
      const minElapsed = now - lastSettleStartRef.current >= minElapsedMs;
      if (!minElapsed || stableFrames < stableFramesThreshold) {
        rafId = clock.request(measureFrame);
        return;
      }
    }
    anchorScene = scene;
    stableFrames = 0;
  };

  const syncNow = () => {
    if (isHidden()) {
      pausedWhileHidden = true;
      return;
    }
    const scene = readScene();
    if (!scene) return;
    applyScene(scene, true);
    anchorScene = scene;
  };

  const scheduleSingle = () => {
    if (isHidden()) {
      pausedWhileHidden = true;
      return;
    }
    if (!rafId) rafId = clock.request(measureFrame);
  };

  const scheduleSettle = (durationMs = 680) => {
    if (isHidden()) {
      deferWhileHidden(durationMs);
      cancelFrame();
      return;
    }
    const now = clock.now();
    lastSettleStartRef.current = now;
    settleUntil = Math.max(settleUntil, now + durationMs);
    stableFrames = 0;
    if (!rafId) rafId = clock.request(measureFrame);
  };

  const pause = () => {
    if (!rafId) return;
    deferWhileHidden(Math.max(0, settleUntil - clock.now()));
    cancelFrame();
  };

  const resume = () => {
    if (isHidden() || !pausedWhileHidden) return;
    pausedWhileHidden = false;
    const duration = pausedSettleDurationMs;
    pausedSettleDurationMs = 0;
    if (duration > 0) scheduleSettle(duration);
    else scheduleSingle();
  };

  return { syncNow, scheduleSingle, scheduleSettle, pause, resume, cancelFrame };
}
