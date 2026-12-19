import { BookOpen, ChevronDown, ChevronRight, Link2, Network } from "lucide-react";
import { motion } from "motion/react";
import * as React from "react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/cn";
import { t, useT } from "@/lib/i18n";
import { SPRING } from "@/lib/motion";
import { parsePriorityPrefix } from "@/lib/stream-items";
import { useScrollFadeCallback } from "@/lib/use-scroll-fade";
import { clearSavedSheetScroll, usePreserveSheetScroll } from "@/lib/use-sheet-scroll";
import { type ConnectionCardItem, DeskConnectionCard, stripInlineMarkdownTicks } from "./desk-connection-card";
import type { SlidingDeskProps } from "./desk-props";
import type { SlidingDeskState } from "./use-sliding-desk";

const GROUP_LABELS: Record<
  "conflict" | "artifact" | "architecture" | "work",
  string
> = {
  get conflict() { return t("rail.groupConflict"); },
  get artifact() { return t("rail.groupArtifact"); },
  get architecture() { return t("rail.groupArchitecture"); },
  get work() { return t("rail.groupWork"); },
};

const ADR_COLLAPSED_LIMIT = 4;
const ESTIMATED_HEADER_HEIGHT = 28;
const ESTIMATED_CARD_HEIGHT = 92;
const ESTIMATED_ADR_ROW_HEIGHT = 32;
const ESTIMATED_ADR_TOGGLE_HEIGHT = 32;
const ESTIMATED_ARCHIVE_TOGGLE_HEIGHT = 44;
const VIRTUAL_OVERSCAN = 5;

type VirtualRow =
  | { kind: "header"; id: string; label: string; estHeight: number }
  | {
      kind: "card";
      id: string;
      card: ConnectionCardItem;
      archived: boolean;
      estHeight: number;
    }
  | {
      kind: "adr-stack";
      id: string;
      cards: ConnectionCardItem[];
      estHeight: number;
    }
  | { kind: "archive-toggle"; id: string; count: number; estHeight: number };

type GhostContext = SlidingDeskState["ghostContext"];
type RailViewport = { scrollTop: number; height: number };

export function isAdrCard(card: ConnectionCardItem): boolean {
  return card.nodeKind === "adr" || card.badge.toUpperCase().startsWith("ADR-");
}

function formatAdrTitle(card: ConnectionCardItem): string {
  const { cleanTitle } = parsePriorityPrefix(card.title);
  const title = stripInlineMarkdownTicks(cleanTitle);
  if (
    title.toLowerCase() === card.badge.trim().toLowerCase() &&
    card.subtitle
  ) {
    return stripInlineMarkdownTicks(card.subtitle);
  }
  return title;
}

function buildConnectionRows(
  allItems: GhostContext["allItems"],
  archived: GhostContext["archived"],
  showArchivedConnections: boolean,
  showAllAdrs: boolean,
): VirtualRow[] {
  const conflicts = allItems.filter((c) => c.group === "conflict");
  const archMain = allItems.filter(
    (c) => c.group === "architecture" && !isAdrCard(c),
  );
  const archAdrs = allItems.filter(
    (c) => c.group === "architecture" && isAdrCard(c),
  );
  const artifacts = allItems.filter((c) => c.group === "artifact");
  const work = allItems.filter((c) => c.group === "work");
  const sectionCount = [conflicts, archMain, archAdrs, artifacts, work].filter(
    (l) => l.length > 0,
  ).length;

  const out: VirtualRow[] = [];
  const pushSection = (
    group: keyof typeof GROUP_LABELS,
    cards: ConnectionCardItem[],
  ) => {
    if (cards.length === 0) return;
    if (sectionCount >= 2) {
      out.push({
        kind: "header",
        id: `hdr:${group}`,
        label: GROUP_LABELS[group],
        estHeight: ESTIMATED_HEADER_HEIGHT,
      });
    }
    for (const card of cards) {
      out.push({
        kind: "card",
        id: card.id,
        card,
        archived: false,
        estHeight: ESTIMATED_CARD_HEIGHT,
      });
    }
  };

  pushSection("conflict", conflicts);
  pushSection("architecture", archMain);
  if (archAdrs.length > 0) {
    out.push({
      kind: "header",
      id: "hdr:adr",
      label: t("rail.adrDecisions", { count: archAdrs.length }),
      estHeight: ESTIMATED_HEADER_HEIGHT,
    });
    const visibleCount = showAllAdrs
      ? archAdrs.length
      : Math.min(archAdrs.length, ADR_COLLAPSED_LIMIT);
    const extraH =
      archAdrs.length > ADR_COLLAPSED_LIMIT ? ESTIMATED_ADR_TOGGLE_HEIGHT : 0;
    out.push({
      kind: "adr-stack",
      id: "adr-stack",
      cards: archAdrs,
      estHeight: visibleCount * ESTIMATED_ADR_ROW_HEIGHT + extraH,
    });
  }
  pushSection("artifact", artifacts);
  pushSection("work", work);

  if (archived.count > 0) {
    out.push({
      kind: "archive-toggle",
      id: "archive-toggle",
      count: archived.count,
      estHeight: ESTIMATED_ARCHIVE_TOGGLE_HEIGHT,
    });
    if (showArchivedConnections) {
      for (const card of archived.items) {
        out.push({
          kind: "card",
          id: `arch:${card.id}`,
          card,
          archived: true,
          estHeight: ESTIMATED_CARD_HEIGHT,
        });
      }
    }
  }
  return out;
}

function visibleConnectionRows(
  rows: VirtualRow[],
  heights: Map<string, number>,
  { scrollTop, height }: RailViewport,
) {
  const total = rows.length;
  if (total === 0) {
    return { startIdx: 0, endIdx: -1, topSpacer: 0, bottomSpacer: 0 };
  }
  const offsets = new Array<number>(total + 1);
  offsets[0] = 0;
  for (let i = 0; i < total; i++) {
    const h = heights.get(rows[i].id) ?? rows[i].estHeight;
    offsets[i + 1] = offsets[i] + h;
  }

  const viewTop = scrollTop;
  const viewBottom = viewTop + Math.max(height, 400);

  // Binary search first row overlapping viewTop
  let lo = 0;
  let hi = total - 1;
  while (lo < hi) {
    const mid = (lo + hi) >> 1;
    if (offsets[mid + 1] < viewTop) lo = mid + 1;
    else hi = mid;
  }
  const firstVisible = lo;

  let lastVisible = firstVisible;
  while (lastVisible < total - 1 && offsets[lastVisible + 1] < viewBottom) {
    lastVisible++;
  }

  const s = Math.max(0, firstVisible - VIRTUAL_OVERSCAN);
  const e = Math.min(total - 1, lastVisible + VIRTUAL_OVERSCAN);
  const totalHeight = offsets[total];

  return {
    startIdx: s,
    endIdx: e,
    topSpacer: offsets[s],
    bottomSpacer: Math.max(0, totalHeight - offsets[e + 1]),
  };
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

export function DeskAdrStack({
  cards,
  expanded,
  onToggleExpanded,
  onHoverLinkSheet,
}: {
  cards: ConnectionCardItem[];
  expanded: boolean;
  onToggleExpanded: () => void;
  onHoverLinkSheet: SlidingDeskProps["onHoverLinkSheet"];
}) {
  const hiddenCount = Math.max(0, cards.length - ADR_COLLAPSED_LIMIT);
  const visibleCards = expanded ? cards : cards.slice(0, ADR_COLLAPSED_LIMIT);

  return (
    <div
      data-adr-stack="true"
      className="overflow-hidden rounded-xl border border-border/80 bg-surface/94 divide-y divide-border-subtle"
    >
      {visibleCards.map((card) => (
        <button
          key={card.id}
          type="button"
          data-adr-row={card.badge}
          data-flow-ghost-id={card.id}
          data-flow-ghost-tone={card.tone}
          data-flow-ghost-target={card.targetId ?? card.id}
          onMouseEnter={() => onHoverLinkSheet(card.targetId ?? card.id)}
          onMouseLeave={() => onHoverLinkSheet(null)}
          onClick={card.onOpen}
          className="group flex w-full items-baseline gap-2 px-2.5 py-1.5 text-left transition-colors hover:bg-surface-subtle/80 cursor-pointer"
        >
          <span className="shrink-0 font-mono text-[10.5px] font-semibold tracking-tight text-l2-fg">
            {card.badge}
          </span>
          <span className="min-w-0 flex-1 truncate text-[11.5px] text-foreground-secondary group-hover:text-foreground">
            {formatAdrTitle(card)}
          </span>
          {card.inTrailIndex !== undefined && (
            <span className="shrink-0 rounded border border-border-subtle bg-surface-subtle px-1 py-0 font-mono text-[9.5px] text-muted-foreground">
              #{card.inTrailIndex + 1}
            </span>
          )}
        </button>
      ))}
      {hiddenCount > 0 && (
        <button
          type="button"
          data-adr-toggle="true"
          onClick={onToggleExpanded}
          className="flex w-full items-center justify-between bg-surface-subtle/60 px-2.5 py-1.5 text-left text-[11px] font-medium text-muted-foreground transition-colors hover:bg-surface-subtle hover:text-foreground cursor-pointer"
        >
          <span>
            {expanded ? t("sheet.gitImpactCollapseAdr") : t("rail.showMoreAdr", { count: hiddenCount })}
          </span>
        </button>
      )}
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
        <span className="truncate">{t("rail.archiveClosedCount", { count: row.count })}</span>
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

export function resolveRailAnchorKey(
  ghostContext: Pick<GhostContext, "anchorSheetId" | "anchorNode">,
): string {
  return ghostContext.anchorSheetId ?? ghostContext.anchorNode?.id ?? "desk-entry";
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

  // Reset virtual scroll position only when switching anchor sheets, not on lens or live updates.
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

  // Keep SVG flow wires synchronized whenever virtualized window shifts.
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
          : "ml-7 w-[286px] pr-3",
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
