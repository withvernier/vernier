import type { Transition, Variants } from "motion/react";

/** Shared Quiet Luxury bezier curves (calibrated for crisp deceleration & snappy exits) */
export const EASE = {
  /** Primary deceleration for entrances, slides, folds */
  silk: [0.22, 1, 0.36, 1] as const,
  /** Deeper exponential settle for overlays & modals */
  emphasis: [0.16, 1, 0.3, 1] as const,
  /** Brisk acceleration for exits (always faster than enter) */
  exit: [0.32, 0, 0.67, 0] as const,
  /** Symmetric glide for continuous state changes */
  inout: [0.4, 0, 0.2, 1] as const,
};

export const DURATION = {
  micro: 0.11,
  fast: 0.14,
  ui: 0.18,
  overlay: 0.22,
  sheet: 0.26,
  fold: 0.26,
} as const;

/** Near-critically-damped springs: tactile weight with zero cartoon bounce */
export const SPRING = {
  /** Sheet horizontal slide-in & Ghost rail entrance */
  sheet: { type: "spring", stiffness: 380, damping: 36, mass: 0.9 } satisfies Transition,
  /** Active tab keycap, stream hairline, segmented controls */
  indicator: { type: "spring", stiffness: 520, damping: 38, mass: 0.7 } satisfies Transition,
  /** Peek preview, Quick Look, drag-drop magnetic seat, Exposé FLIP */
  snap: { type: "spring", stiffness: 460, damping: 34, mass: 0.8 } satisfies Transition,
  /** Exposé grid & Graph constellation zoom */
  overlay: { type: "spring", stiffness: 360, damping: 34, mass: 0.9 } satisfies Transition,
  /** Inline drawers (Composer, Remarks) */
  drawer: { type: "spring", stiffness: 440, damping: 38, mass: 0.85 } satisfies Transition,
} as const;

export const TRANSITION = {
  enterSilk: { duration: DURATION.ui, ease: EASE.silk } satisfies Transition,
  exitFast: { duration: DURATION.fast, ease: EASE.exit } satisfies Transition,
  exitMicro: { duration: DURATION.micro, ease: EASE.exit } satisfies Transition,
  backdrop: { duration: DURATION.overlay, ease: EASE.silk } satisfies Transition,
  backdropExit: { duration: DURATION.fast, ease: EASE.exit } satisfies Transition,
  instant: { duration: 0 } satisfies Transition,
} as const;

/** Capped stagger helper so long lists never lag past ~120ms */
export function staggerDelay(index: number, step = 0.022, cap = 5): number {
  return Math.min(Math.max(index, 0), cap) * step;
}

export const OVERLAY_BACKDROP_VARIANTS: Variants = {
  hidden: { opacity: 0 },
  visible: { opacity: 1, transition: TRANSITION.backdrop },
  exit: { opacity: 0, transition: TRANSITION.backdropExit },
};

export const OVERLAY_PANEL_VARIANTS: Variants = {
  hidden: { opacity: 0, scale: 0.96, y: 10 },
  visible: { opacity: 1, scale: 1, y: 0, transition: SPRING.overlay },
  exit: { opacity: 0, scale: 0.975, y: 6, transition: TRANSITION.exitFast },
};

export const DRAWER_VARIANTS: Variants = {
  hidden: { height: 0, opacity: 0 },
  visible: { height: "auto", opacity: 1, transition: { duration: 0.2, ease: EASE.silk } },
  exit: { height: 0, opacity: 0, transition: TRANSITION.exitFast },
};
