import type * as React from "react";
import { motion } from "motion/react";
import { GripVertical } from "lucide-react";
import { cn } from "@/lib/cn";
import { SPRING, TRANSITION } from "@/lib/motion";
import { DeskNavContext, type DeskNavigator } from "@/lib/nav-graph";
import { findKnowledgeDoc, sheetShortLabel, sheetAccentClass, defaultSheetWidth, SPINE_WIDTH, TRACK_PAD } from "./desk-sheets";
import type { SlidingDeskProps } from "./desk-props";
import type { SlidingDeskState } from "./use-sliding-desk";
import type { DeskPaneProps } from "./pane-props";
import { resolveEntityGitDiffTarget } from "@/features/stream/stream-diff-comments";
import { DeskPaneBody } from "./desk-pane-body";
import { DeskPaneActions } from "./desk-pane-actions";
import type { DeskSheet } from "./desk-sheets";

function CollapsedBookmarkSpine({
  sheet,
  idx,
  label,
  spineDotClass,
  sheetsCount,
  isDraggingThis,
  onPointerDown,
  onClick,
  onPointerEnter,
  onPointerLeave,
}: {
  sheet: DeskSheet;
  idx: number;
  label: string;
  spineDotClass: string;
  sheetsCount: number;
  isDraggingThis: boolean;
  onPointerDown: (e: React.PointerEvent<HTMLButtonElement>) => void;
  onClick: () => void;
  onPointerEnter: (e: React.PointerEvent<HTMLButtonElement>) => void;
  onPointerLeave: () => void;
}) {
  return (
    <button
      type="button"
      draggable={false}
      data-spine-drag="true"
      onPointerDown={onPointerDown}
      onClick={onClick}
      onPointerEnter={onPointerEnter}
      onPointerLeave={onPointerLeave}
      aria-label={`Развернуть или перетащить лист «${label}»`}
      className={cn(
        "group/spine touch-none flex h-full w-full flex-col items-center justify-between py-3.5 text-muted-foreground hover:bg-surface hover:text-foreground transition-colors select-none",
        sheetsCount > 1
          ? isDraggingThis
            ? "cursor-grabbing bg-surface text-foreground"
            : "cursor-grab active:cursor-grabbing"
          : "cursor-pointer",
      )}
    >
      <div className="flex flex-col items-center gap-1">
        <span className="flex size-5.5 items-center justify-center rounded-lg border border-border-subtle bg-surface font-mono text-[10px] font-semibold text-foreground/80 shadow-[0_1px_2px_oklch(0_0_0/5%)]">
          {idx + 1}
        </span>
        {sheetsCount > 1 && (
          <GripVertical className="size-3 text-muted-foreground/40 opacity-0 transition-opacity duration-150 group-hover/spine:opacity-100" />
        )}
      </div>
      <span
        style={{ writingMode: "vertical-rl" }}
        className={cn(
          "rotate-180 truncate overflow-hidden max-w-full max-h-[300px] font-mono text-[11.5px] font-medium tracking-wide",
          sheetAccentClass(sheet),
        )}
      >
        {label}
      </span>
      <span className={cn("size-2 rounded-full", spineDotClass)} />
    </button>
  );
}

function getSpineDotClass(kind: DeskSheet["kind"]): string {
  if (kind === "diff") return "bg-l1-bar";
  if (kind === "spec" || kind === "doc") return "bg-l2-bar";
  if (kind === "c4") return "bg-c4-bar";
  return "bg-foreground/75";
}

type RenderedPaneProps = {
  props: SlidingDeskProps;
  state: SlidingDeskState;
  details: DeskPaneProps;
};

function createSheetNavigator(
  { onStackEntitySheet, onStackDiffSheet, onStackDocSheet, onOpenZones, nav, isLive }: SlidingDeskProps,
  sheet: DeskSheet,
  entity?: DeskPaneProps["sheetEntity"],
): DeskNavigator {
  return {
    openTask: (code) => onStackEntitySheet(code, sheet.id),
    openTaskThread: (code) => onStackEntitySheet(code, sheet.id),
    openFile: isLive && (entity || sheet.kind === "file") && nav.openFile ? (source) => {
      const revision = source.kind === "repository" && entity ? resolveEntityGitDiffTarget(entity) : null;
      nav.openFile?.(source.kind === "repository"
        ? { ...source, head: revision?.head ?? source.head, repo: revision?.repo ?? source.repo }
        : source, sheet.id);
    } : undefined,
    openReview: ({ taskCode }) => {
      if (taskCode) onStackDiffSheet(taskCode, sheet.id);
    },
    openKnowledge: ({ docQuery, mode }) => {
      if (docQuery && (!mode || mode === "catalog")) {
        onStackDocSheet(docQuery, sheet.id);
      } else if (mode === "zones") {
        onOpenZones(sheet.id);
      } else {
        nav.openKnowledge({ docQuery, mode });
      }
    },
  };
}

function paneGeometry({ props, state, details }: RenderedPaneProps) {
  const { sheet, idx, isFocused } = details;
  const { draggingSheet } = state;
  const isCollapsed = state.collapsedIds.has(sheet.id);
  const isLinked = props.linkedSheetId === sheet.id && !isFocused;
  const label = sheetShortLabel(sheet);
  const targetW = isCollapsed
    ? SPINE_WIDTH
    : state.customWidths[sheet.id] ?? defaultSheetWidth(sheet.kind);
  const isResizingThis = state.resizingSheetId === sheet.id;
  const isDraggingThis = draggingSheet?.id === sheet.id;
  const isSettlingThis = state.settlingSheetId === sheet.id;
  const isPreviewNeighbor = draggingSheet?.previewNeighborId === sheet.id;
  const stickyLeft = state.stickyLefts[idx] ?? idx * 38;
  // Show crisp clickable & draggable 36px vertical paper-folder spine on desktop multi-sheet decks;
  // hide on compact (<860px) single-page snap viewports to reclaim full horizontal width.
  const showOverflowSpine = !isCollapsed && props.sheets.length >= 2 && state.trackWidth >= 860;
  const motionX = isDraggingThis ? draggingSheet.dx : isPreviewNeighbor ? draggingSheet.previewNudgeX : 0;
  return {
    isCollapsed, isLinked, label, targetW, isResizingThis, isDraggingThis,
    isSettlingThis, isPreviewNeighbor, stickyLeft, showOverflowSpine, motionX,
  };
}

type PositionedPaneProps = RenderedPaneProps & { geometry: ReturnType<typeof paneGeometry> };

const PANE_FOCUS_IGNORE_SELECTOR = [
  '[data-fold-trigger="true"]',
  '[data-spine-drag="true"]',
  '[data-resize-handle="true"]',
  '[data-sheet-close="true"]',
  "button",
  "a[href]",
  "input",
  "textarea",
  "select",
  "label",
  "summary",
  '[role="button"]',
  '[role="link"]',
  '[role="checkbox"]',
  '[role="radio"]',
  '[role="switch"]',
  '[role="tab"]',
  '[role="menuitem"]',
  '[role="menuitemcheckbox"]',
  '[role="option"]',
  '[contenteditable="true"]',
].join(", ");

export function focusFromPaneMouseDown(
  e: Pick<React.MouseEvent, "target">,
  { props, state, details }: RenderedPaneProps,
  isCollapsed: boolean,
) {
  const { sheet, isFocused } = details;
  const rawTarget = e.target as Node | null;
  const target =
    rawTarget && "closest" in rawTarget
      ? (rawTarget as HTMLElement)
      : (rawTarget?.parentElement ?? null);
  if (target?.closest(PANE_FOCUS_IGNORE_SELECTOR)) {
    return;
  }
  if (!isCollapsed && !isFocused) {
    // Focus silently if already visible so clicks/text-selection never fight smooth scroll!
    const el = state.sheetRefs.current.get(sheet.id);
    const isTucked = el?.getAttribute("data-tucked") === "true";
    if (isTucked || !props.onFocusSheetSilent) {
      props.onFocusSheet(sheet.id);
    } else {
      props.onFocusSheetSilent(sheet.id);
    }
  }
}

function DeskPaneFrame({ props, state, details, geometry, children }: PositionedPaneProps & { children: React.ReactNode }) {
  const { sheet, idx, isFocused } = details;
  const { trackWidth, sheetRefs, flowSyncRef } = state;
  const { isCollapsed, isLinked, targetW, isResizingThis, isDraggingThis, isSettlingThis, isPreviewNeighbor, stickyLeft, motionX } = geometry;
  return (
    <motion.section
      key={sheet.id}
      data-sheet-id={sheet.id}
      data-focused={isFocused ? "true" : "false"}
      data-collapsed={isCollapsed ? "true" : "false"}
      data-dragging={isDraggingThis ? "true" : undefined}
      ref={(el) => {
        if (el) {
          sheetRefs.current.set(sheet.id, el);
          return () => {
            if (sheetRefs.current.get(sheet.id) === el) {
              sheetRefs.current.delete(sheet.id);
            }
          };
        }
      }}
      initial={{ opacity: 0, x: 22, scale: 0.99 }}
      animate={{
        opacity: 1,
        x: motionX,
        y: isDraggingThis ? -2 : 0,
        scale: isDraggingThis ? 1.01 : 1,
      }}
      exit={{
        opacity: 0,
        x: -10,
        scale: 0.978,
        zIndex: 1,
        pointerEvents: "none",
        transition: TRANSITION.exitFast,
      }}
      transition={
        isDraggingThis
          ? TRANSITION.instant
          : isSettlingThis || isPreviewNeighbor
            ? SPRING.snap
            : SPRING.sheet
      }
      onUpdate={() => flowSyncRef.current?.(60)}
      onAnimationComplete={() => flowSyncRef.current?.(160)}
      onTransitionEnd={(e) => {
        if (
          e.target === e.currentTarget &&
          (e.propertyName === "width" || e.propertyName === "left")
        ) {
          flowSyncRef.current?.(140);
        }
      }}
      onMouseDown={(e) => focusFromPaneMouseDown(e, { props, state, details }, isCollapsed)}
      style={{
        left: trackWidth >= 860 ? `${stickyLeft}px` : undefined,
        zIndex: isDraggingThis ? 30 : isSettlingThis ? 29 : 10 + idx,
        width: isCollapsed
          ? `${SPINE_WIDTH}px`
          : trackWidth < 768
            ? `calc(100vw - 24px)`
            : `${Math.min(targetW, Math.max(320, trackWidth - stickyLeft - TRACK_PAD * 2))}px`,
      }}
      className={cn(
        "group/sheet top-0 flex h-full min-h-0 shrink-0 flex-row overflow-hidden rounded-2xl border",
        trackWidth < 768 && "snap-start scroll-ml-3",
        isResizingThis || isDraggingThis
          ? "transition-none"
          : "transition-[width,left,box-shadow,border-color,background-color] duration-[260ms] ease-[var(--ease-silk)]",
        trackWidth >= 860 ? "sticky" : "relative",
        idx > 0 && "shadow-[-10px_0_24px_-14px_oklch(0_0_0/16%)] dark:shadow-[-12px_0_28px_-12px_oklch(0_0_0/70%)]",
        isFocused ? "desk-sheet-active" : "desk-sheet-idle",
        isLinked && "desk-sheet-linked",
        isDraggingThis && "border-foreground/35 shadow-[0_22px_50px_-14px_oklch(0_0_0/26%)] dark:shadow-[0_24px_56px_-12px_oklch(0_0_0/78%)]",
      )}
    >
      {children}
    </motion.section>
  );
}

function FoldedPane({ props, state, details, geometry }: PositionedPaneProps) {
  const { sheet, idx } = details;
  const { label, isDraggingThis } = geometry;
  const spineDotClass = getSpineDotClass(sheet.kind);
  return (
    <CollapsedBookmarkSpine
      sheet={sheet}
      idx={idx}
      label={label}
      spineDotClass={spineDotClass}
      sheetsCount={props.sheets.length}
      isDraggingThis={isDraggingThis}
      onPointerDown={(e) => state.startSpineDrag(e, sheet.id)}
      onClick={() => {
        if (state.didDragSpineRef.current) return;
        state.clearPeek();
        state.unfoldSheet(sheet.id);
        props.onFocusSheet(sheet.id);
      }}
      onPointerEnter={(e) => {
        if (e.pointerType !== "touch" && !state.draggingSheet) {
          state.schedulePeek(sheet.id, e.currentTarget.getBoundingClientRect(), e.clientY);
        }
      }}
      onPointerLeave={state.clearPeek}
    />
  );
}

function ExpandedPaneSpine({ props, state, details, geometry }: PositionedPaneProps) {
  const { sheet, idx, isFocused } = details;
  const { label, isDraggingThis, showOverflowSpine } = geometry;
  if (!showOverflowSpine) return null;
  const spineDotClass = getSpineDotClass(sheet.kind);
  return (
    <button
      type="button"
      draggable={false}
      data-spine-drag="true"
      onPointerDown={(e) => state.startSpineDrag(e, sheet.id)}
      onClick={() => {
        if (state.didDragSpineRef.current) return;
        state.clearPeek();
        props.onFocusSheet(sheet.id);
      }}
      onPointerEnter={(e) => {
        if (e.pointerType !== "touch" && !state.draggingSheet) {
          state.schedulePeek(sheet.id, e.currentTarget.getBoundingClientRect(), e.clientY);
        }
      }}
      onPointerLeave={state.clearPeek}
      aria-label={`Перейти или перетащить лист «${label}»`}
      className={cn(
        "group/spine touch-none flex w-[36px] shrink-0 flex-col items-center justify-between border-r border-border-subtle py-3 transition-colors select-none group-data-[tucked=true]/sheet:border-r-transparent",
        isDraggingThis
          ? "cursor-grabbing bg-surface-subtle text-foreground"
          : "cursor-grab active:cursor-grabbing",
        isFocused
          ? "bg-surface-subtle/55 text-foreground"
          : "bg-transparent text-muted-foreground hover:bg-surface-subtle/70 hover:text-foreground",
      )}
    >
      <div className="flex flex-col items-center gap-1">
        <span
          className={cn(
            "flex size-5 items-center justify-center rounded-md border font-mono text-[10px] font-semibold transition-colors",
            isFocused
              ? "border-border-strong bg-surface text-foreground shadow-[0_1px_2px_oklch(0_0_0/8%)]"
              : "border-transparent text-muted-foreground/70",
          )}
        >
          {idx + 1}
        </span>
        <GripVertical className="size-3 text-muted-foreground/45 opacity-0 transition-opacity duration-150 group-hover/spine:opacity-100" />
      </div>
      <span
        style={{ writingMode: "vertical-rl" }}
        className={cn(
          "rotate-180 truncate overflow-hidden max-w-full max-h-[260px] font-mono text-[11px] font-medium tracking-wide",
          isFocused ? sheetAccentClass(sheet) : "",
        )}
      >
        {label}
      </span>
      <span
        className={cn(
          "size-1.5 rounded-full transition-all",
          spineDotClass,
          isFocused ? "scale-110 opacity-100" : "opacity-40",
        )}
      />
    </button>
  );
}

function ExpandedPane({ props, state, details, geometry }: PositionedPaneProps) {
  const { sheet, sheetNav } = details;
  const { isResizingThis } = geometry;
  return (
    <>
      <ExpandedPaneSpine props={props} state={state} details={details} geometry={geometry} />
      {/* Native Single-Column Sheet Body + Scoped Inline Drawers + Symmetric 48px Footer */}
      <DeskNavContext.Provider value={sheetNav}>
        <div className="min-w-0 flex-1 h-full overflow-hidden flex flex-col group-data-[tucked=true]/sheet:invisible">
        <DeskPaneBody props={props} state={state} pane={details} />
        <DeskPaneActions props={props} state={state} pane={details} />
        </div>
      </DeskNavContext.Provider>

      {/* Interactive Right-Edge Drag Resize Handle (Desktop only; mobile uses full-width snap sheets) */}
      {state.trackWidth >= 768 && (
        <div
          role="separator"
          aria-orientation="vertical"
          data-resize-handle="true"
          title="Потяните для изменения ширины · Двойной клик — шире/уже"
          onPointerDown={(e) => state.startResize(e, sheet)}
          onDoubleClick={() => state.toggleWideSheet(sheet)}
          className="group/resize absolute inset-y-0 right-0 z-20 flex w-2.5 cursor-col-resize items-center justify-center"
        >
          <span
            className={cn(
              "h-10 w-[3px] rounded-full transition-all",
              isResizingThis
                ? "bg-foreground/70 h-16"
                : "bg-transparent group-hover/resize:bg-border-strong",
            )}
          />
        </div>
      )}
    </>
  );
}

export function renderDeskPane(
  props: SlidingDeskProps,
  state: SlidingDeskState,
  { sheet, idx }: Pick<DeskPaneProps, "sheet" | "idx">,
) {
  const isCollapsed = state.collapsedIds.has(sheet.id);
  const isFocused = sheet.id === state.focusedSheet?.id && !isCollapsed;
  const matchedDoc =
    sheet.kind === "doc" ? findKnowledgeDoc(props.docs, sheet.docQuery) : undefined;

  const sheetEntity =
    sheet.kind === "entity" || sheet.kind === "diff" || sheet.kind === "spec"
      ? props.entities.find((e) => e.code === sheet.code)
      : undefined;
  const details = { sheet, idx, isFocused, matchedDoc, sheetEntity, sheetNav: createSheetNavigator(props, sheet, sheetEntity) };
  const geometry = paneGeometry({ props, state, details });
  const positioned = { props, state, details, geometry };
  return (
    <DeskPaneFrame key={sheet.id} {...positioned}>
      {isCollapsed ? <FoldedPane {...positioned} /> : <ExpandedPane {...positioned} />}
    </DeskPaneFrame>
  );
}
