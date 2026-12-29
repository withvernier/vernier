import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { TooltipProvider } from "@/components/ui/tooltip";
import { FloatingChatFabView } from "@/features/coordinator/floating-chat-fab";
import { coordinatorUIStore } from "@/features/coordinator/ui-store";
import { clearChiefChatHistoryCache } from "@/features/coordinator/use-chief-chat-history";
import {
  buildModalOverlayPanelVariants,
  buildOverlayBackdropVariants,
  REDUCED_FADE_TRANSITION,
  resolveChatPanelMotion,
  resolveChatPanelWidthSpec,
  resolveReducedMotionPreference,
} from "@/features/desk/desk-overlay-animations";
import { DeskOverlayStage, type DeskOverlayMode } from "@/features/desk/desk-overlay-stage";
import { getLocale, setLocale } from "@/lib/i18n";
import { buildRealityGraph } from "@/lib/reality-graph";
import { overrideGlobals } from "../../../test/with-window";

const INITIAL_LOCALE = getLocale();

afterEach(() => {
  clearChiefChatHistoryCache();
  coordinatorUIStore.getState().reset();
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

function createDomEnv(options?: { reducedMotion?: boolean }) {
  const reducedMotion = Boolean(options?.reducedMotion);
  const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>", {
    url: "http://127.0.0.1:8791/",
  });
  dom.window.HTMLElement.prototype.scrollIntoView = () => {};
  const matchMedia = (query: string): MediaQueryList => ({
    matches: query.includes("prefers-reduced-motion") ? reducedMotion : false,
    media: query,
    onchange: null,
    addListener: () => {},
    removeListener: () => {},
    addEventListener: () => {},
    removeEventListener: () => {},
    dispatchEvent: () => false,
  });
  const raf = (cb: FrameRequestCallback) =>
    setTimeout(() => cb(Date.now()), 0) as unknown as number;
  const caf = (id: number) => clearTimeout(id);
  Object.defineProperty(dom.window, "matchMedia", {
    value: matchMedia,
    configurable: true,
    writable: true,
  });
  Object.defineProperty(dom.window, "requestAnimationFrame", {
    value: raf,
    configurable: true,
    writable: true,
  });
  Object.defineProperty(dom.window, "cancelAnimationFrame", {
    value: caf,
    configurable: true,
    writable: true,
  });
  const restoreGlobals = overrideGlobals({
    IS_REACT_ACT_ENVIRONMENT: true,
    window: dom.window as unknown as Window & typeof globalThis,
    document: dom.window.document,
    Element: dom.window.Element,
    HTMLElement: dom.window.HTMLElement,
    HTMLTextAreaElement: dom.window.HTMLTextAreaElement,
    HTMLButtonElement: dom.window.HTMLButtonElement,
    Node: dom.window.Node,
    Event: dom.window.Event,
    MouseEvent: dom.window.MouseEvent,
    KeyboardEvent: dom.window.KeyboardEvent,
    matchMedia,
    requestAnimationFrame: raf,
    cancelAnimationFrame: caf,
  });
  const container = dom.window.document.getElementById("root")!;
  return {
    dom,
    container,
    cleanup: () => {
      dom.window.close();
      restoreGlobals();
    },
  };
}

describe("desk-overlay-animations pure motion specs (VRN-1403 R1)", () => {
  it("computes spring entrance, FAB minimize target, and smooth drawer/expanded width specs", () => {
    expect(resolveChatPanelWidthSpec("drawer", false)).toEqual({
      maxWidthPx: 840,
      maxWidthClass: "max-w-[840px]",
      alignmentClass: "self-end ml-auto",
    });
    expect(resolveChatPanelWidthSpec("drawer", true).maxWidthPx).toBe(1040);
    expect(resolveChatPanelWidthSpec("expanded", false)).toEqual({
      maxWidthPx: 1220,
      maxWidthClass: "max-w-[1220px]",
      alignmentClass: "self-center",
    });

    const openDrawer = resolveChatPanelMotion({
      layout: "drawer",
      sessionsOpen: false,
      minimized: false,
      reducedMotion: false,
    });
    expect(openDrawer.initial).toEqual({ opacity: 0, x: 28, y: 8, scale: 0.985, maxWidth: 840 });
    expect(openDrawer.animate).toEqual({ opacity: 1, x: 0, y: 0, scale: 1, maxWidth: 840 });

    const minDrawer = resolveChatPanelMotion({
      layout: "drawer",
      sessionsOpen: false,
      minimized: true,
      reducedMotion: false,
    });
    expect(minDrawer.animate).toEqual({
      opacity: 0,
      x: 24,
      y: 44,
      scale: 0.86,
      maxWidth: 840,
    });

    const expanded = resolveChatPanelMotion({
      layout: "expanded",
      sessionsOpen: false,
      minimized: false,
      reducedMotion: false,
    });
    expect(expanded.animate).toEqual({ opacity: 1, x: 0, y: 0, scale: 1, maxWidth: 1220 });
  });

  it("disables x/y/scale displacements when prefers-reduced-motion is active", () => {
    const reducedOpen = resolveChatPanelMotion({
      layout: "drawer",
      sessionsOpen: true,
      minimized: false,
      reducedMotion: true,
    });
    expect(reducedOpen.initial).toEqual({ opacity: 0, x: 0, y: 0, scale: 1, maxWidth: 1040 });
    expect(reducedOpen.animate).toEqual({ opacity: 1, x: 0, y: 0, scale: 1, maxWidth: 1040 });
    expect(reducedOpen.exit).toEqual({ opacity: 0, x: 0, y: 0, scale: 1, maxWidth: 1040 });

    const reducedMin = resolveChatPanelMotion({
      layout: "drawer",
      sessionsOpen: false,
      minimized: true,
      reducedMotion: true,
    });
    expect(reducedMin.animate).toEqual({ opacity: 0, x: 0, y: 0, scale: 1, maxWidth: 840 });

    const modalReduced = buildModalOverlayPanelVariants(true);
    expect(modalReduced.hidden).toEqual({ opacity: 0, x: 0, y: 0, scale: 1 });
    expect(modalReduced.exit).toEqual({ opacity: 0, x: 0, y: 0, scale: 1, transition: REDUCED_FADE_TRANSITION });

    const backdrop = buildOverlayBackdropVariants({ isChatDrawer: true, reducedMotion: true });
    expect(backdrop.minimized).toEqual({ opacity: 0, transition: REDUCED_FADE_TRANSITION });
    expect(resolveReducedMotionPreference(true)).toBe(true);
    expect(resolveReducedMotionPreference(false)).toBe(false);
  });
});

describe("DeskOverlayStage chat backdrop minimize, layout switch, Escape, and reduced motion (VRN-1403 R1)", () => {
  it("minimizes chat into FAB on backdrop click without display:hidden while clicks inside chat keep it open and preserve draft", async () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const env = createDomEnv({ reducedMotion: false });
    const qc = new QueryClient();
    const graph = buildRealityGraph({ entities: [], docs: [] });
    let root: ReturnType<typeof createRoot> | null = null;
    let minimizeCalls = 0;
    let closeCalls = 0;

    function StageHarness() {
      const [mode, setMode] = React.useState<DeskOverlayMode>({ kind: "chat" });
      const [minimized, setMinimized] = React.useState(false);
      const [draft, setDraft] = React.useState("Сохранить черновик при клике на фон");

      return (
        <QueryClientProvider client={qc}>
          <TooltipProvider>
            <DeskOverlayStage
              mode={mode}
              onClose={() => {
                closeCalls += 1;
                setMode(null);
              }}
              onSwitchMode={setMode}
              sheets={[{ id: "stream:root", kind: "stream" }]}
              focusedSheetId="stream:root"
              entities={[]}
              docs={[]}
              isLive={false}
              isInboxZero={true}
              realityGraph={graph}
              onFocusSheet={() => {}}
              onCloseSheet={() => {}}
              onReorderSheet={() => {}}
              onSelectGraphNode={() => {}}
              onOpenEntityFromOverlay={() => {}}
              onOpenDocFromOverlay={() => {}}
              onSwitchToThreads={() => {}}
              onRefresh={() => {}}
              chiefChatDraft={draft}
              onChiefChatDraftChange={setDraft}
              chatMinimized={minimized}
              onMinimizeChat={() => {
                minimizeCalls += 1;
                setMinimized(true);
              }}
            />
            <FloatingChatFabView
              visible={mode === null || minimized}
              minimized={minimized}
              activeRunsCount={1}
              pendingDecisionsCount={0}
              onClick={() => setMinimized(false)}
            />
          </TooltipProvider>
        </QueryClientProvider>
      );
    }

    try {
      root = createRoot(env.container);
      await React.act(async () => {
        root!.render(<StageHarness />);
      });
      await React.act(async () => {
        await new Promise((r) => setTimeout(r, 30));
      });

      const backdrop = env.container.querySelector('[data-desk-overlay="chat"]') as HTMLElement | null;
      const panel = env.container.querySelector('[data-desk-overlay-panel="chat"]') as HTMLElement | null;
      const dialog = env.container.querySelector('[data-agent-chat-overlay="true"]') as HTMLElement | null;
      expect(backdrop).not.toBeNull();
      expect(panel).not.toBeNull();
      expect(dialog).not.toBeNull();

      // Drawer backdrop is translucent and clickable (not pointer-events-none).
      expect(backdrop!.className).toContain("bg-canvas/25");
      expect(backdrop!.className).toContain("pointer-events-auto");
      expect(backdrop!.className).not.toContain("hidden");
      expect(backdrop!.getAttribute("data-desk-overlay-minimized")).toBe("false");
      expect(panel!.getAttribute("data-chat-panel-layout")).toBe("drawer");
      expect(panel!.className).toContain("max-w-[840px]");

      // Control case: click inside chat panel or dialog must NOT minimize or close chat.
      await React.act(async () => {
        dialog!.dispatchEvent(new env.dom.window.MouseEvent("click", { bubbles: true }));
        panel!.dispatchEvent(new env.dom.window.MouseEvent("click", { bubbles: true }));
      });
      expect(minimizeCalls).toBe(0);
      expect(closeCalls).toBe(0);
      expect(backdrop!.getAttribute("data-desk-overlay-minimized")).toBe("false");

      // Switching drawer <-> expanded smoothly updates panel layout and width classes.
      const layoutToggle = env.container.querySelector('[data-chat-layout-toggle="true"]') as HTMLButtonElement | null;
      expect(layoutToggle).not.toBeNull();
      await React.act(async () => {
        layoutToggle!.click();
      });
      expect(panel!.getAttribute("data-chat-panel-layout")).toBe("expanded");
      expect(panel!.className).toContain("max-w-[1220px]");
      expect(backdrop!.getAttribute("data-desk-overlay-blocking")).toBe("true");

      // Switch back to drawer and toggle sessions rail width (840 -> 1040).
      await React.act(async () => {
        layoutToggle!.click();
      });
      expect(panel!.getAttribute("data-chat-panel-layout")).toBe("drawer");
      const sessionsToggle = env.container.querySelector('[data-agent-chat-toggle-sessions="true"]') as HTMLButtonElement | null;
      expect(sessionsToggle).not.toBeNull();
      await React.act(async () => {
        sessionsToggle!.click();
      });
      expect(panel!.className).toContain("max-w-[1040px]");

      // Clicking empty translucent backdrop minimizes chat into FAB without hard display:hidden.
      await React.act(async () => {
        backdrop!.dispatchEvent(new env.dom.window.MouseEvent("click", { bubbles: true }));
      });
      expect(minimizeCalls).toBe(1);
      expect(closeCalls).toBe(0);
      expect(backdrop!.getAttribute("data-desk-overlay-minimized")).toBe("true");
      expect(panel!.getAttribute("data-chat-panel-minimized")).toBe("true");
      expect(backdrop!.className).not.toContain("hidden");
      expect(backdrop!.className).toContain("pointer-events-none");

      const fab = env.container.querySelector('[data-floating-chat-fab="true"]') as HTMLButtonElement | null;
      expect(fab).not.toBeNull();
      expect(fab!.getAttribute("data-floating-chat-fab-minimized")).toBe("true");

      // Textarea stays mounted (no display:none unmount/remount loss) and preserves draft.
      const textarea = env.container.querySelector("textarea") as HTMLTextAreaElement | null;
      expect(textarea?.value).toBe("Сохранить черновик при клике на фон");

      // Restoring via FAB brings chat back to interactive state.
      await React.act(async () => {
        fab!.click();
      });
      expect(backdrop!.getAttribute("data-desk-overlay-minimized")).toBe("false");
      expect(panel!.getAttribute("data-chat-panel-minimized")).toBe("false");
      expect(backdrop!.className).toContain("pointer-events-auto");
    } finally {
      if (root) {
        await React.act(async () => {
          root!.unmount();
        });
      }
      env.cleanup();
    }
  });

  it("falls back to onClose on backdrop click and Escape when onMinimizeChat is not provided, and minimizes on Escape when provided", async () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const env = createDomEnv({ reducedMotion: true });
    const qc = new QueryClient();
    const graph = buildRealityGraph({ entities: [], docs: [] });
    let root: ReturnType<typeof createRoot> | null = null;
    let minimizeCount = 0;
    let closeCount = 0;

    function EscapeAndFallbackHarness({ withMinimize }: { withMinimize: boolean }) {
      const [minimized, setMinimized] = React.useState(false);
      return (
        <QueryClientProvider client={qc}>
          <TooltipProvider>
            <DeskOverlayStage
              mode={{ kind: "chat" }}
              onClose={() => {
                closeCount += 1;
              }}
              onSwitchMode={() => {}}
              sheets={[{ id: "stream:root", kind: "stream" }]}
              focusedSheetId="stream:root"
              entities={[]}
              docs={[]}
              isLive={false}
              isInboxZero={true}
              realityGraph={graph}
              onFocusSheet={() => {}}
              onCloseSheet={() => {}}
              onReorderSheet={() => {}}
              onSelectGraphNode={() => {}}
              onOpenEntityFromOverlay={() => {}}
              onOpenDocFromOverlay={() => {}}
              onSwitchToThreads={() => {}}
              onRefresh={() => {}}
              chatMinimized={minimized}
              onMinimizeChat={
                withMinimize
                  ? () => {
                      minimizeCount += 1;
                      setMinimized(true);
                    }
                  : undefined
              }
            />
          </TooltipProvider>
        </QueryClientProvider>
      );
    }

    try {
      root = createRoot(env.container);
      await React.act(async () => {
        root!.render(<EscapeAndFallbackHarness withMinimize />);
      });
      await React.act(async () => {
        await new Promise((r) => setTimeout(r, 30));
      });

      const backdrop = env.container.querySelector('[data-desk-overlay="chat"]') as HTMLElement | null;
      const panel = env.container.querySelector('[data-desk-overlay-panel="chat"]') as HTMLElement | null;
      expect(backdrop?.getAttribute("data-desk-overlay-reduced-motion")).toBe("true");
      expect(panel?.getAttribute("data-chat-reduced-motion")).toBe("true");

      // Escape minimizes chat when onMinimizeChat is provided.
      await React.act(async () => {
        env.dom.window.dispatchEvent(
          new env.dom.window.KeyboardEvent("keydown", {
            key: "Escape",
            bubbles: true,
            cancelable: true,
          }),
        );
      });
      expect(minimizeCount).toBe(1);
      expect(closeCount).toBe(0);

      // Re-render fresh instance without onMinimizeChat: backdrop click and Escape both invoke onClose.
      await React.act(async () => {
        root!.render(<EscapeAndFallbackHarness key="without-minimize" withMinimize={false} />);
      });
      await React.act(async () => {
        await new Promise((r) => setTimeout(r, 30));
      });
      const fallbackBackdrop = env.container.querySelector('[data-desk-overlay="chat"]') as HTMLElement | null;
      expect(fallbackBackdrop).not.toBeNull();

      await React.act(async () => {
        fallbackBackdrop!.dispatchEvent(new env.dom.window.MouseEvent("click", { bubbles: true }));
      });
      expect(closeCount).toBe(1);

      await React.act(async () => {
        env.dom.window.dispatchEvent(
          new env.dom.window.KeyboardEvent("keydown", {
            key: "Escape",
            bubbles: true,
            cancelable: true,
          }),
        );
      });
      expect(closeCount).toBe(2);
    } finally {
      if (root) {
        await React.act(async () => {
          root!.unmount();
        });
      }
      env.cleanup();
    }
  });
});
