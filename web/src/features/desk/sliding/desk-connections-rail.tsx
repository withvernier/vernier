import { BookOpen, ChevronDown, ChevronRight, Link2, Network } from "lucide-react";
import { motion } from "motion/react";
import * as React from "react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/cn";
import { plural, t, useT } from "@/lib/i18n";
import { SPRING } from "@/lib/motion";
import { useScrollFadeCallback } from "@/lib/use-scroll-fade";
import { clearSavedSheetScroll, usePreserveSheetScroll } from "@/lib/use-sheet-scroll";
import {
  buildConnectionRows,
  type GhostContext,
  type RailViewport,
  resolveRailAnchorKey,
  type VirtualRow,
  visibleConnectionRows,
} from "./connections-rail-model";
import { DeskAdrStack } from "./desk-adr-stack";
import { DeskConnectionCard } from "./desk-connection-card";
import type { SlidingDeskProps } from "./desk-props";
import type { SlidingDeskState } from "./use-sliding-desk";

export { isAdrCard, resolveRailAnchorKey } from "./connections-rail-model";
export { DeskAdrStack } from "./desk-adr-stack";

function ConnectionsRailHeader({
  heading,
  count,
  onOpenGraph,
}: {
  heading: string;
  count: number;
  onOpenGraph: SlidingDeskProps["onOpenGraph"];
}) {
  return (
    <div className="shrink-0 flex items-center justify-between gap-2 px-1 pb-1">
      <div className="flex items-center gap-1.5 min-w-0 text-[11px] font-medium tracking-[-0.01em] text-muted-foreground">
        <Link2 className="size-3 shrink-0 opacity-70" />
        <span className="truncate">{heading}</span>
      </div>
      <div className="flex items-center gap-1 shrink-0">
        {onOpenGraph && (
          <button
            type="button"
            onClick={onOpenGraph}
            title={t("rail.openGraphTooltip")}
            className="inline-flex h-5 items-center gap-1 rounded-md border border-border/75 bg-surface/80 px-1.5 text-[10px] font-medium text-muted-foreground hover:border-border-strong hover:bg-surface hover:text-foreground transition-colors cursor-pointer"
          >
            <Network className="size-2.5" />
            <span>{t("nav.graph")}</span>
          </button>
        )}
        <span className="rounded-full border border-border/70 bg-surface/75 px-1.5 py-0.5 font-mono text-[10px] font-medium text-muted-foreground tabular-nums">
          {count}
        </span>
      </div>
    </div>
  );
}

function NoConnections({
  anchorSheetId,
  onOpenZones,
}: {
  anchorSheetId: GhostContext["anchorSheetId"];
  onOpenZones: SlidingDeskProps["onOpenZones"];
}) {
  return (
    <div className="rounded-2xl border border-dashed border-border/80 bg-surface/65 p-4 text-center space-y-2.5">
      <p className="text-[12px] font-medium text-foreground/85">
        {t("rail.noConnectionsTitle")}
      </p>
      <p className="text-[11px] leading-relaxed text-muted-foreground">
        {t("rail.noConnectionsHint")}
      </p>
      <Button
        variant="outline"
        size="xs"
        onClick={() => onOpenZones(anchorSheetId ?? undefined)}
      >
        <BookOpen className="size-3" />
        {t("rail.openKnowledge")}
      </Button>
    </div>
  );
}

function ConnectionRailRow({
  row,
  props,
  state,
  showAllAdrs,
  onToggleAllAdrs,
}: {
  row: VirtualRow;
  props: SlidingDeskProps;
  state: SlidingDeskState;
  showAllAdrs: boolean;
  onToggleAllAdrs: () => void;
}) {
  if (row.kind === "header") {
    return (
      <div className="px-1.5 text-[10.5px] font-semibold uppercase tracking-[0.06em] text-muted-foreground/85">
        {row.label}
      </div>
    );
  }
  if (row.kind === "adr-stack") {
    return (
      <DeskAdrStack
        cards={row.cards}
        expanded={showAllAdrs}
        onToggleExpanded={onToggleAllAdrs}
        onHoverLinkSheet={props.onHoverLinkSheet}
      />
    );
  }
  if (row.kind === "archive-toggle") {
    return (
      <button
        type="button"
        data-horizon-archive="true"
        onClick={() => state.setShowArchivedConnections((v) => !v)}
        className="flex w-full items-center justify-between rounded-xl border border-border/65 bg-surface-subtle/60 px-3 py-1.5 text-[11px] font-medium text-muted-foreground hover:border-border-strong hover:bg-surface hover:text-foreground transition-colors cursor-pointer"
      >
        <span className="truncate">
          {plural(row.count, {
            one: t("rail.archiveClosedCountOne"),
            few: t("rail.archiveClosedCountFew"),
            many: t("rail.archiveClosedCountMany"),
            other: t("rail.archiveClosedCountMany"),
          })}
        </span>
        {state.showArchivedConnections ? (
          <ChevronDown className="size-3.5 shrink-0" />
        ) : (
          <ChevronRight className="size-3.5 shrink-0" />
        )}
      </button>
    );
  }
  return (
    <DeskConnectionCard
      card={row.card}
      isArchivedRow={row.archived}
      onHoverLinkSheet={props.onHoverLinkSheet}
    />
  );
}

function ConnectionsScroll({
  scrollRef,
  setViewport,
  rows,
  visible,
  measureRowRef,
  props,
  state,
  showAllAdrs,
  onToggleAllAdrs,
}: {
  scrollRef: React.RefObject<HTMLDivElement | null>;
  setViewport: React.Dispatch<React.SetStateAction<RailViewport>>;
  rows: VirtualRow[];
  visible: ReturnType<typeof visibleConnectionRows>;
  measureRowRef: (rowId: string) => (el: HTMLDivElement | null) => void;
  props: SlidingDeskProps;
  state: SlidingDeskState;
  showAllAdrs: boolean;
  onToggleAllAdrs: () => void;
}) {
  const { startIdx, endIdx, topSpacer, bottomSpacer } = visible;
  const fadeRef = useScrollFadeCallback<HTMLDivElement>("y", { fadeSize: 28 }, scrollRef);
  return (
    <div
      ref={fadeRef}
      data-ghost-scroll="true"
      onScroll={(e) => {
        const nextTop = e.currentTarget.scrollTop;
        setViewport((prev) =>
          Math.abs(prev.scrollTop - nextTop) >= 12
            ? { ...prev, scrollTop: nextTop }
            : prev,
        );
      }}
      className="min-h-0 flex-1 overflow-y-auto no-scrollbar pb-6"
    >
      {rows.length === 0 ? (
        <NoConnections
          anchorSheetId={state.ghostContext.anchorSheetId}
          onOpenZones={props.onOpenZones}
        />
      ) : (
        <div>
          {topSpacer > 0 && (
            <div aria-hidden="true" style={{ height: `${topSpacer}px` }} />
          )}
          {rows.slice(startIdx, endIdx + 1).map((row) => (
            <div
              key={row.id}
              ref={measureRowRef(row.id)}
              className={row.kind === "header" ? "pb-1.5 pt-1" : "pb-2"}
            >
              <ConnectionRailRow
                row={row}
                props={props}
                state={state}
                showAllAdrs={showAllAdrs}
                onToggleAllAdrs={onToggleAllAdrs}
              />
            </div>
          ))}
          {bottomSpacer > 0 && (
            <div aria-hidden="true" style={{ height: `${bottomSpacer}px` }} />
          )}
        </div>
      )}
    </div>
  );
}

function useRailViewportHeight(
  scrollRef: React.RefObject<HTMLDivElement | null>,
  setViewport: React.Dispatch<React.SetStateAction<RailViewport>>,
  active: boolean,
) {
  React.useEffect(() => {
    const el = scrollRef.current;
    if (!active || !el) return;
    const updateHeight = () => {
      const h = el.clientHeight;
      if (h > 0) {
        setViewport((prev) =>
          Math.abs(prev.height - h) > 2 ? { ...prev, height: h } : prev,
        );
      }
    };
    updateHeight();
    if (typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(updateHeight);
    ro.observe(el);
    return () => ro.disconnect();
  }, [scrollRef, setViewport, active]);
}

export function DeskConnectionsRail({ props, state }: { props: SlidingDeskProps; state: SlidingDeskState }) {
  const tr = useT();
  const { ghostContext, showArchivedConnections, flowSyncRef } = state;
  const scrollRef = React.useRef<HTMLDivElement | null>(null);
  const heightsRef = React.useRef<Map<string, number>>(new Map());
  const [showAllAdrs, setShowAllAdrs] = React.useState(false);
  const [viewport, setViewport] = React.useState<RailViewport>({ scrollTop: 0, height: 760 });
  const anchorKey = resolveRailAnchorKey(ghostContext);
  const prevAnchorRef = React.useRef(anchorKey);

  const handleRestoreScroll = React.useCallback((top: number) => {
    setViewport((prev) => (prev.scrollTop === top ? prev : { ...prev, scrollTop: top }));
  }, []);
  usePreserveSheetScroll(`rail:${anchorKey}`, scrollRef, {
    disabled: !state.showGhostColumn || state.overlayOpen,
    onRestore: handleRestoreScroll,
  });

  React.useEffect(() => {
    if (prevAnchorRef.current === anchorKey) return;
    prevAnchorRef.current = anchorKey;
    heightsRef.current.clear();
    setShowAllAdrs(false);
    clearSavedSheetScroll(`rail:${anchorKey}`);
    if (scrollRef.current) scrollRef.current.scrollTop = 0;
    setViewport((prev) => (prev.scrollTop === 0 ? prev : { ...prev, scrollTop: 0 }));
  }, [anchorKey]);

  useRailViewportHeight(scrollRef, setViewport, state.showGhostColumn && !state.overlayOpen);

  const handleToggleAllAdrs = React.useCallback(() => {
    heightsRef.current.delete("adr-stack");
    setShowAllAdrs((prev) => !prev);
  }, []);

  const rows = React.useMemo(
    () =>
      buildConnectionRows(
        ghostContext.allItems,
        ghostContext.archived,
        showArchivedConnections,
        showAllAdrs,
      ),
    [
      ghostContext.allItems,
      ghostContext.archived,
      showArchivedConnections,
      showAllAdrs,
      tr,
    ],
  );
  const { scrollTop, height } = viewport;
  const visible = React.useMemo(
    () =>
      visibleConnectionRows(rows, heightsRef.current, { scrollTop, height }),
    [rows, scrollTop, height],
  );
  const { startIdx, endIdx } = visible;

  React.useLayoutEffect(() => {
    flowSyncRef.current?.(60);
  }, [startIdx, endIdx, rows.length, showAllAdrs, flowSyncRef]);

  const measureRowRef = React.useCallback(
    (rowId: string) => (el: HTMLDivElement | null) => {
      const h = el?.getBoundingClientRect().height ?? 0;
      if (h > 4) heightsRef.current.set(rowId, h);
    },
    [],
  );

  if (!state.showGhostColumn || state.overlayOpen) return null;

  return (
    <motion.aside
      ref={state.ghostColRef}
      key="ghost-col-rail"
      data-ghost-column="true"
      initial={{ opacity: 0, x: 10 }}
      animate={{ opacity: 1, x: 0 }}
      transition={SPRING.sheet}
      onUpdate={() => flowSyncRef.current?.(60)}
      onAnimationComplete={() => flowSyncRef.current?.(140)}
      style={{ zIndex: 10 + props.sheets.length }}
      className={cn(
        "relative flex h-full min-h-0 shrink-0 flex-col gap-1.5 pt-2 overflow-hidden",
        state.trackWidth < 860
          ? "ml-0 w-[min(340px,calc(100vw-24px))] pr-0 snap-start scroll-ml-3"
          : "ml-5 w-[276px] pr-2",
      )}
    >
      <ConnectionsRailHeader
        heading={ghostContext.heading}
        count={ghostContext.allItems.length}
        onOpenGraph={props.onOpenGraph}
      />
      <ConnectionsScroll
        scrollRef={scrollRef}
        setViewport={setViewport}
        rows={rows}
        visible={visible}
        measureRowRef={measureRowRef}
        props={props}
        state={state}
        showAllAdrs={showAllAdrs}
        onToggleAllAdrs={handleToggleAllAdrs}
      />
    </motion.aside>
  );
}
