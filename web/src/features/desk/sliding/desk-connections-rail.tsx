import { BookOpen, ChevronDown, ChevronRight, ChevronUp, Link2, Network } from "lucide-react";
import { motion } from "motion/react";
import * as React from "react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/cn";
import { plural, t, useLocale, useT } from "@/lib/i18n";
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
import { type ConnectionCardItem, DeskConnectionCard } from "./desk-connection-card";
import type { SlidingDeskProps } from "./desk-props";
import type { SlidingDeskState } from "./use-sliding-desk";

export { isAdrCard, resolveRailAnchorKey } from "./connections-rail-model";
export { DeskAdrStack } from "./desk-adr-stack";

export const ARCH_GROUP_COLLAPSED_LIMIT = 4;
const ESTIMATED_GROUP_TOGGLE_HEIGHT = 36;

export type RailDisplayRow =
  | VirtualRow
  | {
      kind: "group-toggle";
      id: string;
      group: ConnectionCardItem["group"];
      hiddenCount: number;
      expanded: boolean;
      estHeight: number;
    };

export function collapseRailConnectionRows(
  rows: VirtualRow[],
  expandedGroups: Readonly<Partial<Record<ConnectionCardItem["group"], boolean>>>,
): RailDisplayRow[] {
  const out: RailDisplayRow[] = [];
  let i = 0;
  while (i < rows.length) {
    const row = rows[i];
    if (row.kind === "card" && !row.archived && row.card.group === "architecture") {
      const start = i;
      while (
        i < rows.length &&
        rows[i].kind === "card" &&
        !(rows[i] as Extract<VirtualRow, { kind: "card" }>).archived &&
        (rows[i] as Extract<VirtualRow, { kind: "card" }>).card.group === "architecture"
      ) {
        i++;
      }
      const groupRows = rows.slice(start, i);
      if (groupRows.length > ARCH_GROUP_COLLAPSED_LIMIT) {
        const expanded = Boolean(expandedGroups.architecture);
        const visibleRows = expanded
          ? groupRows
          : groupRows.slice(0, ARCH_GROUP_COLLAPSED_LIMIT);
        out.push(...visibleRows);
        out.push({
          kind: "group-toggle",
          id: "group-toggle:architecture",
          group: "architecture",
          hiddenCount: groupRows.length - ARCH_GROUP_COLLAPSED_LIMIT,
          expanded,
          estHeight: ESTIMATED_GROUP_TOGGLE_HEIGHT,
        });
      } else {
        out.push(...groupRows);
      }
      continue;
    }
    out.push(row);
    i++;
  }
  return out;
}

function formatExpandGroupLabel(locale: string, hiddenCount: number): string {
  return locale === "ru"
    ? `Показать ещё ${hiddenCount}`
    : `Show ${hiddenCount} more`;
}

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
    <div className="shrink-0 flex items-center justify-between gap-2 px-1.5 pb-1.5">
      <div className="flex items-center gap-1.5 min-w-0 text-[11.5px] font-medium tracking-[-0.01em] text-foreground-secondary">
        <Link2 className="size-3 shrink-0 text-muted-foreground/80" />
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
        <span className="rounded-full border border-border-subtle bg-surface-subtle/70 px-1.5 py-0.5 font-mono text-[10px] font-medium text-muted-foreground tabular-nums">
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
      <p className="text-[12px] font-medium text-foreground">
        {t("rail.noConnectionsTitle")}
      </p>
      <p className="text-[11px] leading-relaxed text-foreground-secondary/85">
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
  onToggleGroup,
}: {
  row: RailDisplayRow;
  props: SlidingDeskProps;
  state: SlidingDeskState;
  showAllAdrs: boolean;
  onToggleAllAdrs: () => void;
  onToggleGroup: (group: ConnectionCardItem["group"]) => void;
}) {
  const [locale] = useLocale();
  const tr = useT();

  if (row.kind === "header") {
    return (
      <div className="px-1.5 text-[10px] font-semibold uppercase tracking-[0.07em] text-muted-foreground/90">
        {row.label}
      </div>
    );
  }
  if (row.kind === "group-toggle") {
    const label = row.expanded
      ? tr("common.collapse")
      : formatExpandGroupLabel(locale, row.hiddenCount);
    return (
      <button
        type="button"
        data-connections-expand-group="true"
        data-connections-group={row.group}
        aria-expanded={row.expanded}
        onClick={() => onToggleGroup(row.group)}
        className="flex w-full items-center justify-between rounded-xl border border-border-subtle/90 bg-surface-subtle/50 px-3 py-1.5 text-[11px] font-medium text-foreground-secondary hover:border-border-strong hover:bg-surface hover:text-foreground transition-colors cursor-pointer"
      >
        <span className="truncate">{label}</span>
        {row.expanded ? (
          <ChevronUp className="size-3.5 shrink-0 text-muted-foreground" />
        ) : (
          <ChevronDown className="size-3.5 shrink-0 text-muted-foreground" />
        )}
      </button>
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
        className="flex w-full items-center justify-between rounded-xl border border-border-subtle/90 bg-surface-subtle/50 px-3 py-1.5 text-[11px] font-medium text-foreground-secondary hover:border-border-strong hover:bg-surface hover:text-foreground transition-colors cursor-pointer"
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
  onToggleGroup,
}: {
  scrollRef: React.RefObject<HTMLDivElement | null>;
  setViewport: React.Dispatch<React.SetStateAction<RailViewport>>;
  rows: RailDisplayRow[];
  visible: ReturnType<typeof visibleConnectionRows>;
  measureRowRef: (rowId: string) => (el: HTMLDivElement | null) => void;
  props: SlidingDeskProps;
  state: SlidingDeskState;
  showAllAdrs: boolean;
  onToggleAllAdrs: () => void;
  onToggleGroup: (group: ConnectionCardItem["group"]) => void;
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
              className={row.kind === "header" ? "pb-1.5 pt-2.5 first:pt-0.5" : "pb-2"}
            >
              <ConnectionRailRow
                row={row}
                props={props}
                state={state}
                showAllAdrs={showAllAdrs}
                onToggleAllAdrs={onToggleAllAdrs}
                onToggleGroup={onToggleGroup}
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

function toMeasurableVirtualRows(rows: RailDisplayRow[]): VirtualRow[] {
  return rows.map((row) =>
    row.kind === "group-toggle"
      ? {
          kind: "archive-toggle",
          id: row.id,
          count: row.hiddenCount,
          estHeight: row.estHeight,
        }
      : row,
  );
}

function useConnectionsRailRows(
  ghostContext: GhostContext,
  showArchivedConnections: boolean,
  showAllAdrs: boolean,
  expandedGroups: Readonly<Partial<Record<ConnectionCardItem["group"], boolean>>>,
  heightsRef: React.RefObject<Map<string, number>>,
  viewport: RailViewport,
) {
  const tr = useT();
  const rows = React.useMemo(() => {
    const baseRows = buildConnectionRows(
      ghostContext.allItems,
      ghostContext.archived,
      showArchivedConnections,
      showAllAdrs,
    );
    return collapseRailConnectionRows(baseRows, expandedGroups);
  }, [
    ghostContext.allItems,
    ghostContext.archived,
    showArchivedConnections,
    showAllAdrs,
    expandedGroups,
    tr,
  ]);

  const { scrollTop, height } = viewport;
  const visible = React.useMemo(
    () =>
      visibleConnectionRows(toMeasurableVirtualRows(rows), heightsRef.current, {
        scrollTop,
        height,
      }),
    [rows, heightsRef, scrollTop, height],
  );
  return { rows, visible };
}

export function DeskConnectionsRail({ props, state }: { props: SlidingDeskProps; state: SlidingDeskState }) {
  const { ghostContext, showArchivedConnections, flowSyncRef } = state;
  const scrollRef = React.useRef<HTMLDivElement | null>(null);
  const heightsRef = React.useRef<Map<string, number>>(new Map());
  const [showAllAdrs, setShowAllAdrs] = React.useState(false);
  const [expandedGroups, setExpandedGroups] = React.useState<
    Partial<Record<ConnectionCardItem["group"], boolean>>
  >({});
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
    setExpandedGroups({});
    clearSavedSheetScroll(`rail:${anchorKey}`);
    if (scrollRef.current) scrollRef.current.scrollTop = 0;
    setViewport((prev) => (prev.scrollTop === 0 ? prev : { ...prev, scrollTop: 0 }));
  }, [anchorKey]);

  useRailViewportHeight(scrollRef, setViewport, state.showGhostColumn && !state.overlayOpen);

  const handleToggleAllAdrs = React.useCallback(() => {
    heightsRef.current.delete("adr-stack");
    setShowAllAdrs((prev) => !prev);
  }, []);

  const handleToggleGroup = React.useCallback(
    (group: ConnectionCardItem["group"]) => {
      heightsRef.current.delete(`group-toggle:${group}`);
      setExpandedGroups((prev) => ({ ...prev, [group]: !prev[group] }));
    },
    [],
  );

  const { rows, visible } = useConnectionsRailRows(
    ghostContext,
    showArchivedConnections,
    showAllAdrs,
    expandedGroups,
    heightsRef,
    viewport,
  );
  const { startIdx, endIdx } = visible;

  React.useLayoutEffect(() => {
    flowSyncRef.current?.(60);
  }, [startIdx, endIdx, rows.length, showAllAdrs, expandedGroups, flowSyncRef]);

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
        onToggleGroup={handleToggleGroup}
      />
    </motion.aside>
  );
}
