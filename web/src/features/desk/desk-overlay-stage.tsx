import { AnimatePresence, motion } from "motion/react";
import * as React from "react";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import type { ChatSettingsSection } from "@/features/coordinator/chat-settings-drawer";
import type { DeskSheet } from "@/features/desk/sliding-desk";
import type { FrictionTaskDraft } from "@/features/desk/today-shift-friction";
import type { TodayShiftOverlayProps } from "@/features/desk/today-shift-overlay";
import { OverlaySurface } from "@/components/ui/overlay-shell";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import { OVERLAY_BACKDROP_VARIANTS, OVERLAY_PANEL_VARIANTS } from "@/lib/motion";
import type { GraphNode, RealityGraph } from "@/lib/reality-graph";
import type { StreamEntity } from "@/lib/stream-items";

type BunImportMeta = ImportMeta & {
  require?: (specifier: string) => Record<string, unknown>;
};

function lazyOverlay<M, K extends keyof M>(
  loader: () => Promise<M>,
  exportName: K,
  ssrSpecifier: string,
): M[K] {
  if (typeof window === "undefined") {
    const req = (import.meta as BunImportMeta).require;
    if (typeof req === "function") {
      return req(ssrSpecifier)[exportName as string] as M[K];
    }
  }
  return React.lazy(() =>
    loader().then((m) => ({
      default: m[exportName] as unknown as React.ComponentType<object>,
    })),
  ) as unknown as M[K];
}

const LazyExposeOverlay = lazyOverlay(
  () => import("@/features/desk/expose-overlay"),
  "ExposeOverlay",
  "./expose-overlay",
);
const LazyTerritoryOverlay = lazyOverlay(
  () => import("@/features/desk/territory-overlay"),
  "TerritoryOverlay",
  "./territory-overlay",
);
const LazyAgentChatOverlay = lazyOverlay(
  () => import("@/features/coordinator/agent-chat-overlay"),
  "AgentChatOverlay",
  "../coordinator/agent-chat-overlay",
);
const LazyTodayShiftOverlay = lazyOverlay(
  () => import("@/features/desk/today-shift-overlay"),
  "TodayShiftOverlay",
  "./today-shift-overlay",
);

export type DeskOverlayMode =
  | null
  | { kind: "expose" }
  | { kind: "today" }
  | { kind: "coordinator"; tab?: "dispatches" | "runners" }
  | { kind: "chat"; settingsOpen?: boolean; settingsSection?: ChatSettingsSection }
  | { kind: "knowledge"; tab: "catalog" | "search" | "zones" | "rag" }
  | { kind: "graph" };

const FOCUSABLE_SELECTOR = [
  "a[href]",
  "button:not([disabled])",
  'input:not([disabled]):not([type="hidden"])',
  "select:not([disabled])",
  "textarea:not([disabled])",
  '[tabindex]:not([tabindex="-1"])',
].join(", ");

function getFocusableElements(container: HTMLElement): HTMLElement[] {
  return Array.from(container.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)).filter(
    (el) =>
      !el.hasAttribute("disabled") &&
      el.getAttribute("aria-hidden") !== "true" &&
      !el.closest("[inert]") &&
      (el.offsetParent !== null || el.getClientRects().length > 0),
  );
}

function useOverlayFocusTrap(
  stageRef: React.RefObject<HTMLDivElement | null>,
  modeKind: string | null,
) {
  const prevFocusedRef = React.useRef<HTMLElement | null>(null);
  const wasOpenRef = React.useRef(false);
  const isOpen = modeKind !== null;

  React.useEffect(() => {
    if (isOpen && !wasOpenRef.current) {
      prevFocusedRef.current =
        document.activeElement instanceof HTMLElement ? document.activeElement : null;
    } else if (!isOpen && wasOpenRef.current) {
      const toRestore = prevFocusedRef.current;
      prevFocusedRef.current = null;
      if (toRestore && toRestore.isConnected) toRestore.focus({ preventScroll: true });
    }
    wasOpenRef.current = isOpen;
  }, [isOpen]);

  React.useEffect(
    () => () => {
      const toRestore = prevFocusedRef.current;
      prevFocusedRef.current = null;
      if (toRestore && toRestore.isConnected) toRestore.focus({ preventScroll: true });
    },
    [],
  );

  React.useEffect(() => {
    if (!modeKind) return;
    const raf = window.requestAnimationFrame(() => {
      const stage = stageRef.current;
      if (!stage) return;
      const active = document.activeElement;
      if (active instanceof HTMLElement && stage.contains(active) && active !== stage) return;
      stage.focus({ preventScroll: true });
    });
    return () => window.cancelAnimationFrame(raf);
  }, [modeKind, stageRef]);

  React.useEffect(() => {
    if (!modeKind) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key !== "Tab") return;
      const stage = stageRef.current;
      if (!stage) return;
      const active = document.activeElement as HTMLElement | null;
      if (active?.closest('[data-slot="dialog-content"]') && !stage.contains(active)) return;
      const focusables = getFocusableElements(stage);
      if (focusables.length === 0) {
        e.preventDefault();
        stage.focus({ preventScroll: true });
        return;
      }
      const first = focusables[0];
      const last = focusables[focusables.length - 1];
      if (!active || !stage.contains(active) || active === stage) {
        e.preventDefault();
        (e.shiftKey ? last : first).focus();
        return;
      }
      if (e.shiftKey && active === first) {
        e.preventDefault();
        last.focus();
      } else if (!e.shiftKey && active === last) {
        e.preventDefault();
        first.focus();
      }
    };
    window.addEventListener("keydown", onKeyDown, true);
    return () => window.removeEventListener("keydown", onKeyDown, true);
  }, [modeKind, stageRef]);
}

export interface DeskOverlayStageProps {
  mode: DeskOverlayMode;
  onClose: () => void;
  onSwitchMode: (next: DeskOverlayMode) => void;
  sheets: DeskSheet[];
  focusedSheetId: string;
  entities: StreamEntity[];
  docs: KnowledgeDoc[];
  isLive: boolean;
  isInboxZero: boolean;
  realityGraph: RealityGraph;
  onFocusSheet: (sheetId: string) => void;
  onCloseSheet: (sheetId: string) => void;
  onReorderSheet: (fromIdx: number, toIdx: number) => void;
  onSelectGraphNode: (node: GraphNode, opts: { shiftKey: boolean }) => void;
  onOpenEntityFromOverlay: (code: string) => void;
  onOpenDocFromOverlay: (docQuery: string) => void;
  onSwitchToThreads: () => void;
  onRefresh: () => void;
  onCreateFrictionTask?: (draft: FrictionTaskDraft) => void;
  retrospectiveTask?: TodayShiftOverlayProps["retrospectiveTask"];
  chiefChatDraft?: string;
  onChiefChatDraftChange?: (next: string) => void;
  chatMinimized?: boolean;
  onMinimizeChat?: () => void;
  onChatStreamingChange?: (streaming: boolean) => void;
}

const OVERLAY_WIDTH_BY_KIND: Record<Exclude<DeskOverlayMode, null>["kind"], string> = {
  expose: "max-w-[1080px]",
  knowledge: "max-w-[1440px]",
  chat: "max-w-[1220px]",
  coordinator: "max-w-[1220px]",
  today: "max-w-[1360px]",
  graph: "max-w-[1440px]",
};

function OverlayLoadingFallback({ label }: { label: string }) {
  return (
    <div className="flex h-full w-full items-center justify-center text-[12px] text-muted-foreground">
      {label}
    </div>
  );
}

function renderOverlayContent(
  props: DeskOverlayStageProps & {
    mode: Exclude<DeskOverlayMode, null>;
    openDocIds: string[];
    chatLayout: "drawer" | "expanded";
    onChatLayoutChange: (next: "drawer" | "expanded") => void;
    onChatSessionsOpenChange: (open: boolean) => void;
  },
  tr: ReturnType<typeof useT>,
): React.ReactNode {
  const {
    mode, onClose, sheets, focusedSheetId, entities, docs, openDocIds,
    isLive, realityGraph,
    onFocusSheet, onCloseSheet, onReorderSheet, onSelectGraphNode,
    onOpenEntityFromOverlay, onOpenDocFromOverlay, onCreateFrictionTask,
    chiefChatDraft, onChiefChatDraftChange,
  } = props;

  if (mode.kind === "expose") {
    return (
      <React.Suspense fallback={<OverlayLoadingFallback label={tr("common.loading")} />}>
        <LazyExposeOverlay
          sheets={sheets} focusedSheetId={focusedSheetId} entities={entities} docs={docs}
          realityGraph={realityGraph} onFocusSheet={onFocusSheet} onCloseSheet={onCloseSheet}
          onReorderSheet={onReorderSheet} onClose={onClose}
        />
      </React.Suspense>
    );
  }
  if (mode.kind === "today") {
    return (
      <React.Suspense fallback={<OverlayLoadingFallback label={tr("today.shift.loading")} />}>
        <LazyTodayShiftOverlay
          isLive={isLive}
          onClose={onClose}
          onOpenEntity={onOpenEntityFromOverlay}
          entities={entities}
          realityGraph={realityGraph}
          onCreateFrictionTask={onCreateFrictionTask}
          retrospectiveTask={props.retrospectiveTask}
        />
      </React.Suspense>
    );
  }
  if (mode.kind === "coordinator" || mode.kind === "chat") {
    const initialSettingsOpen =
      mode.kind === "coordinator" ? mode.tab === "runners" : Boolean(mode.settingsOpen);
    const initialSettingsSection =
      mode.kind === "coordinator" && mode.tab === "runners"
        ? "runners"
        : mode.kind === "chat" ? mode.settingsSection : undefined;
    return (
      <React.Suspense fallback={<OverlayLoadingFallback label={tr("common.loading")} />}>
        <LazyAgentChatOverlay
          isLive={isLive} draft={chiefChatDraft} onDraftChange={onChiefChatDraftChange}
          initialSettingsOpen={initialSettingsOpen} initialSettingsSection={initialSettingsSection}
          layout={props.chatLayout} onLayoutChange={props.onChatLayoutChange}
          onSessionsOpenChange={props.onChatSessionsOpenChange}
          onMinimize={props.onMinimizeChat} onStreamingChange={props.onChatStreamingChange}
          onClose={onClose} onOpenEntity={onOpenEntityFromOverlay}
        />
      </React.Suspense>
    );
  }
  if (mode.kind === "knowledge" || mode.kind === "graph") {
    const loadingLabel =
      mode.kind === "knowledge" ? tr("overlay.loadingKnowledge") : tr("overlay.loadingGraph");
    return (
      <React.Suspense fallback={<OverlayLoadingFallback label={loadingLabel} />}>
        <LazyTerritoryOverlay
          embedded
          open
          mode={mode}
          graph={realityGraph}
          sheets={sheets}
          focusedSheetId={focusedSheetId}
          entities={entities}
          docs={docs}
          isLive={isLive}
          openDocIds={openDocIds}
          onClose={onClose}
          onSwitchMode={props.onSwitchMode}
          onSelectNode={onSelectGraphNode}
          onOpenEntity={onOpenEntityFromOverlay}
          onOpenDoc={(docQuery) => { onClose(); onOpenDocFromOverlay(docQuery); }}
        />
      </React.Suspense>
    );
  }
  return null;
}

function DeskOverlayPanel(
  props: DeskOverlayStageProps & {
    mode: Exclude<DeskOverlayMode, null>;
    openDocIds: string[];
    chatLayout: "drawer" | "expanded";
    onChatLayoutChange: (next: "drawer" | "expanded") => void;
  },
) {
  const tr = useT();
  const { chatLayout, onChatLayoutChange } = props;
  const [chatSessionsOpen, setChatSessionsOpen] = React.useState(false);
  const isChatMode = props.mode.kind === "chat" || props.mode.kind === "coordinator";
  const panelKey =
    props.mode.kind === "coordinator"
      ? "chat"
      : props.mode.kind === "knowledge" || props.mode.kind === "graph"
        ? "territory"
        : props.mode.kind;
  const panelWidthClass = isChatMode
    ? chatLayout === "drawer"
      ? cn("self-end ml-auto", chatSessionsOpen ? "max-w-[1040px]" : "max-w-[840px]")
      : "self-center max-w-[1220px]"
    : OVERLAY_WIDTH_BY_KIND[props.mode.kind];
  return (
    <motion.div
      key={`overlay-${panelKey}`}
      data-desk-overlay-panel={props.mode.kind}
      data-chat-panel-layout={isChatMode ? chatLayout : undefined}
      variants={OVERLAY_PANEL_VARIANTS}
      initial="hidden"
      animate="visible"
      exit="exit"
      onClick={(e) => e.stopPropagation()}
      className={cn(
        "pointer-events-auto flex h-full max-h-[920px] w-full flex-col transition-[max-width] duration-200",
        panelWidthClass,
      )}
    >
      <OverlaySurface>
        {renderOverlayContent(
          {
            ...props,
            chatLayout,
            onChatLayoutChange,
            onChatSessionsOpenChange: setChatSessionsOpen,
          },
          tr,
        )}
      </OverlaySurface>
    </motion.div>
  );
}

export function DeskOverlayStage(props: DeskOverlayStageProps) {
  const { mode, onClose, sheets, chatMinimized = false } = props;
  const [chatLayout, setChatLayout] = React.useState<"drawer" | "expanded">("drawer");
  const openDocIds = React.useMemo(
    () =>
      sheets
        .filter((s): s is Extract<DeskSheet, { kind: "doc" }> => s.kind === "doc")
        .map((s) => s.docQuery),
    [sheets],
  );
  const isChatMode = mode?.kind === "chat" || mode?.kind === "coordinator";
  const isFloatingDrawer = isChatMode && chatLayout === "drawer";
  const isHiddenMinimized = isChatMode && chatMinimized;
  const stageRef = React.useRef<HTMLDivElement>(null);
  useOverlayFocusTrap(stageRef, isFloatingDrawer || isHiddenMinimized ? null : (mode?.kind ?? null));

  return (
    <AnimatePresence>
      {mode !== null && (
        <motion.div
          ref={stageRef}
          tabIndex={-1}
          key="desk-overlay-stage-backdrop"
          data-desk-overlay={mode.kind}
          data-desk-overlay-blocking={isFloatingDrawer ? "false" : "true"}
          data-desk-overlay-minimized={isHiddenMinimized ? "true" : "false"}
          aria-hidden={isHiddenMinimized || undefined}
          variants={OVERLAY_BACKDROP_VARIANTS}
          initial="hidden"
          animate="visible"
          exit="exit"
          onClick={isFloatingDrawer ? undefined : onClose}
          className={cn(
            "inset-0 flex flex-col items-center p-3 sm:p-6 outline-none absolute z-40 justify-center",
            isFloatingDrawer
              ? "bg-transparent pointer-events-none"
              : "bg-canvas/45 dark:bg-canvas/52 backdrop-blur-[6px]",
            isHiddenMinimized && "hidden pointer-events-none",
          )}
        >
          <AnimatePresence mode="wait">
            <DeskOverlayPanel
              {...props}
              mode={mode}
              openDocIds={openDocIds}
              chatLayout={chatLayout}
              onChatLayoutChange={setChatLayout}
            />
          </AnimatePresence>
        </motion.div>
      )}
    </AnimatePresence>
  );
}
