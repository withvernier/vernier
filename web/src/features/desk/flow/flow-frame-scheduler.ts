import type { FlowScene } from "./flow-types";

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

export function createFlowFrameScheduler({
  clock,
  readScene,
  applyScene,
  lastSettleStartRef,
}: {
  clock: FlowFrameClock;
  readScene: () => FlowScene | null;
  applyScene: (scene: FlowScene, immediate?: boolean) => void;
  lastSettleStartRef: { current: number };
}) {
  let rafId = 0;
  let settleUntil = 0;
  let stableFrames = 0;
  let lastFingerprint = "";

  const measureFrame = (now: number) => {
    rafId = 0;
    const scene = readScene();
    if (!scene) return;
    applyScene(scene);

    if (now < settleUntil) {
      if (scene.fingerprint === lastFingerprint) {
        stableFrames += 1;
      } else {
        stableFrames = 0;
        lastFingerprint = scene.fingerprint;
      }
      // Do not allow early-exit until at least 160ms have elapsed (preserves staggered ghost reveals).
      const minElapsed = now - lastSettleStartRef.current >= 160;
      if (!minElapsed || stableFrames < 6) {
        rafId = clock.request(measureFrame);
      }
    } else {
      lastFingerprint = scene.fingerprint;
      stableFrames = 0;
    }
  };

  const syncNow = () => {
    const scene = readScene();
    if (!scene) return;
    applyScene(scene, true);
    lastFingerprint = scene.fingerprint;
  };

  const scheduleSingle = () => {
    if (!rafId) {
      rafId = clock.request(measureFrame);
    }
  };

  const scheduleSettle = (durationMs = 680) => {
    const now = clock.now();
    lastSettleStartRef.current = now;
    settleUntil = Math.max(settleUntil, now + durationMs);
    stableFrames = 0;
    if (!rafId) {
      rafId = clock.request(measureFrame);
    }
  };

  return {
    syncNow,
    scheduleSingle,
    scheduleSettle,
    cancelFrame() {
      if (rafId) clock.cancel(rafId);
    },
  };
}
