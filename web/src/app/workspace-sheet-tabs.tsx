import type * as React from "react";
import { AnimatePresence, motion } from "motion/react";
import { Layers, Pin, X } from "lucide-react";
import type { DeskOverlayMode } from "@/features/desk/desk-overlay-stage";
import {
  sheetAccentClass,
  sheetClusterKey,
  sheetShortLabel,
} from "@/features/desk/sliding-desk";
import { cn } from "@/lib/cn";
import { t as translate, useT } from "@/lib/i18n";
import { SPRING, TRANSITION } from "@/lib/motion";
import type { useDeskNavigation } from "./use-desk-navigation";
import type { useTabDragReorder } from "./use-tab-drag-reorder";

type SheetTabsProps = {
  navigation: Pick<
    ReturnType<typeof useDeskNavigation>,
    | "sheets"
    | "openStreamSheet"
    | "focusedSheetId"
    | "evictedMidSheets"
    | "restoreEvictedSheet"
    | "closeSheet"
    | "focusAndUnfold"
  >;
  tabRailRef: React.Ref<HTMLDivElement>;
  tabItemRefs: React.RefObject<Map<string, HTMLDivElement>>;
  tabButtonRefs: React.RefObject<Map<string, HTMLButtonElement>>;
  linkedSheetId?: string | null;
  setLinkedSheetId: React.Dispatch<React.SetStateAction<string | null>>;
  overlayActive?: boolean;
  setActiveOverlay: (overlay: DeskOverlayMode) => void;
  hasStreamOpen: boolean;
  pendingCount: number;
} & ReturnType<typeof useTabDragReorder>;

function getSheetDotClass(kind: string): string {
  if (kind === "diff") return "bg-l1-bar";
  if (kind === "spec" || kind === "doc") return "bg-l2-bar";
  if (kind === "c4") return "bg-c4-bar";
  if (kind === "stream") return "bg-muted-foreground/70";
  return "bg-info-fg";
}

export function WorkspaceSheetTabs(props: SheetTabsProps) {
  const {
    navigation: { sheets, openStreamSheet },
    tabRailRef,
    hasStreamOpen,
    overlayActive = false,
    setActiveOverlay,
    pendingCount,
  } = props;

  const t = useT();

  return (
    <div
      ref={tabRailRef}
      data-sheets-muted={overlayActive ? "true" : "false"}
      className={cn(
        "flex items-center gap-1 min-w-0 overflow-x-auto no-scrollbar transition-opacity duration-150",
        overlayActive && "opacity-60 hover:opacity-100",
      )}
    >
      {!hasStreamOpen && (
        <button
          type="button"
          onClick={() => {
            setActiveOverlay(null);
            openStreamSheet();
          }}
          title={t("nav.restoreStreamTooltip")}
          className="inline-flex h-7 shrink-0 items-center gap-1 rounded-xl border border-dashed border-border bg-surface-subtle/50 px-2 text-[11px] font-medium text-muted-foreground hover:border-border-strong hover:bg-surface hover:text-foreground active:scale-[0.97] transition-all cursor-pointer"
        >
          <Layers className="size-3" />
          <span>{t("nav.stream")}</span>
          {pendingCount > 0 && (
            <span className="font-mono text-[10px] text-warning-fg">
              {pendingCount}
            </span>
          )}
        </button>
      )}

      <div
        role="toolbar"
        aria-label={t("nav.openSheets")}
        className={cn(
          "inline-flex shrink-0 items-center gap-0.5 rounded-xl p-0.5 select-none transition-colors",
          overlayActive ? "bg-surface-subtle/45" : "bg-surface-subtle/75",
        )}
      >
        <AnimatePresence initial={false} mode="popLayout">
          {sheets.map((sheet, index) =>
            renderWorkspaceTab(props, sheet, index),
          )}
        </AnimatePresence>
      </div>
    </div>
  );
}

function WorkspaceTabPill({
  props,
  sheet,
  index,
  focused,
  linked,
  dragging,
  label,
}: {
  props: SheetTabsProps;
  sheet: SheetTabsProps["navigation"]["sheets"][number];
  index: number;
  focused: boolean;
  linked: boolean;
  dragging: boolean;
  label: string;
}) {
  return (
    <div className="relative inline-flex items-center">
      {focused && (
        <motion.span
          layoutId="desk-active-tab"
          transition={SPRING.indicator}
          className="pointer-events-none absolute inset-0 rounded-[9px] border border-border-strong/75 bg-surface dark:bg-surface-hover shadow-[0_1px_3px_oklch(0_0_0/9%),inset_0_1px_0_oklch(1_0_0/80%)] dark:shadow-[0_1px_4px_oklch(0_0_0/38%),inset_0_1px_0_oklch(1_0_0/12%)]"
        />
      )}
      <div
        className={cn(
          "relative z-10 inline-flex h-[24px] items-center gap-1 rounded-[9px] px-1.5 xl:px-2 font-mono text-[11px] transition-colors",
          dragging &&
            "bg-surface text-foreground shadow-[0_6px_16px_-4px_oklch(0_0_0/20%)] ring-1 ring-border-strong",
          focused
            ? "font-semibold text-foreground"
            : linked
              ? "text-foreground bg-surface/60"
              : "text-muted-foreground hover:text-foreground",
        )}
      >
        <WorkspaceTabTrigger
          props={props}
          sheet={sheet}
          index={index}
          focused={focused}
          label={label}
        />
        {props.navigation.sheets.length > 1 && (
          <WorkspaceTabClose
            focused={focused}
            onClose={() => props.navigation.closeSheet(sheet.id)}
          />
        )}
      </div>
    </div>
  );
}

// AnimatePresence keeps the keyed motion element as its direct child.
function renderWorkspaceTab(
  props: SheetTabsProps,
  s: SheetTabsProps["navigation"]["sheets"][number],
  idx: number,
) {
  const {
    navigation,
    linkedSheetId,
    overlayActive = false,
    draggingTab,
    tabItemRefs,
    handleTabPointerDown,
    setLinkedSheetId,
  } = props;
  const { sheets, focusedSheetId, evictedMidSheets, restoreEvictedSheet } =
    navigation;
  const isFocused = s.id === focusedSheetId;
  const isVisuallyFocused = isFocused && !overlayActive;
  const isLinked = linkedSheetId === s.id && !isVisuallyFocused;
  const isDragging = draggingTab?.id === s.id;
  const curCluster = sheetClusterKey(s);
  const prevCluster = idx > 0 ? sheetClusterKey(sheets[idx - 1]) : null;
  const coupledWithPrev = Boolean(
    curCluster && prevCluster && curCluster === prevCluster,
  );
  const needsDivider = idx > 0 && !coupledWithPrev;
  const compactLabel =
    coupledWithPrev && s.kind === "diff"
      ? translate("nav.diff")
      : coupledWithPrev && s.kind === "spec"
        ? translate("nav.plan")
        : sheetShortLabel(s);
  return (
    <motion.div
      key={s.id}
      data-sheet-tab={s.id}
      layout={!isDragging ? "position" : false}
      initial={{ opacity: 0, scale: 0.92 }}
      animate={{
        opacity: 1,
        scale: isDragging ? 1.04 : 1,
        x: isDragging ? draggingTab.dx : 0,
      }}
      exit={{ opacity: 0, scale: 0.9, transition: TRANSITION.exitMicro }}
      transition={
        isDragging
          ? TRANSITION.instant
          : { layout: SPRING.indicator, ...SPRING.indicator }
      }
      ref={(el) => {
        if (el) tabItemRefs.current.set(s.id, el);
        else tabItemRefs.current.delete(s.id);
      }}
      data-tab-id={s.id}
      data-active-tab={isVisuallyFocused ? "true" : "false"}
      onPointerDown={(e) => handleTabPointerDown(e, s.id)}
      onMouseEnter={() => {
        if (!draggingTab) setLinkedSheetId(s.id);
      }}
      onMouseLeave={() =>
        setLinkedSheetId((cur) => (cur === s.id ? null : cur))
      }
      style={isDragging ? { zIndex: 50 } : undefined}
      title={translate("nav.dragToReorder")}
      className={cn(
        "relative inline-flex items-center shrink-0 select-none",
        isDragging ? "cursor-grabbing" : "cursor-grab",
      )}
    >
      {needsDivider && (
        <span className="mx-0.5 h-3 w-px bg-border-subtle/90 shrink-0 pointer-events-none" />
      )}
      {coupledWithPrev && (
        <span
          aria-hidden="true"
          className="mx-0.5 h-[2px] w-1.5 rounded-full bg-border-strong/70 shrink-0 pointer-events-none"
        />
      )}
      <WorkspaceTabPill
        props={props}
        sheet={s}
        index={idx}
        focused={isVisuallyFocused}
        linked={isLinked}
        dragging={isDragging}
        label={compactLabel}
      />
      {idx === 0 && evictedMidSheets.length > 0 && (
        <RestoreWorkspaceTab
          sheets={evictedMidSheets}
          onRestore={restoreEvictedSheet}
        />
      )}
    </motion.div>
  );
}

function WorkspaceTabTrigger({
  props,
  sheet: s,
  index: idx,
  focused: isFocused,
  label: compactLabel,
}: {
  props: SheetTabsProps;
  sheet: SheetTabsProps["navigation"]["sheets"][number];
  index: number;
  focused: boolean;
  label: string;
}) {
  const { tabButtonRefs, pointerFocusedTabRef, setActiveOverlay, navigation } =
    props;
  const { sheets, focusAndUnfold } = navigation;
  const dotClass = getSheetDotClass(s.kind);

  return (
    <button
      ref={(el) => {
        if (el) tabButtonRefs.current.set(s.id, el);
        else tabButtonRefs.current.delete(s.id);
      }}
      type="button"
      aria-current={isFocused ? "true" : undefined}
      tabIndex={isFocused ? 0 : -1}
      onClick={() => {
        if (pointerFocusedTabRef.current === s.id) {
          pointerFocusedTabRef.current = null;
          return;
        }
        setActiveOverlay(null);
        focusAndUnfold(s.id);
      }}
      onKeyDown={(e) => {
        if (e.key === "Enter" || e.key === " ") {
          e.preventDefault();
          setActiveOverlay(null);
          focusAndUnfold(s.id);
        } else if (
          e.key === "ArrowLeft" ||
          e.key === "ArrowRight" ||
          e.key === "Home" ||
          e.key === "End"
        ) {
          e.preventDefault();
          const nextIdx =
            e.key === "ArrowLeft"
              ? (idx - 1 + sheets.length) % sheets.length
              : e.key === "ArrowRight"
                ? (idx + 1) % sheets.length
                : e.key === "Home"
                  ? 0
                  : sheets.length - 1;
          const nextSheet = sheets[nextIdx];
          if (nextSheet) {
            setActiveOverlay(null);
            focusAndUnfold(nextSheet.id);
            tabButtonRefs.current.get(nextSheet.id)?.focus();
          }
        }
      }}
      className="inline-flex items-center gap-1.5 rounded-md focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/60 cursor-[inherit]"
    >
      {idx === 0 && sheets.length >= 2 && (
        <Pin
          className="size-2.5 shrink-0 text-muted-foreground/75"
          aria-label={translate("nav.pinnedAnchor")}
        />
      )}
      <span
        className={cn(
          "size-1.5 rounded-full shrink-0 transition-transform",
          dotClass,
          isFocused ? "scale-110 opacity-100" : "opacity-45",
        )}
      />
      <span
        title={compactLabel}
        className={cn(
          "max-w-[118px] xl:max-w-[165px] truncate",
          isFocused ? "text-foreground" : sheetAccentClass(s),
        )}
      >
        {compactLabel}
      </span>
    </button>
  );
}

function WorkspaceTabClose({
  focused,
  onClose,
}: {
  focused: boolean;
  onClose: () => void;
}) {
  return (
    <button
      type="button"
      data-tab-close="true"
      onPointerDown={(e) => e.stopPropagation()}
      onClick={(e) => {
        e.stopPropagation();
        onClose();
      }}
      className={cn(
        "ml-0.5 rounded p-0.5 cursor-pointer transition-opacity hover:bg-surface-hover",
        focused
          ? "opacity-55 hover:opacity-100"
          : "opacity-35 hover:opacity-90",
      )}
      aria-label={translate("nav.closeSheet")}
    >
      <X className="size-2.5" />
    </button>
  );
}

function RestoreWorkspaceTab({
  sheets,
  onRestore,
}: {
  sheets: SheetTabsProps["navigation"]["evictedMidSheets"];
  onRestore: () => void;
}) {
  return (
    <button
      type="button"
      data-restore-evicted="true"
      onPointerDown={(e) => e.stopPropagation()}
      onClick={(e) => {
        e.stopPropagation();
        onRestore();
      }}
      title={translate("nav.restoreEvictedTooltip", {
        label: sheetShortLabel(sheets[sheets.length - 1]),
      })}
      className="ml-1 inline-flex h-[22px] items-center rounded-md border border-dashed border-border-strong/75 bg-surface/80 px-1.5 font-mono text-[10px] font-medium text-muted-foreground hover:border-foreground/40 hover:text-foreground transition-colors cursor-pointer"
    >
      ⋯ +{sheets.length}
    </button>
  );
}
