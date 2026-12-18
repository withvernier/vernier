import { Maximize2, Minus, Network, Plus } from "lucide-react";
import { Kbd } from "@/components/ui/kbd";
import { OverlayHeader } from "@/components/ui/overlay-shell";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import type { GraphLens } from "@/lib/reality-graph";

export type GraphViewMode = "horizon" | "waves" | "layers" | "http";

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
      className="inline-flex items-center rounded-xl border border-border-subtle bg-surface-subtle/70 p-0.5 text-[11px]"
    >
      <button
        type="button"
        aria-label={t("graph.zoomOut")}
        title={t("graph.zoomOut")}
        disabled={zoom <= zoomMin}
        onClick={onZoomOut}
        className="inline-flex size-6 items-center justify-center rounded-[8px] text-muted-foreground transition-colors hover:bg-surface hover:text-foreground disabled:opacity-40 cursor-pointer disabled:cursor-default"
      >
        <Minus className="size-3" />
      </button>
      <button
        type="button"
        title={zoom === 1 ? t("graph.fitToWindow") : t("graph.resetZoom")}
        onClick={onResetOrFit}
        className="min-w-[44px] rounded-[8px] px-1.5 py-0.5 font-mono text-[10.5px] font-medium text-foreground transition-colors hover:bg-surface cursor-pointer"
      >
        {Math.round(zoom * 100)}%
      </button>
      <button
        type="button"
        aria-label={t("graph.zoomIn")}
        title={t("graph.zoomIn")}
        disabled={zoom >= zoomMax}
        onClick={onZoomIn}
        className="inline-flex size-6 items-center justify-center rounded-[8px] text-muted-foreground transition-colors hover:bg-surface hover:text-foreground disabled:opacity-40 cursor-pointer disabled:cursor-default"
      >
        <Plus className="size-3" />
      </button>
      <button
        type="button"
        aria-label={t("graph.fitToWindow")}
        title={t("graph.fitToWindow")}
        onClick={onFit}
        className="inline-flex items-center gap-1 rounded-[8px] px-1.5 py-0.5 text-[10.5px] font-medium text-muted-foreground transition-colors hover:bg-surface hover:text-foreground cursor-pointer"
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
      <SegmentedTrack role="tablist" aria-label={t("graph.modeAria")}>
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
        <Kbd className="mx-1 hidden sm:inline-flex">V</Kbd>
      </SegmentedTrack>

      {viewMode === "horizon" && onLensChange && (
        <SegmentedTrack
          role="tablist"
          aria-label={t("graph.lensAria")}
          className="hidden md:inline-flex"
        >
          <SegmentedItem
            active={effectiveLens === "work"}
            role="tab"
            aria-selected={effectiveLens === "work"}
            onClick={() => onLensChange("work")}
          >
            {t("graph.lensWork")}
          </SegmentedItem>
          <SegmentedItem
            active={effectiveLens === "architecture"}
            role="tab"
            aria-selected={effectiveLens === "architecture"}
            onClick={() => onLensChange("architecture")}
          >
            {t("graph.lensArchitecture")}
          </SegmentedItem>
        </SegmentedTrack>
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
      meta={viewMode !== "http" &&
        <span className="font-mono text-[11px] text-muted-foreground">
          {nodeCount} · {edgeCount}
          {hiddenArchiveCount > 0 ? t("graph.hiddenArchive", { count: hiddenArchiveCount }) : ""}
        </span>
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
