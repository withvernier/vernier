import {
  Maximize2,
  Minus,
  Network,
  Plus,
  ShieldAlert,
  ShieldCheck,
  X,
} from "lucide-react";
import { OverlayHeader } from "@/components/ui/overlay-shell";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import type { GraphLens } from "@/lib/reality-graph";

export type GraphViewMode = "horizon" | "waves" | "layers" | "http";

export interface AdrCoverageGapItem {
  id: string;
  kind: "orphan_c4" | "c4_unmediated" | "work_unmediated";
  nodeId: string;
  nodeLabel: string;
  targetNodeId?: string;
  targetLabel?: string;
  edgeId?: string;
}

export interface AdrCoverageSummary {
  c4Total: number;
  c4Governed: number;
  c4ProposedOnly: number;
  c4Covered: number;
  orphanC4Ids: string[];
  proposedOnlyC4Ids: string[];
  specsTotal: number;
  specsGoverned: number;
  c4LinksTotal: number;
  c4LinksMediated: number;
  unmediatedEdges: number;
  unmediatedEdgeIds: string[];
  gapNodeIds: string[];
  gaps: AdrCoverageGapItem[];
  gapsCount: number;
}

function buildAdrCoverageTooltip(
  coverage: AdrCoverageSummary,
  t: ReturnType<typeof useT>,
): string {
  const lines: string[] = [];
  if (coverage.c4Total > 0) {
    lines.push(t("graph.adrCoverageTooltipC4", { governed: coverage.c4Governed, total: coverage.c4Total }));
  }
  if (coverage.c4ProposedOnly > 0) {
    lines.push(t("graph.adrCoverageTooltipProposed", { count: coverage.c4ProposedOnly }));
  }
  if (coverage.specsTotal > 0) {
    lines.push(t("graph.adrCoverageTooltipSpecs", { governed: coverage.specsGoverned, total: coverage.specsTotal }));
  }
  if (coverage.c4LinksTotal > 0) {
    lines.push(t("graph.adrCoverageTooltipLinks", { mediated: coverage.c4LinksMediated, total: coverage.c4LinksTotal }));
  }
  const orphans = coverage.gaps.filter((g) => g.kind === "orphan_c4").map((g) => g.nodeLabel);
  if (orphans.length > 0) {
    lines.push(t("graph.adrCoverageTooltipOrphans", { items: orphans.join(", ") }));
  }
  const bypasses = coverage.gaps
    .filter((g) => g.kind !== "orphan_c4")
    .map((g) => (g.targetLabel ? `${g.nodeLabel} -> ${g.targetLabel}` : g.nodeLabel));
  if (bypasses.length > 0) {
    lines.push(t("graph.adrCoverageTooltipBypasses", { items: bypasses.join(", ") }));
  }
  return lines.join("\n");
}

export function GraphAdrCoverageBadge({
  coverage,
  spotlightOpen,
  onToggleSpotlight,
}: {
  coverage: AdrCoverageSummary;
  spotlightOpen: boolean;
  onToggleSpotlight?: () => void;
}) {
  const t = useT();
  if (coverage.c4Total === 0 && coverage.specsTotal === 0 && coverage.unmediatedEdges === 0) {
    return null;
  }
  const hasGaps = coverage.gapsCount > 0;
  const state = hasGaps ? "gaps" : coverage.c4ProposedOnly > 0 ? "proposed" : "clean";
  const label = hasGaps
    ? coverage.c4Total > 0
      ? t("graph.adrCoverageGaps", {
          covered: coverage.c4Covered,
          total: coverage.c4Total,
          gaps: coverage.gapsCount,
        })
      : t("graph.adrCoverageGapsOnly", { gaps: coverage.gapsCount })
    : t("graph.adrCoverageClean", {
        covered: coverage.c4Governed,
        total: coverage.c4Total,
      });
  const tooltip = buildAdrCoverageTooltip(coverage, t);
  const Icon = hasGaps ? ShieldAlert : ShieldCheck;

  return (
    <button
      type="button"
      data-graph-adr-coverage="true"
      data-adr-coverage-state={state}
      data-adr-gaps-count={String(coverage.gapsCount)}
      aria-pressed={spotlightOpen}
      aria-label={`${t("graph.adrCoverageAria")}: ${label}`}
      title={tooltip}
      onClick={onToggleSpotlight}
      className={cn(
        "inline-flex h-5 shrink-0 items-center gap-1 rounded-md border px-1.5 py-0 font-mono text-[11px] font-medium leading-none whitespace-nowrap transition-colors cursor-pointer",
        hasGaps
          ? "border-warning-border bg-warning-bg/75 text-warning-fg hover:bg-warning-bg"
          : coverage.c4ProposedOnly > 0
            ? "border-border-strong/75 bg-surface-subtle text-foreground hover:bg-surface"
            : "border-success-border/75 bg-success-bg/45 text-success-fg hover:bg-success-bg/70",
        spotlightOpen &&
          (hasGaps
            ? "ring-1 ring-warning-fg/45 bg-warning-bg"
            : "ring-1 ring-border-strong"),
      )}
    >
      <Icon className="size-3 shrink-0" />
      <span>{label}</span>
    </button>
  );
}

export function GraphAdrCoverageStrip({
  embedded,
  coverage,
  focusedGapNodeId,
  focusedGapEdgeId,
  onFocusGap,
  onDismiss,
}: {
  embedded: boolean;
  coverage: AdrCoverageSummary;
  focusedGapNodeId: string | null;
  focusedGapEdgeId: string | null;
  onFocusGap: (gap: AdrCoverageGapItem) => void;
  onDismiss: () => void;
}) {
  const t = useT();
  const hasGaps = coverage.gapsCount > 0;
  return (
    <div
      role="region"
      aria-label={t("graph.adrCoverageSpotlightAria")}
      data-graph-adr-spotlight="true"
      onClick={(e) => e.stopPropagation()}
      className={cn(
        "shrink-0 flex flex-wrap items-center justify-between gap-2 text-[11px]",
        embedded
          ? "desk-glass-island mx-1 mb-1.5 rounded-2xl px-3 py-1.5"
          : "border-b px-4 py-1.5",
        hasGaps
          ? "border-warning-border/80 bg-warning-bg/35 text-foreground"
          : "border-success-border/70 bg-success-bg/30 text-foreground",
      )}
    >
      <div className="flex min-w-0 flex-1 flex-wrap items-center gap-1.5">
        <span
          className={cn(
            "inline-flex items-center gap-1 font-mono text-[10.5px] font-semibold whitespace-nowrap",
            hasGaps ? "text-warning-fg" : "text-success-fg",
          )}
        >
          {hasGaps ? (
            <ShieldAlert className="size-3.5 shrink-0" />
          ) : (
            <ShieldCheck className="size-3.5 shrink-0" />
          )}
          {hasGaps
            ? t("graph.adrCoverageSpotlightGaps", { count: coverage.gapsCount })
            : t("graph.adrCoverageSpotlightClean")}
        </span>
        {coverage.c4Total > 0 && (
          <span className="font-mono text-[10px] text-muted-foreground whitespace-nowrap">
            C4 {coverage.c4Governed}/{coverage.c4Total}
            {coverage.c4ProposedOnly > 0 ? ` (+${coverage.c4ProposedOnly} proposed)` : ""}
          </span>
        )}
        {coverage.specsTotal > 0 && (
          <span className="font-mono text-[10px] text-muted-foreground whitespace-nowrap">
            OpenSpec {coverage.specsGoverned}/{coverage.specsTotal}
          </span>
        )}
        {coverage.gaps.map((gap) => {
          const isFocused = gap.edgeId
            ? focusedGapEdgeId === gap.edgeId
            : focusedGapNodeId === gap.nodeId && !focusedGapEdgeId;
          const tag =
            gap.kind === "orphan_c4"
              ? t("graph.adrCoverageOrphanTag")
              : t("graph.adrCoverageBypassTag");
          return (
            <button
              key={gap.id}
              type="button"
              data-adr-gap-item={gap.id}
              data-adr-gap-node={gap.nodeId}
              aria-pressed={isFocused}
              onClick={() => onFocusGap(gap)}
              className={cn(
                "inline-flex items-center gap-1 rounded-lg border px-2 py-0.5 font-mono text-[10px] transition-colors cursor-pointer",
                isFocused
                  ? "border-warning-fg/60 bg-warning-bg text-warning-fg font-semibold"
                  : "border-warning-border/75 bg-surface/85 text-foreground hover:bg-surface",
              )}
            >
              <span>
                {gap.targetLabel ? `${gap.nodeLabel} -> ${gap.targetLabel}` : gap.nodeLabel}
              </span>
              <span className="text-warning-fg/85">· {tag}</span>
            </button>
          );
        })}
      </div>
      <button
        type="button"
        data-graph-adr-spotlight-close="true"
        aria-label={t("graph.adrCoverageCloseSpotlight")}
        title={t("graph.adrCoverageCloseSpotlight")}
        onClick={onDismiss}
        className="inline-flex size-5 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-surface hover:text-foreground cursor-pointer"
      >
        <X className="size-3" />
      </button>
    </div>
  );
}

export function GraphZoomControls({
  zoom,
  zoomMin,
  zoomMax,
  onZoomOut,
  onZoomIn,
  onResetOrFit,
  onFit,
}: {
  zoom: number;
  zoomMin: number;
  zoomMax: number;
  onZoomOut: () => void;
  onZoomIn: () => void;
  onResetOrFit: () => void;
  onFit: () => void;
}) {
  const t = useT();
  return (
    <div
      role="group"
      aria-label={t("graph.zoomGroupAria")}
      className="inline-flex h-7 items-center gap-0.5 rounded-lg border border-border/70 bg-surface-subtle p-0.5 text-xs"
    >
      <button
        type="button"
        aria-label={t("graph.zoomOut")}
        title={t("graph.zoomOut")}
        disabled={zoom <= zoomMin}
        onClick={onZoomOut}
        className="inline-flex size-6 items-center justify-center rounded-[6px] text-muted-foreground transition-colors hover:bg-surface hover:text-foreground disabled:opacity-40 cursor-pointer disabled:cursor-default"
      >
        <Minus className="size-3" />
      </button>
      <button
        type="button"
        title={zoom === 1 ? t("graph.fitToWindow") : t("graph.resetZoom")}
        onClick={onResetOrFit}
        className="min-w-[42px] h-6 rounded-[6px] px-1.5 font-mono text-[11px] font-medium text-foreground transition-colors hover:bg-surface cursor-pointer"
      >
        {Math.round(zoom * 100)}%
      </button>
      <button
        type="button"
        aria-label={t("graph.zoomIn")}
        title={t("graph.zoomIn")}
        disabled={zoom >= zoomMax}
        onClick={onZoomIn}
        className="inline-flex size-6 items-center justify-center rounded-[6px] text-muted-foreground transition-colors hover:bg-surface hover:text-foreground disabled:opacity-40 cursor-pointer disabled:cursor-default"
      >
        <Plus className="size-3" />
      </button>
      <span className="mx-0.5 h-3.5 w-px bg-border-subtle" aria-hidden="true" />
      <button
        type="button"
        aria-label={t("graph.fitToWindow")}
        title={t("graph.fitToWindow")}
        onClick={onFit}
        className="inline-flex h-6 items-center gap-1 rounded-[6px] px-2 text-xs font-medium text-muted-foreground transition-colors hover:bg-surface hover:text-foreground cursor-pointer"
      >
        <Maximize2 className="size-2.5" />
        <span className="hidden sm:inline">{t("graph.fitShort")}</span>
      </button>
    </div>
  );
}

function GraphModeControls({
  viewMode,
  hasWavesData,
  effectiveLens,
  onViewModeChange,
  onLensChange,
}: {
  viewMode: GraphViewMode;
  hasWavesData: boolean;
  effectiveLens: GraphLens;
  onViewModeChange: (next: GraphViewMode) => void;
  onLensChange?: (next: GraphLens) => void;
}) {
  const t = useT();
  return (
    <>
      <SegmentedTrack
        role="tablist"
        aria-label={t("graph.modeAria")}
        title={`${t("graph.modeAria")} (V)`}
      >
        <SegmentedItem
          active={viewMode === "horizon"}
          role="tab"
          aria-selected={viewMode === "horizon"}
          onClick={() => onViewModeChange("horizon")}
        >
          {t("graph.modeHorizon")}
        </SegmentedItem>
        {hasWavesData && (
          <SegmentedItem
            active={viewMode === "waves"}
            role="tab"
            aria-selected={viewMode === "waves"}
            data-graph-mode-tab="waves"
            onClick={() => onViewModeChange("waves")}
          >
            {t("graph.modeWaves")}
          </SegmentedItem>
        )}
        <SegmentedItem
          active={viewMode === "layers"}
          role="tab"
          aria-selected={viewMode === "layers"}
          onClick={() => onViewModeChange("layers")}
        >
          {t("graph.modeLayers")}
        </SegmentedItem>
        <SegmentedItem
          active={viewMode === "http"}
          role="tab"
          aria-selected={viewMode === "http"}
          onClick={() => onViewModeChange("http")}
        >
          HTTP
        </SegmentedItem>
      </SegmentedTrack>

      {viewMode === "horizon" && onLensChange && (
        <div
          role="group"
          aria-label={t("graph.lensAria")}
          className="hidden md:inline-flex items-center gap-1"
        >
          <button
            type="button"
            aria-pressed={effectiveLens === "work"}
            onClick={() => onLensChange("work")}
            className={cn(
              "inline-flex h-6 items-center rounded-full border px-2.5 text-[11px] font-medium transition-colors cursor-pointer whitespace-nowrap",
              effectiveLens === "work"
                ? "border-border-strong bg-surface text-foreground shadow-[0_1px_2px_oklch(0_0_0/5%)]"
                : "border-transparent bg-surface-subtle/60 text-muted-foreground hover:border-border-subtle hover:text-foreground",
            )}
          >
            {t("graph.lensWork")}
          </button>
          <button
            type="button"
            aria-pressed={effectiveLens === "architecture"}
            onClick={() => onLensChange("architecture")}
            className={cn(
              "inline-flex h-6 items-center rounded-full border px-2.5 text-[11px] font-medium transition-colors cursor-pointer whitespace-nowrap",
              effectiveLens === "architecture"
                ? "border-border-strong bg-surface text-foreground shadow-[0_1px_2px_oklch(0_0_0/5%)]"
                : "border-transparent bg-surface-subtle/60 text-muted-foreground hover:border-border-subtle hover:text-foreground",
            )}
          >
            {t("graph.lensArchitecture")}
          </button>
        </div>
      )}
    </>
  );
}

export function GraphOverlayHeader({
  embedded,
  nodeCount,
  edgeCount,
  hiddenArchiveCount,
  viewMode,
  hasWavesData,
  effectiveLens,
  zoom,
  zoomMin,
  zoomMax,
  adrCoverage,
  adrSpotlightOpen = false,
  onToggleAdrSpotlight,
  onViewModeChange,
  onLensChange,
  onZoomOut,
  onZoomIn,
  onResetOrFit,
  onFit,
  onClose,
}: {
  embedded: boolean;
  nodeCount: number;
  edgeCount: number;
  hiddenArchiveCount: number;
  viewMode: GraphViewMode;
  hasWavesData: boolean;
  effectiveLens: GraphLens;
  zoom: number;
  zoomMin: number;
  zoomMax: number;
  adrCoverage?: AdrCoverageSummary;
  adrSpotlightOpen?: boolean;
  onToggleAdrSpotlight?: () => void;
  onViewModeChange: (next: GraphViewMode) => void;
  onLensChange?: (next: GraphLens) => void;
  onZoomOut: () => void;
  onZoomIn: () => void;
  onResetOrFit: () => void;
  onFit: () => void;
  onClose: () => void;
}) {
  const t = useT();
  return (
    <OverlayHeader
      framed={!embedded}
      onClick={(e) => e.stopPropagation()}
      icon={<Network className="size-4 text-l2-fg" />}
      title={t("graph.title")}
      meta={
        viewMode !== "http" && (
          <>
            <span className="font-mono text-[11px] text-muted-foreground">
              {nodeCount} · {edgeCount}
              {hiddenArchiveCount > 0 ? t("graph.hiddenArchive", { count: hiddenArchiveCount }) : ""}
            </span>
            {adrCoverage && (
              <GraphAdrCoverageBadge
                coverage={adrCoverage}
                spotlightOpen={adrSpotlightOpen}
                onToggleSpotlight={onToggleAdrSpotlight}
              />
            )}
          </>
        )
      }
      hint={viewMode === "http" ? t("graph.hintHttp") : t("graph.hintDefault")}
      tabs={
        <GraphModeControls
          viewMode={viewMode}
          hasWavesData={hasWavesData}
          effectiveLens={effectiveLens}
          onViewModeChange={onViewModeChange}
          onLensChange={onLensChange}
        />
      }
      actions={
        viewMode !== "waves" && viewMode !== "http" ? (
          <GraphZoomControls
            zoom={zoom}
            zoomMin={zoomMin}
            zoomMax={zoomMax}
            onZoomOut={onZoomOut}
            onZoomIn={onZoomIn}
            onResetOrFit={onResetOrFit}
            onFit={onFit}
          />
        ) : undefined
      }
      onClose={onClose}
    />
  );
}

export function GraphOverlayLegendFooter({
  embedded,
  viewMode,
}: {
  embedded: boolean;
  viewMode: GraphViewMode;
}) {
  const t = useT();
  return (
    <footer
      onClick={(e) => e.stopPropagation()}
      className={cn(
        "shrink-0 flex flex-wrap items-center justify-between gap-2 text-[11px] text-muted-foreground",
        embedded
          ? "desk-glass-island mx-auto mt-1 rounded-2xl px-4 py-1.5"
          : "border-t border-border-subtle px-5 py-2.5",
      )}
    >
      <div className="flex flex-wrap items-center gap-3.5">
        <span className="inline-flex items-center gap-1.5">
          <span className="size-2 rounded-xs bg-c4-bar" /> {t("graph.legendC4")}
        </span>
        <span className="inline-flex items-center gap-1.5">
          <span className="size-2 rounded-full bg-l2-bar" /> ADR / OpenSpec
        </span>
        <span className="inline-flex items-center gap-1.5">
          <span className="size-2 rounded-full bg-l1-bar" /> {t("nav.diff")}
        </span>
        <span className="inline-flex items-center gap-1.5">
          <span className="size-2 rounded-full bg-muted-foreground/75" /> {t("graph.legendTask")}
        </span>
        <span className="inline-flex items-center gap-1.5">
          <span className="size-2 rounded-full bg-danger-fg" /> {t("graph.legendDiscrepancy")}
        </span>
        <span className="inline-flex items-center gap-1.5">
          <span className="inline-block h-[2px] w-4 rounded-full bg-info-fg/80" /> {t("graph.legendTrail")}
        </span>
      </div>
      <span className="font-mono text-[10.5px]">
        {viewMode === "horizon"
          ? t("graph.footerHorizon")
          : viewMode === "waves"
            ? t("graph.footerWaves")
            : t("graph.footerLayers")}
      </span>
    </footer>
  );
}
