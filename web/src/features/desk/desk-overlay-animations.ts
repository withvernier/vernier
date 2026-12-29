import type { TargetAndTransition, Transition, Variants } from "motion/react";
import { DURATION, EASE, OVERLAY_BACKDROP_VARIANTS, OVERLAY_PANEL_VARIANTS, SPRING, TRANSITION } from "@/lib/motion";

export type ChatPanelLayout = "drawer" | "expanded";

export interface ChatPanelAnimationParams {
  layout: ChatPanelLayout;
  sessionsOpen: boolean;
  minimized: boolean;
  reducedMotion: boolean;
}

export interface OverlayPanelWidthSpec {
  maxWidthPx: number;
  maxWidthClass: string;
  alignmentClass: string;
}

const CHAT_WIDTH_SPECS = {
  drawerCompact: {
    maxWidthPx: 840,
    maxWidthClass: "max-w-[840px]",
    alignmentClass: "self-end ml-auto",
  },
  drawerWithSessions: {
    maxWidthPx: 1040,
    maxWidthClass: "max-w-[1040px]",
    alignmentClass: "self-end ml-auto",
  },
  expanded: {
    maxWidthPx: 1220,
    maxWidthClass: "max-w-[1220px]",
    alignmentClass: "self-center",
  },
} as const satisfies Record<string, OverlayPanelWidthSpec>;

export const CHAT_WIDTH_SPRING: Transition = {
  type: "spring",
  stiffness: 420,
  damping: 38,
  mass: 0.85,
};

export const CHAT_FAB_MINIMIZE_SPRING: Transition = {
  type: "spring",
  stiffness: 460,
  damping: 36,
  mass: 0.8,
};

export const REDUCED_FADE_TRANSITION: Transition = {
  duration: DURATION.fast,
  ease: EASE.inout,
};

/** Determines whether prefers-reduced-motion is active via hook flag or media query fallback. */
export function resolveReducedMotionPreference(hookPreference: boolean | null | undefined): boolean {
  if (typeof hookPreference === "boolean") return hookPreference;
  if (typeof window !== "undefined" && typeof window.matchMedia === "function") {
    return Boolean(window.matchMedia("(prefers-reduced-motion: reduce)").matches);
  }
  return false;
}

export function resolveChatPanelWidthSpec(
  layout: ChatPanelLayout,
  sessionsOpen: boolean,
): OverlayPanelWidthSpec {
  if (layout === "expanded") return CHAT_WIDTH_SPECS.expanded;
  return sessionsOpen ? CHAT_WIDTH_SPECS.drawerWithSessions : CHAT_WIDTH_SPECS.drawerCompact;
}

export function buildOverlayBackdropVariants(params: {
  isChatDrawer: boolean;
  reducedMotion: boolean;
}): Variants {
  if (params.reducedMotion) {
    return {
      hidden: { opacity: 0 },
      visible: { opacity: 1, transition: REDUCED_FADE_TRANSITION },
      minimized: { opacity: 0, transition: REDUCED_FADE_TRANSITION },
      exit: { opacity: 0, transition: REDUCED_FADE_TRANSITION },
    };
  }
  if (!params.isChatDrawer) {
    return {
      ...OVERLAY_BACKDROP_VARIANTS,
      minimized: { opacity: 0, transition: TRANSITION.backdropExit },
    };
  }
  return {
    hidden: { opacity: 0 },
    visible: { opacity: 1, transition: { duration: DURATION.ui, ease: EASE.silk } },
    minimized: { opacity: 0, transition: TRANSITION.backdropExit },
    exit: { opacity: 0, transition: TRANSITION.backdropExit },
  };
}

export function buildModalOverlayPanelVariants(reducedMotion: boolean): Variants {
  if (!reducedMotion) return OVERLAY_PANEL_VARIANTS;
  return {
    hidden: { opacity: 0, x: 0, y: 0, scale: 1 },
    visible: { opacity: 1, x: 0, y: 0, scale: 1, transition: REDUCED_FADE_TRANSITION },
    exit: { opacity: 0, x: 0, y: 0, scale: 1, transition: REDUCED_FADE_TRANSITION },
  };
}

export interface ResolvedChatPanelMotion {
  initial: TargetAndTransition;
  animate: TargetAndTransition;
  exit: TargetAndTransition;
  transition: Transition;
  transformOrigin: string;
}

/**
 * Computes spring/fade motion targets for the Agent Chat overlay:
 * - Opening: slides in from right in drawer layout, or scales up gently in expanded layout
 * - Minimizing into bottom-right FAB: scales down towards bottom-right corner without display:none
 * - Width switch (drawer 840/1040 <-> expanded 1220): smooth spring maxWidth transition
 * - prefers-reduced-motion: opacity-only transitions with zero x/y/scale displacement
 */
export function resolveChatPanelMotion(params: ChatPanelAnimationParams): ResolvedChatPanelMotion {
  const { layout, sessionsOpen, minimized, reducedMotion } = params;
  const { maxWidthPx } = resolveChatPanelWidthSpec(layout, sessionsOpen);
  const transformOrigin = layout === "drawer" ? "calc(100% - 28px) calc(100% - 24px)" : "50% 50%";

  if (reducedMotion) {
    return {
      initial: { opacity: 0, x: 0, y: 0, scale: 1, maxWidth: maxWidthPx },
      animate: {
        opacity: minimized ? 0 : 1,
        x: 0,
        y: 0,
        scale: 1,
        maxWidth: maxWidthPx,
      },
      exit: { opacity: 0, x: 0, y: 0, scale: 1, maxWidth: maxWidthPx },
      transition: {
        opacity: REDUCED_FADE_TRANSITION,
        maxWidth: TRANSITION.instant,
      },
      transformOrigin,
    };
  }

  const initial: TargetAndTransition =
    layout === "drawer"
      ? { opacity: 0, x: 28, y: 8, scale: 0.985, maxWidth: maxWidthPx }
      : { opacity: 0, x: 0, y: 12, scale: 0.965, maxWidth: maxWidthPx };

  const animate: TargetAndTransition = minimized
    ? {
        opacity: 0,
        x: layout === "drawer" ? 24 : 120,
        y: 44,
        scale: 0.86,
        maxWidth: maxWidthPx,
      }
    : {
        opacity: 1,
        x: 0,
        y: 0,
        scale: 1,
        maxWidth: maxWidthPx,
      };

  const exit: TargetAndTransition =
    layout === "drawer"
      ? { opacity: 0, x: 22, y: 10, scale: 0.975, transition: TRANSITION.exitFast }
      : { opacity: 0, x: 0, y: 8, scale: 0.975, transition: TRANSITION.exitFast };

  const panelSpring = minimized ? CHAT_FAB_MINIMIZE_SPRING : SPRING.drawer;

  return {
    initial,
    animate,
    exit,
    transition: {
      default: panelSpring,
      x: panelSpring,
      y: panelSpring,
      scale: panelSpring,
      maxWidth: CHAT_WIDTH_SPRING,
      opacity: {
        duration: minimized ? DURATION.fast : DURATION.ui,
        ease: minimized ? EASE.exit : EASE.silk,
      },
    },
    transformOrigin,
  };
}
