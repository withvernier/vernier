declare global {
  interface Window {
    __VRN_BOOT_START__?: number;
  }
}

let dismissed = false;
let animStarted = false;

/**
 * Animates the live numeric delta readout (`Δ 0.24 -> 0.00`) in lockstep with
 * the CSS vernier carriage alignment, then smoothly locks and dismisses the
 * pre-React boot splash once the desk data is ready.
 */
export function startBootSplashTelemetry(): void {
  if (animStarted || typeof window === "undefined") return;
  const splash = document.getElementById("vrn-boot-splash");
  if (!splash) return;
  animStarted = true;

  const deltaEl = document.getElementById("vrn-sp-delta");
  const reduced = window.matchMedia?.("(prefers-reduced-motion: reduce)").matches;
  if (!deltaEl || reduced) {
    if (deltaEl) deltaEl.textContent = "Δ 0.00";
    return;
  }

  const bootStart = window.__VRN_BOOT_START__ ?? performance.now();
  const duration = 760;

  const tick = (now: number) => {
    if (dismissed) return;
    const t = Math.min(1, Math.max(0, (now - bootStart - 160) / duration));
    // Smooth ease-out curve with subtle micro-overshoot matching vrn-carriage-align
    const eased = 1 - Math.pow(1 - t, 3);
    const val = Math.max(0, 0.24 * (1 - eased));
    deltaEl.textContent = `Δ ${val.toFixed(2)}`;
    if (t < 1) {
      window.requestAnimationFrame(tick);
    } else {
      deltaEl.textContent = "Δ 0.00";
    }
  };
  window.requestAnimationFrame(tick);
}

export function dismissBootSplash(statusLabel = "готов к работе"): void {
  if (dismissed || typeof window === "undefined") return;
  const splash = document.getElementById("vrn-boot-splash");
  if (!splash) {
    dismissed = true;
    return;
  }
  dismissed = true;

  const reduced = window.matchMedia?.("(prefers-reduced-motion: reduce)").matches;
  const bootStart = window.__VRN_BOOT_START__ ?? performance.now();
  const elapsed = performance.now() - bootStart;
  const minDisplayMs = reduced ? 0 : 900;
  const waitMs = Math.max(0, minDisplayMs - elapsed);

  window.setTimeout(() => {
    const deltaEl = document.getElementById("vrn-sp-delta");
    const labelEl = document.getElementById("vrn-sp-label");
    if (deltaEl) deltaEl.textContent = "Δ 0.00";
    if (labelEl) labelEl.textContent = statusLabel;
    splash.classList.add("vrn-splash-locked");

    const lockHoldMs = reduced ? 0 : 220;
    window.setTimeout(() => {
      splash.classList.add("vrn-splash-exit");
      window.setTimeout(() => {
        splash.remove();
      }, reduced ? 40 : 380);
    }, lockHoldMs);
  }, waitMs);
}
