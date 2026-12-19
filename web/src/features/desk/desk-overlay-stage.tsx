import * as React from "react";
import { AnimatePresence, motion } from "motion/react";
import { Activity, ArrowLeft, ArrowRight, BookOpen, FileCode2, Layers, LayoutGrid, X } from "lucide-react";
import type { DaySummaryResponse } from "@/api/generated/model";
import type { CommandAction } from "@/components/ui/command-palette";
import { OverlayHeader } from "@/components/ui/overlay-shell";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import type { ChatSettingsSection } from "@/features/coordinator/chat-settings-drawer";
import { findKnowledgeDoc, normalizeKnowledgeDocQuery, sheetShortLabel, type DeskSheet } from "@/features/desk/sliding-desk";
import { cn } from "@/lib/cn";
import { LEVEL_COLOR } from "@/lib/color-coding";
import { t, useT } from "@/lib/i18n";
import { EASE, OVERLAY_BACKDROP_VARIANTS, OVERLAY_PANEL_VARIANTS, SPRING, TRANSITION, staggerDelay } from "@/lib/motion";
import type { GraphLens, GraphNode, RealityGraph } from "@/lib/reality-graph";
import { entityStateMeta, parsePriorityPrefix, type StreamEntity } from "@/lib/stream-items";
import { ScrollFade } from "@/lib/use-scroll-fade";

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

const LazyGraphOverlay = React.lazy(() =>
  import("@/features/desk/graph-overlay").then((m) => ({ default: m.GraphOverlay })),
);
const LazyKnowledgeNavigatorSheet = React.lazy(() =>
  import("@/features/desk/knowledge-sheet").then((m) => ({ default: m.KnowledgeNavigatorSheet })),
);
const LazyAgentChatOverlay = lazyOverlay(
  () => import("@/features/coordinator/agent-chat-overlay"),
  "AgentChatOverlay",
  "../coordinator/agent-chat-overlay",
);
const LazyCommandPalettePanel = lazyOverlay(
  () => import("@/components/ui/command-palette"),
  "CommandPalettePanel",
  "../../components/ui/command-palette",
);

export type DeskOverlayMode =
  | null
  | { kind: "expose" }
  | { kind: "today" }
  | { kind: "coordinator"; tab?: "dispatches" | "runners" }
  | { kind: "chat"; settingsOpen?: boolean; settingsSection?: ChatSettingsSection }
  | { kind: "knowledge"; tab: "catalog" | "search" | "zones" | "rag" }
  | { kind: "graph" }
  | { kind: "search" };

const FOCUSABLE_SELECTOR = [
  "a[href]", "button:not([disabled])", 'input:not([disabled]):not([type="hidden"])',
  "select:not([disabled])", "textarea:not([disabled])", '[tabindex]:not([tabindex="-1"])',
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

function describeOverlaySheet(
  sheet: DeskSheet,
  entities: StreamEntity[],
  docs: KnowledgeDoc[],
  daySummary: DaySummaryResponse | undefined,
  realityGraph: RealityGraph,
) {
  if (sheet.kind === "stream") {
    const pending = entities.filter((e) => e.isPending).length;
    return {
      kindLabel: t("nav.stream"), title: t("overlay.streamTitle"),
      summary: t("overlay.streamSummary", { total: entities.length, pending }),
      footerMeta: t("overlay.streamFooter"), dotClass: "bg-info-fg",
    };
  }
  if (sheet.kind === "entity" || sheet.kind === "diff" || sheet.kind === "spec") {
    const ent = entities.find((e) => e.code === sheet.code);
    const parsedTitle = ent ? parsePriorityPrefix(ent.taskItem?.title || ent.title).cleanTitle : sheet.code;
    const kindLabel = sheet.kind === "diff" ? t("nav.diffShort", { code: sheet.code }) : sheet.kind === "spec" ? t("nav.planShort", { code: sheet.code }) : sheet.code;
    const fileCount = ent ? ent.paths.length || ent.openspecFiles.length : 0;
    const summary = sheet.kind === "diff"
      ? `${fileCount > 0 ? t("overlay.diffPathsPrefix", { count: fileCount }) : ""}${ent?.branch || "main"}`
      : sheet.kind === "spec"
        ? t("overlay.specSummary", { count: ent?.parts.length ?? 0, change: ent?.openspecChange || "OpenSpec" })
        : `${ent ? entityStateMeta(ent).label : ""}${ent?.letters.length ? t("overlay.entityMessagesSuffix", { count: ent.letters.length }) : ""}`;
    const footerMeta = sheet.kind === "diff"
      ? ent?.branch || t("overlay.codeChanges")
      : sheet.kind === "spec"
        ? ent?.openspecChange || t("overlay.specFallback")
        : ent?.isPending ? `${LEVEL_COLOR[ent.level].gateCode} · ${LEVEL_COLOR[ent.level].short}` : ent?.branch || t("overlay.taskFallback");
    const dotClass = sheet.kind === "diff" ? "bg-l1-bar" : sheet.kind === "spec" ? "bg-l2-bar" : ent?.isPending ? LEVEL_COLOR[ent.level].dot : "bg-muted-foreground/75";
    return { kindLabel, title: parsedTitle, summary, footerMeta, dotClass };
  }
  if (sheet.kind === "c4") {
    const c4 = realityGraph.nodesById.get(`c4:${sheet.nodeId}`)?.meta?.c4Node;
    return {
      kindLabel: `C4 · ${sheet.nodeId}`, title: c4?.label ?? sheet.nodeId,
      summary: c4?.tech || t("overlay.c4SummaryFallback"), footerMeta: c4?.layer || t("overlay.c4FooterFallback"), dotClass: "bg-c4-bar",
    };
  }
  if (sheet.kind === "doc") {
    const doc = findKnowledgeDoc(docs, sheet.docQuery);
    const normalized = normalizeKnowledgeDocQuery(sheet.docQuery) || sheet.docQuery;
    return {
      kindLabel: doc?.code ?? sheetShortLabel(sheet), title: doc?.title ?? normalized,
      summary: doc?.summary || t("overlay.docSummaryFallback"),
      footerMeta: doc?.category === "adr" ? doc.status || "ADR" : "OpenSpec", dotClass: "bg-l2-bar",
    };
  }
  if (sheet.kind === "knowledge") {
    return {
      kindLabel: t("nav.knowledge"), title: t("overlay.knowledgeTitle"),
      summary: t("overlay.knowledgeSummary", { count: docs.length }), footerMeta: t("nav.knowledgeBase"), dotClass: "bg-l1-bar",
    };
  }
  return {
    kindLabel: t("nav.today"), title: t("overlay.todayTitle"),
    summary: t("overlay.todaySummary", {
      runs: daySummary?.active_runs?.length ?? 0,
      merges: daySummary?.merges?.completed_count ?? 0,
    }),
    footerMeta: t("overlay.todayFooter"), dotClass: "bg-success-fg",
  };
}

function ExposeSheetIcon({ kind }: { kind: DeskSheet["kind"] }) {
  if (kind === "today") return <Activity className="size-3 shrink-0" />;
  if (kind === "diff") return <FileCode2 className="size-3 shrink-0 text-l1-fg" />;
  if (kind === "doc" || kind === "knowledge") return <BookOpen className="size-3 shrink-0 text-l2-fg" />;
  return <Layers className="size-3 shrink-0" />;
}

function ExposeSheetCard(props: {
  sheet: DeskSheet; idx: number; total: number; isFocused: boolean;
  meta: ReturnType<typeof describeOverlaySheet>;
  onSelect: () => void; onCloseSheet: (sheetId: string) => void;
  onReorderSheet: (fromIdx: number, toIdx: number) => void;
}) {
  const { sheet, idx, total, isFocused, meta, onSelect, onCloseSheet, onReorderSheet } = props;
  return (
    <motion.div
      layout
      initial={{ opacity: 0, scale: 0.94, y: 10 }}
      animate={{ opacity: 1, scale: 1, y: 0 }}
      exit={{ opacity: 0, scale: 0.92, transition: TRANSITION.exitFast }}
      whileHover={{ y: -2 }}
      whileTap={{ scale: 0.985 }}
      transition={{
        layout: SPRING.snap,
        opacity: { duration: 0.2, delay: staggerDelay(idx, 0.025, 6), ease: EASE.silk },
        scale: { ...SPRING.overlay, delay: staggerDelay(idx, 0.025, 6) },
        y: { ...SPRING.overlay, delay: staggerDelay(idx, 0.025, 6) },
      }}
      role="button"
      tabIndex={0}
      onClick={onSelect}
      onKeyDown={(e) => {
        if (e.target === e.currentTarget && (e.key === "Enter" || e.key === " ")) {
          e.preventDefault();
          onSelect();
        }
      }}
      className={cn(
        "group relative flex min-h-[164px] flex-col justify-between overflow-hidden rounded-2xl border p-4 text-left transition-[background-color,border-color,box-shadow] duration-150 cursor-pointer",
        isFocused ? "desk-sheet-active" : "desk-sheet-idle hover:bg-surface",
      )}
    >
      <div className="space-y-2">
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-2 min-w-0">
            <span className={cn("flex size-5 items-center justify-center rounded-md border font-mono text-[10px] font-semibold shrink-0", isFocused ? "border-border-strong bg-surface-subtle text-foreground" : "border-border-subtle text-muted-foreground")}>
              {idx + 1}
            </span>
            <span className={cn("size-1.5 rounded-full shrink-0", meta.dotClass)} />
            <span className="truncate font-mono text-[11.5px] font-semibold text-foreground">{meta.kindLabel}</span>
          </div>
          {total > 1 && (
            <button
              type="button"
              onClick={(e) => { e.stopPropagation(); onCloseSheet(sheet.id); }}
              aria-label={t("nav.closeSheet")}
              className="rounded-md p-1 text-muted-foreground opacity-50 hover:bg-surface-hover hover:text-foreground hover:opacity-100 cursor-pointer"
            >
              <X className="size-3.5" />
            </button>
          )}
        </div>
        <div className="text-[14px] font-semibold leading-snug text-foreground line-clamp-2 break-words [overflow-wrap:anywhere]">{meta.title}</div>
        <div className="text-[12px] text-muted-foreground line-clamp-2 break-words [overflow-wrap:anywhere]">{meta.summary}</div>
      </div>
      <div className="mt-4 flex items-center justify-between gap-2 border-t border-border-subtle pt-2.5">
        <span className="inline-flex min-w-0 items-center gap-1.5 text-[11px] text-muted-foreground">
          <ExposeSheetIcon kind={sheet.kind} />
          <span className="truncate font-mono text-[10.5px]">{meta.footerMeta}</span>
          {isFocused && (
            <span className="shrink-0 rounded-md border border-info-border bg-info-bg px-1.5 py-0 font-mono text-[9.5px] font-medium text-info-fg">{t("overlay.focusBadge")}</span>
          )}
        </span>
        {total > 1 && (
          <div className="inline-flex items-center gap-0.5" onClick={(e) => e.stopPropagation()}>
            <button type="button" disabled={idx === 0} onClick={() => onReorderSheet(idx, idx - 1)} title={t("overlay.moveLeft")} className="rounded-md p-1 text-muted-foreground hover:bg-surface-hover hover:text-foreground disabled:opacity-25 cursor-pointer disabled:cursor-default">
              <ArrowLeft className="size-3" />
            </button>
            <button type="button" disabled={idx === total - 1} onClick={() => onReorderSheet(idx, idx + 1)} title={t("overlay.moveRight")} className="rounded-md p-1 text-muted-foreground hover:bg-surface-hover hover:text-foreground disabled:opacity-25 cursor-pointer disabled:cursor-default">
              <ArrowRight className="size-3" />
            </button>
          </div>
        )}
      </div>
    </motion.div>
  );
}

function ExposeOverlayPanel(props: {
  sheets: DeskSheet[]; focusedSheetId: string; entities: StreamEntity[]; docs: KnowledgeDoc[];
  daySummary?: DaySummaryResponse; realityGraph: RealityGraph;
  onFocusSheet: (sheetId: string) => void; onCloseSheet: (sheetId: string) => void;
  onReorderSheet: (fromIdx: number, toIdx: number) => void; onClose: () => void;
}) {
  const tr = useT();
  const { sheets, focusedSheetId, entities, docs, daySummary, realityGraph, onFocusSheet, onCloseSheet, onReorderSheet, onClose } = props;
  return (
    <motion.div
      key="overlay-expose" role="dialog" aria-modal="true" aria-label={tr("overlay.exposeTitle")}
      variants={OVERLAY_PANEL_VARIANTS} initial="hidden" animate="visible" exit="exit"
      onClick={(e) => e.stopPropagation()}
      className="flex h-full w-full max-w-[1040px] flex-col overflow-hidden"
    >
      <OverlayHeader
        icon={<LayoutGrid className="size-4 text-muted-foreground" />}
        title={tr("overlay.exposeTitle")}
        meta={<span className="font-mono text-[11px] text-muted-foreground">{sheets.length}</span>}
        hint={tr("overlay.exposeHint")}
        onClose={onClose}
      />
      <ScrollFade className="min-h-0 flex-1 overflow-y-auto no-scrollbar px-1 py-1 pb-8">
        <div className="grid grid-cols-1 gap-3.5 sm:grid-cols-2 lg:grid-cols-3">
          <AnimatePresence mode="popLayout">
            {sheets.map((sheet, idx) => (
              <ExposeSheetCard
                key={sheet.id} sheet={sheet} idx={idx} total={sheets.length}
                isFocused={sheet.id === focusedSheetId}
                meta={describeOverlaySheet(sheet, entities, docs, daySummary, realityGraph)}
                onSelect={() => { onFocusSheet(sheet.id); onClose(); }}
                onCloseSheet={onCloseSheet} onReorderSheet={onReorderSheet}
              />
            ))}
          </AnimatePresence>
        </div>
      </ScrollFade>
    </motion.div>
  );
}

function useOverlayFocusTrap(stageRef: React.RefObject<HTMLDivElement | null>, modeKind: string | null) {
  const prevFocusedRef = React.useRef<HTMLElement | null>(null);
  const wasOpenRef = React.useRef(false);
  const isOpen = modeKind !== null;

  React.useEffect(() => {
    if (isOpen && !wasOpenRef.current) {
      prevFocusedRef.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    } else if (!isOpen && wasOpenRef.current) {
      const toRestore = prevFocusedRef.current;
      prevFocusedRef.current = null;
      if (toRestore && toRestore.isConnected) toRestore.focus({ preventScroll: true });
    }
    wasOpenRef.current = isOpen;
  }, [isOpen]);

  React.useEffect(() => () => {
    const toRestore = prevFocusedRef.current;
    prevFocusedRef.current = null;
    if (toRestore && toRestore.isConnected) toRestore.focus({ preventScroll: true });
  }, []);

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
      if (focusables.length === 0) { e.preventDefault(); stage.focus({ preventScroll: true }); return; }
      const first = focusables[0];
      const last = focusables[focusables.length - 1];
      if (!active || !stage.contains(active) || active === stage) {
        e.preventDefault();
        (e.shiftKey ? last : first).focus();
        return;
      }
      if (e.shiftKey && active === first) { e.preventDefault(); last.focus(); }
      else if (!e.shiftKey && active === last) { e.preventDefault(); first.focus(); }
    };
    window.addEventListener("keydown", onKeyDown, true);
    return () => window.removeEventListener("keydown", onKeyDown, true);
  }, [modeKind, stageRef]);
}

export interface DeskOverlayStageProps {
  mode: DeskOverlayMode; onClose: () => void; onSwitchMode: (next: DeskOverlayMode) => void;
  sheets: DeskSheet[]; focusedSheetId: string; entities: StreamEntity[]; docs: KnowledgeDoc[];
  daySummary?: DaySummaryResponse; isLive: boolean; isInboxZero: boolean; realityGraph: RealityGraph;
  graphLens?: GraphLens; onGraphLensChange?: (next: GraphLens) => void; paletteActions: CommandAction[];
  onFocusSheet: (sheetId: string) => void; onCloseSheet: (sheetId: string) => void;
  onReorderSheet: (fromIdx: number, toIdx: number) => void;
  onSelectGraphNode: (node: GraphNode, opts: { shiftKey: boolean }) => void;
  onOpenEntityFromOverlay: (code: string) => void; onOpenDocFromOverlay: (docQuery: string) => void;
  onSwitchToThreads: () => void; onRefresh: () => void;
  chiefChatDraft?: string; onChiefChatDraftChange?: (next: string) => void;
}

export function DeskOverlayStage(props: DeskOverlayStageProps) {
  const tr = useT();
  const {
    mode, onClose, sheets, focusedSheetId, entities, docs, daySummary,
    isLive, realityGraph, graphLens, onGraphLensChange, paletteActions,
    onFocusSheet, onCloseSheet, onReorderSheet, onSelectGraphNode,
    onOpenEntityFromOverlay, onOpenDocFromOverlay,
    chiefChatDraft, onChiefChatDraftChange,
  } = props;
  const openDocIds = React.useMemo(
    () => sheets.filter((s): s is Extract<DeskSheet, { kind: "doc" }> => s.kind === "doc").map((s) => s.docQuery),
    [sheets],
  );
  const stageRef = React.useRef<HTMLDivElement>(null);
  useOverlayFocusTrap(stageRef, mode?.kind ?? null);

  return (
    <AnimatePresence>
      {mode !== null && (
        <motion.div
          ref={stageRef} tabIndex={-1} key="desk-overlay-stage-backdrop" data-desk-overlay={mode.kind}
          variants={OVERLAY_BACKDROP_VARIANTS} initial="hidden" animate="visible" exit="exit"
          onClick={onClose}
          className={cn(
            "absolute inset-0 z-40 flex flex-col items-center bg-canvas/20 dark:bg-canvas/55 backdrop-blur-[6px] p-4 sm:p-8 outline-none",
            mode.kind === "search" ? "justify-start pt-[9vh]" : "justify-center",
          )}
        >
          <AnimatePresence mode="wait">
            {mode.kind === "expose" && (
              <ExposeOverlayPanel
                key="overlay-expose" sheets={sheets} focusedSheetId={focusedSheetId}
                entities={entities} docs={docs} daySummary={daySummary} realityGraph={realityGraph}
                onFocusSheet={onFocusSheet} onCloseSheet={onCloseSheet} onReorderSheet={onReorderSheet} onClose={onClose}
              />
            )}
            {(mode.kind === "today" || mode.kind === "coordinator" || mode.kind === "chat") && (
              <React.Suspense
                key="overlay-chat"
                fallback={
                  <div className="flex h-full w-full items-center justify-center text-[12px] text-muted-foreground">
                    {tr("common.loading")}
                  </div>
                }
              >
                <LazyAgentChatOverlay
                  isLive={isLive}
                  draft={chiefChatDraft}
                  onDraftChange={onChiefChatDraftChange}
                  initialSettingsOpen={
                    mode.kind === "coordinator"
                      ? mode.tab === "runners"
                      : mode.kind === "chat"
                        ? Boolean(mode.settingsOpen)
                        : false
                  }
                  initialSettingsSection={
                    mode.kind === "coordinator" && mode.tab === "runners"
                      ? "runners"
                      : mode.kind === "chat"
                        ? mode.settingsSection
                        : undefined
                  }
                  onClose={onClose}
                  onOpenEntity={onOpenEntityFromOverlay}
                />
              </React.Suspense>
            )}
            {mode.kind === "knowledge" && (
              <motion.div
                key="overlay-knowledge" role="dialog" aria-modal="true" aria-label={tr("nav.knowledge")}
                variants={OVERLAY_PANEL_VARIANTS} initial="hidden" animate="visible" exit="exit"
                onClick={(e) => e.stopPropagation()} className="flex h-full w-full max-w-[1040px] flex-col overflow-hidden"
              >
                <React.Suspense fallback={<div className="flex h-full w-full items-center justify-center text-[12px] text-muted-foreground">{tr("overlay.loadingKnowledge")}</div>}>
                  <LazyKnowledgeNavigatorSheet
                    layout="overlay" docs={docs} isLive={isLive} initialMode={mode.tab} openDocIds={openDocIds}
                    onOpenDoc={(docQuery) => { onClose(); onOpenDocFromOverlay(docQuery); }} onCloseSheet={onClose}
                  />
                </React.Suspense>
              </motion.div>
            )}
            {mode.kind === "graph" && (
              <motion.div
                key="overlay-graph" variants={OVERLAY_PANEL_VARIANTS} initial="hidden" animate="visible" exit="exit"
                className="flex h-full w-full items-center justify-center overflow-hidden"
              >
                <React.Suspense fallback={<div className="flex h-full w-full items-center justify-center text-[12px] text-muted-foreground">{tr("overlay.loadingGraph")}</div>}>
                  <LazyGraphOverlay
                    embedded open graph={realityGraph} sheets={sheets} focusedSheetId={focusedSheetId}
                    entities={entities} docs={docs} lens={graphLens} onLensChange={onGraphLensChange}
                    onClose={onClose} onSelectNode={onSelectGraphNode}
                    onOpenEntity={(code) => { onClose(); onOpenEntityFromOverlay(code); }}
                  />
                </React.Suspense>
              </motion.div>
            )}
            {mode.kind === "search" && (
              <motion.div
                key="overlay-search" role="dialog" aria-modal="true" aria-label={tr("nav.searchTitle")}
                variants={OVERLAY_PANEL_VARIANTS} initial="hidden" animate="visible" exit="exit"
                onClick={(e) => e.stopPropagation()} className="w-[min(92vw,680px)]"
              >
                <React.Suspense
                  fallback={
                    <div className="flex min-h-[160px] w-full items-center justify-center text-[12px] text-muted-foreground">
                      {tr("common.loading")}
                    </div>
                  }
                >
                  <LazyCommandPalettePanel frameless actions={paletteActions} onClose={onClose} />
                </React.Suspense>
              </motion.div>
            )}
          </AnimatePresence>
        </motion.div>
      )}
    </AnimatePresence>
  );
}
