import { Info, Maximize2, Minus, Plus, X } from "lucide-react";
import * as React from "react";
import type { GraphViewMode } from "@/features/desk/graph-adr-coverage";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";

export interface GraphFloatingHudProps {
  viewMode: GraphViewMode;
  zoom: number;
  zoomMin: number;
  zoomMax: number;
  onZoomOut: () => void;
  onZoomIn: () => void;
  onResetOrFit: () => void;
  onFit: () => void;
}

function GraphLegendItems({ viewMode }: { viewMode: GraphViewMode }) {
  const t = useT();
  const modeHint =
    viewMode === "horizon"
      ? t("graph.footerHorizon")
      : viewMode === "waves"
        ? t("graph.footerWaves")
        : t("graph.footerLayers");
  return (
    <div className="space-y-2 text-[11px] text-muted-foreground">
      <div className="grid grid-cols-2 gap-x-4 gap-y-1.5">
        <span className="inline-flex items-center gap-1.5">
          <span className="size-2 shrink-0 rounded-xs bg-c4-bar" />
          <span>{t("graph.legendC4")}</span>
        </span>
        <span className="inline-flex items-center gap-1.5">
          <span className="size-2 shrink-0 rounded-full bg-l2-bar" />
          <span>ADR / OpenSpec</span>
        </span>
        <span className="inline-flex items-center gap-1.5">
          <span className="size-2 shrink-0 rounded-full bg-l1-bar" />
          <span>{t("nav.diff")}</span>
        </span>
        <span className="inline-flex items-center gap-1.5" data-legend-task="true">
          <span className="inline-flex items-center gap-0.5 shrink-0" aria-hidden="true">
            <span className="size-1.5 rounded-full bg-l1-bar" />
            <span className="size-1.5 rounded-full bg-l2-bar" />
            <span className="size-1.5 rounded-full bg-l3-bar" />
            <span className="size-1.5 rounded-full bg-l4-bar" />
          </span>
          <span>{t("graph.legendTask")}</span>
        </span>
        <span className="inline-flex items-center gap-1.5">
          <span className="size-2 shrink-0 rounded-full bg-danger-fg" />
          <span>{t("graph.legendDiscrepancy")}</span>
        </span>
        <span className="inline-flex items-center gap-1.5" data-legend-trail="true">
          <span className="inline-block h-[2px] w-3.5 shrink-0 rounded-full bg-foreground/80" />
          <span>{t("graph.legendTrail")}</span>
        </span>
        <span className="inline-flex items-center gap-1.5 col-span-2" data-legend-route="true">
          <span className="inline-block h-[2px] w-3.5 shrink-0 rounded-full bg-info-fg" />
          <span>{t("graph.legendRoute")}</span>
        </span>
      </div>
      <div className="border-t border-border-subtle/80 pt-1.5 font-mono text-[10px] text-muted-foreground/90">
        {modeHint}
      </div>
    </div>
  );
}

export function GraphFloatingHud({
  viewMode,
  zoom,
  zoomMin,
  zoomMax,
  onZoomOut,
  onZoomIn,
  onResetOrFit,
  onFit,
}: GraphFloatingHudProps) {
  const t = useT();
  const [legendOpen, setLegendOpen] = React.useState(false);

  return (
    <div
      role="region"
      aria-label={t("graph.hudAria")}
      data-graph-floating-hud="true"
      onClick={(e) => e.stopPropagation()}
      onPointerDown={(e) => e.stopPropagation()}
      className="pointer-events-none absolute right-3 bottom-3 z-30 flex flex-col items-end gap-2"
    >
      {legendOpen && (
        <div
          data-graph-legend-panel="true"
          className="pointer-events-auto w-[280px] rounded-xl border border-border bg-surface/90 p-3 shadow-lg backdrop-blur-md coss-panel"
        >
          <div className="mb-2 flex items-center justify-between gap-2">
            <span className="font-mono text-[10.5px] font-semibold uppercase tracking-wider text-foreground">
              {t("graph.legendToggle")}
            </span>
            <button
              type="button"
              aria-label={t("graph.legendHide")}
              onClick={() => setLegendOpen(false)}
              className="inline-flex size-5 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-surface-subtle hover:text-foreground cursor-pointer"
            >
              <X className="size-3" />
            </button>
          </div>
          <GraphLegendItems viewMode={viewMode} />
        </div>
      )}

      <div className="pointer-events-auto inline-flex items-center gap-1 rounded-xl border border-border bg-surface/90 p-1 shadow-md backdrop-blur-md coss-panel">
        <div role="group" aria-label={t("graph.zoomGroupAria")} className="inline-flex items-center gap-0.5 text-xs">
          <button
            type="button"
            data-graph-zoom-out="true"
            aria-label={t("graph.zoomOut")}
            title={t("graph.zoomOut")}
            disabled={zoom <= zoomMin}
            onClick={onZoomOut}
            className="inline-flex size-6 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-surface-subtle hover:text-foreground disabled:opacity-40 cursor-pointer disabled:cursor-default"
          >
            <Minus className="size-3" />
          </button>
          <button
            type="button"
            data-graph-zoom-reset="true"
            title={zoom === 1 ? t("graph.fitToWindow") : t("graph.resetZoom")}
            onClick={onResetOrFit}
            className="h-6 min-w-[42px] rounded-md px-1.5 font-mono text-[11px] font-medium text-foreground transition-colors hover:bg-surface-subtle cursor-pointer tabular-nums"
          >
            {Math.round(zoom * 100)}%
          </button>
          <button
            type="button"
            data-graph-zoom-in="true"
            aria-label={t("graph.zoomIn")}
            title={t("graph.zoomIn")}
            disabled={zoom >= zoomMax}
            onClick={onZoomIn}
            className="inline-flex size-6 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-surface-subtle hover:text-foreground disabled:opacity-40 cursor-pointer disabled:cursor-default"
          >
            <Plus className="size-3" />
          </button>
          <span className="mx-0.5 h-3.5 w-px bg-border-subtle" aria-hidden="true" />
          <button
            type="button"
            data-graph-zoom-fit="true"
            aria-label={t("graph.fitToWindow")}
            title={t("graph.fitToWindow")}
            onClick={onFit}
            className="inline-flex h-6 items-center gap-1 rounded-md px-2 text-[11px] font-medium text-muted-foreground transition-colors hover:bg-surface-subtle hover:text-foreground cursor-pointer"
          >
            <Maximize2 className="size-2.5" />
            <span>{t("graph.fitShort")}</span>
          </button>
        </div>

        <span className="h-3.5 w-px bg-border-subtle" aria-hidden="true" />

        <button
          type="button"
          data-graph-legend-toggle="true"
          aria-expanded={legendOpen}
          aria-label={legendOpen ? t("graph.legendHide") : t("graph.legendToggle")}
          title={legendOpen ? t("graph.legendHide") : t("graph.legendToggle")}
          onClick={() => setLegendOpen((prev) => !prev)}
          className={cn(
            "inline-flex h-6 items-center gap-1 rounded-md px-2 text-[11px] font-medium transition-colors cursor-pointer",
            legendOpen
              ? "bg-surface-subtle text-foreground"
              : "text-muted-foreground hover:bg-surface-subtle hover:text-foreground",
          )}
        >
          <Info className="size-3 shrink-0" />
          <span>{t("graph.legendToggle")}</span>
        </button>
      </div>
    </div>
  );
}
