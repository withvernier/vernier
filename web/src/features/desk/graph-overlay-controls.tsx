import {
  Focus, Maximize2, Minus, Network, Plus, Route, ShieldAlert, ShieldCheck, X,
} from "lucide-react";
import { OverlayHeader } from "@/components/ui/overlay-shell";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
import { cn } from "@/lib/cn";
import { useLocale, useT } from "@/lib/i18n";
import type {
  GraphLens, KindLensPresetId, NodeKind, ReachDirection, RouteProbeResult,
} from "@/lib/reality-graph";
import { getWorkingSetCopy } from "@/lib/reality-graph/working-set";

export type GraphViewMode = "horizon" | "waves" | "layers" | "http";
export type GraphReachMode = "all" | ReachDirection;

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

function buildAdrCoverageTooltip(coverage: AdrCoverageSummary, t: ReturnType<typeof useT>): string {
  const lines: string[] = [];
  if (coverage.c4Total > 0) lines.push(t("graph.adrCoverageTooltipC4", { governed: coverage.c4Governed, total: coverage.c4Total }));
  if (coverage.c4ProposedOnly > 0) lines.push(t("graph.adrCoverageTooltipProposed", { count: coverage.c4ProposedOnly }));
  if (coverage.specsTotal > 0) lines.push(t("graph.adrCoverageTooltipSpecs", { governed: coverage.specsGoverned, total: coverage.specsTotal }));
  if (coverage.c4LinksTotal > 0) lines.push(t("graph.adrCoverageTooltipLinks", { mediated: coverage.c4LinksMediated, total: coverage.c4LinksTotal }));
  const orphans = coverage.gaps.filter((g) => g.kind === "orphan_c4").map((g) => g.nodeLabel);
  if (orphans.length > 0) lines.push(t("graph.adrCoverageTooltipOrphans", { items: orphans.join(", ") }));
  const bypasses = coverage.gaps
    .filter((g) => g.kind !== "orphan_c4")
    .map((g) => (g.targetLabel ? `${g.nodeLabel} -> ${g.targetLabel}` : g.nodeLabel));
  if (bypasses.length > 0) lines.push(t("graph.adrCoverageTooltipBypasses", { items: bypasses.join(", ") }));
  return lines.join("\n");
}

export function GraphAdrCoverageBadge({
  coverage, spotlightOpen, onToggleSpotlight,
}: {
  coverage: AdrCoverageSummary;
  spotlightOpen: boolean;
  onToggleSpotlight?: () => void;
}) {
  const t = useT();
  if (coverage.c4Total === 0 && coverage.specsTotal === 0 && coverage.unmediatedEdges === 0) return null;
  const hasGaps = coverage.gapsCount > 0;
  const state = hasGaps ? "gaps" : coverage.c4ProposedOnly > 0 ? "proposed" : "clean";
  const label = hasGaps
    ? coverage.c4Total > 0
      ? t("graph.adrCoverageGaps", { covered: coverage.c4Covered, total: coverage.c4Total, gaps: coverage.gapsCount })
      : t("graph.adrCoverageGapsOnly", { gaps: coverage.gapsCount })
    : t("graph.adrCoverageClean", { covered: coverage.c4Governed, total: coverage.c4Total });
  const Icon = hasGaps ? ShieldAlert : ShieldCheck;

  return (
    <button
      type="button"
      data-graph-adr-coverage="true"
      data-adr-coverage-state={state}
      data-adr-gaps-count={String(coverage.gapsCount)}
      aria-pressed={spotlightOpen}
      aria-label={`${t("graph.adrCoverageAria")}: ${label}`}
      title={buildAdrCoverageTooltip(coverage, t)}
      onClick={onToggleSpotlight}
      className={cn(
        "inline-flex h-5 shrink-0 items-center gap-1 rounded-md border px-1.5 py-0 font-mono text-[11px] font-medium leading-none whitespace-nowrap transition-colors cursor-pointer",
        hasGaps
          ? "border-warning-border bg-warning-bg/75 text-warning-fg hover:bg-warning-bg"
          : coverage.c4ProposedOnly > 0
            ? "border-border-strong/75 bg-surface-subtle text-foreground hover:bg-surface"
            : "border-success-border/75 bg-success-bg/45 text-success-fg hover:bg-success-bg/70",
        spotlightOpen && (hasGaps ? "ring-1 ring-warning-fg/45 bg-warning-bg" : "ring-1 ring-border-strong"),
      )}
    >
      <Icon className="size-3 shrink-0" />
      <span>{label}</span>
    </button>
  );
}

export function GraphAdrCoverageStrip({
  embedded, coverage, focusedGapNodeId, focusedGapEdgeId, onFocusGap, onDismiss,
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
        embedded ? "desk-glass-island mx-1 mb-1.5 rounded-2xl px-3 py-1.5" : "border-b px-4 py-1.5",
        hasGaps ? "border-warning-border/80 bg-warning-bg/35 text-foreground" : "border-success-border/70 bg-success-bg/30 text-foreground",
      )}
    >
      <div className="flex min-w-0 flex-1 flex-wrap items-center gap-1.5">
        <span className={cn("inline-flex items-center gap-1 font-mono text-[10.5px] font-semibold whitespace-nowrap", hasGaps ? "text-warning-fg" : "text-success-fg")}>
          {hasGaps ? <ShieldAlert className="size-3.5 shrink-0" /> : <ShieldCheck className="size-3.5 shrink-0" />}
          {hasGaps ? t("graph.adrCoverageSpotlightGaps", { count: coverage.gapsCount }) : t("graph.adrCoverageSpotlightClean")}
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
          const isFocused = gap.edgeId ? focusedGapEdgeId === gap.edgeId : focusedGapNodeId === gap.nodeId && !focusedGapEdgeId;
          const tag = gap.kind === "orphan_c4" ? t("graph.adrCoverageOrphanTag") : t("graph.adrCoverageBypassTag");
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
              <span>{gap.targetLabel ? `${gap.nodeLabel} -> ${gap.targetLabel}` : gap.nodeLabel}</span>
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

function kindShortLabel(kind: NodeKind, ru: boolean): string {
  switch (kind) {
    case "c4_component": return "C4";
    case "adr": return "ADR";
    case "openspec": return "Spec";
    case "task": return ru ? "Задачи" : "Tasks";
    case "plan": return ru ? "План" : "Plan";
    case "diff": return ru ? "Дифф" : "Diff";
    case "signal": return ru ? "Сигналы" : "Signals";
    case "claim": return ru ? "Тезисы" : "Claims";
  }
}

function GraphKindLensGroup({
  ru, availableKinds, kindPreset, allowedKinds, onSelectKindPreset, onToggleKind,
}: {
  ru: boolean;
  availableKinds: NodeKind[];
  kindPreset: KindLensPresetId | "custom";
  allowedKinds: ReadonlySet<NodeKind>;
  onSelectKindPreset: (preset: KindLensPresetId) => void;
  onToggleKind: (kind: NodeKind) => void;
}) {
  const presets: Array<{ id: KindLensPresetId; label: string }> = [
    { id: "all", label: ru ? "Все" : "All" },
    { id: "architecture", label: ru ? "Архитектура" : "Architecture" },
    { id: "delivery", label: ru ? "Поставка" : "Delivery" },
  ];
  return (
    <div className="inline-flex flex-wrap items-center gap-1" data-kind-lens="true">
      {presets.map((pr) => (
        <button
          key={pr.id}
          type="button"
          data-kind-preset={pr.id}
          aria-pressed={kindPreset === pr.id}
          onClick={() => onSelectKindPreset(pr.id)}
          className={cn(
            "inline-flex h-5 items-center rounded-md border px-2 text-[10.5px] font-medium transition-colors cursor-pointer",
            kindPreset === pr.id
              ? "border-border-strong bg-surface text-foreground"
              : "border-transparent bg-transparent text-muted-foreground hover:bg-surface/70 hover:text-foreground",
          )}
        >
          {pr.label}
        </button>
      ))}
      <span className="mx-0.5 h-3 w-px bg-border-subtle" aria-hidden="true" />
      {availableKinds.map((kind) => {
        const active = allowedKinds.has(kind);
        return (
          <button
            key={kind}
            type="button"
            data-kind-chip={kind}
            aria-pressed={active}
            onClick={() => onToggleKind(kind)}
            className={cn(
              "inline-flex h-5 items-center rounded-full border px-2 font-mono text-[10px] transition-colors cursor-pointer",
              active
                ? "border-border-strong/80 bg-surface text-foreground"
                : "border-border-subtle/60 bg-transparent text-muted-foreground/65 hover:text-foreground",
            )}
          >
            {kindShortLabel(kind, ru)}
          </button>
        );
      })}
    </div>
  );
}

function GraphRouteProbeGroup({
  ru, routeActive, routeSourceLabel, routeTargetLabel, routeResult, routePathLabels, onToggleRouteProbe, onClearRouteProbe,
}: {
  ru: boolean;
  routeActive: boolean;
  routeSourceLabel: string | null;
  routeTargetLabel: string | null;
  routeResult: RouteProbeResult | null;
  routePathLabels: string[];
  onToggleRouteProbe: () => void;
  onClearRouteProbe: () => void;
}) {
  return (
    <div className="inline-flex flex-wrap items-center gap-1.5" data-route-probe="true">
      <button
        type="button"
        data-route-probe-toggle="true"
        aria-pressed={routeActive}
        onClick={onToggleRouteProbe}
        className={cn(
          "inline-flex h-5 items-center gap-1 rounded-md border px-2 font-mono text-[10.5px] font-medium transition-colors cursor-pointer",
          routeActive
            ? "border-info-border bg-info-bg/75 text-info-fg"
            : "border-border/75 bg-surface/80 text-muted-foreground hover:border-border-strong hover:text-foreground",
        )}
      >
        <Route className="size-3 shrink-0" />
        <span>{ru ? "Маршрут A→B" : "Route A→B"}</span>
      </button>
      {routeActive && !routeTargetLabel && (
        <span className="font-mono text-[10px] text-muted-foreground">
          {routeSourceLabel
            ? ru ? `От ${routeSourceLabel} → кликните узел B` : `From ${routeSourceLabel} → click node B`
            : ru ? "Кликните узел A, затем B" : "Click node A, then B"}
        </span>
      )}
      {routeActive && routeTargetLabel && routeResult && (
        <span
          data-route-probe-result={routeResult.found ? "found" : "none"}
          className={cn(
            "inline-flex items-center gap-1.5 rounded-md border px-2 py-0.5 font-mono text-[10px]",
            routeResult.found
              ? "border-info-border/80 bg-info-bg/45 text-foreground"
              : "border-warning-border/80 bg-warning-bg/50 text-warning-fg",
          )}
        >
          {routeResult.found ? (
            <>
              <span className="max-w-[360px] truncate">{routePathLabels.join(" → ")}</span>
              <span className="text-muted-foreground">
                ({routeResult.hops} {ru ? "хоп." : "hops"}
                {!routeResult.directed ? (ru ? " · ненаправл." : " · undirected") : ""})
              </span>
            </>
          ) : (
            <span>{ru ? "Нет пути" : "No route"}: {routeSourceLabel} → {routeTargetLabel}</span>
          )}
          <button
            type="button"
            aria-label={ru ? "Сбросить маршрут" : "Reset route"}
            onClick={onClearRouteProbe}
            className="inline-flex size-3.5 items-center justify-center rounded hover:bg-surface cursor-pointer"
          >
            <X className="size-2.5" />
          </button>
        </span>
      )}
    </div>
  );
}

export interface GraphArchifyToolbarProps {
  embedded: boolean;
  availableKinds: NodeKind[];
  kindPreset: KindLensPresetId | "custom";
  allowedKinds: ReadonlySet<NodeKind>;
  onSelectKindPreset: (preset: KindLensPresetId) => void;
  onToggleKind: (kind: NodeKind) => void;
  reachRootLabel: string | null;
  reachMode: GraphReachMode;
  upstreamCount: number;
  downstreamCount: number;
  onReachModeChange: (next: GraphReachMode) => void;
  routeActive: boolean;
  routeSourceLabel: string | null;
  routeTargetLabel: string | null;
  routeResult: RouteProbeResult | null;
  routePathLabels: string[];
  onToggleRouteProbe: () => void;
  onClearRouteProbe: () => void;
  workingSetOnly?: boolean;
  onToggleWorkingSet?: () => void;
  workingSetHiddenCount?: number;
}

export function GraphArchifyToolbar(p: GraphArchifyToolbarProps) {
  const [locale] = useLocale();
  const ru = locale === "ru";
  const wsCopy = getWorkingSetCopy(locale);
  const reachOptions: Array<{ id: GraphReachMode; label: string }> = [
    { id: "all", label: ru ? "Все" : "All" }, { id: "upstream", label: ru ? "↑ Выше" : "↑ Up" },
    { id: "downstream", label: ru ? "↓ Ниже" : "↓ Down" }, { id: "both", label: ru ? "⇄ Связ." : "⇄ Both" },
  ];
  return (
    <div
      role="toolbar" aria-label={ru ? "Инструменты анализа графа" : "Graph analysis tools"}
      data-graph-archify-toolbar="true" onClick={(e) => e.stopPropagation()}
      className={cn(
        "shrink-0 flex flex-wrap items-center gap-x-2.5 gap-y-1.5 text-[11px]",
        p.embedded ? "desk-glass-island mx-1 mb-1 rounded-2xl px-3 py-1.5" : "border-b border-border-subtle/80 bg-surface-subtle/35 px-4 py-1.5",
      )}
    >
      <GraphKindLensGroup ru={ru} availableKinds={p.availableKinds} kindPreset={p.kindPreset} allowedKinds={p.allowedKinds} onSelectKindPreset={p.onSelectKindPreset} onToggleKind={p.onToggleKind} />
      {p.onToggleWorkingSet && (
        <>
          <span className="hidden sm:inline-block h-3.5 w-px bg-border-subtle" aria-hidden="true" />
          <div className="inline-flex flex-wrap items-center gap-1" data-working-set-control="true">
            <button
              type="button" data-working-set-toggle="true" aria-pressed={Boolean(p.workingSetOnly)} title={wsCopy.tooltip} onClick={p.onToggleWorkingSet}
              className={cn("inline-flex h-5 items-center gap-1 rounded-md border px-2 font-mono text-[10.5px] font-medium transition-colors cursor-pointer", p.workingSetOnly ? "border-info-border bg-info-bg/75 text-info-fg" : "border-border/75 bg-surface/80 text-muted-foreground hover:border-border-strong hover:text-foreground")}
            >
              <Focus className="size-3 shrink-0" />
              <span>{wsCopy.buttonLabel}</span>
            </button>
            {p.workingSetOnly && typeof p.workingSetHiddenCount === "number" && (
              <button
                type="button" data-working-set-hidden-badge="true" title={wsCopy.showAllLabel} aria-label={wsCopy.showAllLabel} onClick={p.onToggleWorkingSet}
                className="inline-flex h-5 items-center gap-1 rounded-md border border-border-subtle bg-surface-subtle/80 px-1.5 font-mono text-[10px] text-muted-foreground transition-colors hover:border-border-strong hover:text-foreground cursor-pointer"
              >
                <span>{p.workingSetHiddenCount > 0 ? wsCopy.formatHiddenBadge(p.workingSetHiddenCount) : wsCopy.noHiddenLabel}</span>
                <X className="size-2.5 shrink-0" />
              </button>
            )}
          </div>
        </>
      )}
      {p.reachRootLabel && (
        <>
          <span className="hidden sm:inline-block h-3.5 w-px bg-border-subtle" aria-hidden="true" />
          <div className="inline-flex flex-wrap items-center gap-1" data-bfs-reach="true">
            <span className="font-mono text-[10px] text-muted-foreground">{p.reachRootLabel} · ↑{p.upstreamCount} / ↓{p.downstreamCount}</span>
            <div className="inline-flex items-center rounded-md border border-border/70 bg-surface-subtle/70 p-0.5">
              {reachOptions.map((opt) => (
                <button
                  key={opt.id} type="button" data-reach-mode={opt.id} aria-pressed={p.reachMode === opt.id} onClick={() => p.onReachModeChange(opt.id)}
                  className={cn("inline-flex h-4.5 items-center rounded px-1.5 font-mono text-[10px] transition-colors cursor-pointer", p.reachMode === opt.id ? "bg-surface text-foreground font-semibold shadow-2xs" : "text-muted-foreground hover:text-foreground")}
                >
                  {opt.label}
                </button>
              ))}
            </div>
          </div>
        </>
      )}
      <span className="hidden sm:inline-block h-3.5 w-px bg-border-subtle" aria-hidden="true" />
      <GraphRouteProbeGroup ru={ru} routeActive={p.routeActive} routeSourceLabel={p.routeSourceLabel} routeTargetLabel={p.routeTargetLabel} routeResult={p.routeResult} routePathLabels={p.routePathLabels} onToggleRouteProbe={p.onToggleRouteProbe} onClearRouteProbe={p.onClearRouteProbe} />
    </div>
  );
}

export function GraphZoomControls({
  zoom, zoomMin, zoomMax, onZoomOut, onZoomIn, onResetOrFit, onFit,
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
    <div role="group" aria-label={t("graph.zoomGroupAria")} className="inline-flex h-7 items-center gap-0.5 rounded-lg border border-border/70 bg-surface-subtle p-0.5 text-xs">
      <button type="button" aria-label={t("graph.zoomOut")} title={t("graph.zoomOut")} disabled={zoom <= zoomMin} onClick={onZoomOut} className="inline-flex size-6 items-center justify-center rounded-[6px] text-muted-foreground transition-colors hover:bg-surface hover:text-foreground disabled:opacity-40 cursor-pointer disabled:cursor-default">
        <Minus className="size-3" />
      </button>
      <button type="button" title={zoom === 1 ? t("graph.fitToWindow") : t("graph.resetZoom")} onClick={onResetOrFit} className="min-w-[42px] h-6 rounded-[6px] px-1.5 font-mono text-[11px] font-medium text-foreground transition-colors hover:bg-surface cursor-pointer">
        {Math.round(zoom * 100)}%
      </button>
      <button type="button" aria-label={t("graph.zoomIn")} title={t("graph.zoomIn")} disabled={zoom >= zoomMax} onClick={onZoomIn} className="inline-flex size-6 items-center justify-center rounded-[6px] text-muted-foreground transition-colors hover:bg-surface hover:text-foreground disabled:opacity-40 cursor-pointer disabled:cursor-default">
        <Plus className="size-3" />
      </button>
      <span className="mx-0.5 h-3.5 w-px bg-border-subtle" aria-hidden="true" />
      <button type="button" aria-label={t("graph.fitToWindow")} title={t("graph.fitToWindow")} onClick={onFit} className="inline-flex h-6 items-center gap-1 rounded-[6px] px-2 text-xs font-medium text-muted-foreground transition-colors hover:bg-surface hover:text-foreground cursor-pointer">
        <Maximize2 className="size-2.5" />
        <span className="hidden sm:inline">{t("graph.fitShort")}</span>
      </button>
    </div>
  );
}

function GraphModeControls({
  viewMode, hasWavesData, effectiveLens, onViewModeChange, onLensChange,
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
      <SegmentedTrack role="tablist" aria-label={t("graph.modeAria")} title={`${t("graph.modeAria")} (V)`}>
        <SegmentedItem active={viewMode === "horizon"} role="tab" aria-selected={viewMode === "horizon"} onClick={() => onViewModeChange("horizon")}>
          {t("graph.modeHorizon")}
        </SegmentedItem>
        {hasWavesData && (
          <SegmentedItem active={viewMode === "waves"} role="tab" aria-selected={viewMode === "waves"} data-graph-mode-tab="waves" onClick={() => onViewModeChange("waves")}>
            {t("graph.modeWaves")}
          </SegmentedItem>
        )}
        <SegmentedItem active={viewMode === "layers"} role="tab" aria-selected={viewMode === "layers"} onClick={() => onViewModeChange("layers")}>
          {t("graph.modeLayers")}
        </SegmentedItem>
        <SegmentedItem active={viewMode === "http"} role="tab" aria-selected={viewMode === "http"} onClick={() => onViewModeChange("http")}>
          HTTP
        </SegmentedItem>
      </SegmentedTrack>

      {viewMode === "horizon" && onLensChange && (
        <div role="group" aria-label={t("graph.lensAria")} className="hidden md:inline-flex items-center gap-1">
          {(["work", "architecture"] as const).map((lensKey) => (
            <button
              key={lensKey}
              type="button"
              aria-pressed={effectiveLens === lensKey}
              onClick={() => onLensChange(lensKey)}
              className={cn(
                "inline-flex h-6 items-center rounded-full border px-2.5 text-[11px] font-medium transition-colors cursor-pointer whitespace-nowrap",
                effectiveLens === lensKey
                  ? "border-border-strong bg-surface text-foreground shadow-[0_1px_2px_oklch(0_0_0/5%)]"
                  : "border-transparent bg-surface-subtle/60 text-muted-foreground hover:border-border-subtle hover:text-foreground",
              )}
            >
              {lensKey === "work" ? t("graph.lensWork") : t("graph.lensArchitecture")}
            </button>
          ))}
        </div>
      )}
    </>
  );
}

export function GraphOverlayHeader(p: {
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
      framed={!p.embedded}
      onClick={(e) => e.stopPropagation()}
      icon={<Network className="size-4 text-l2-fg" />}
      title={t("graph.title")}
      meta={
        p.viewMode !== "http" && (
          <>
            <span className="font-mono text-[11px] text-muted-foreground">
              {p.nodeCount} · {p.edgeCount}
              {p.hiddenArchiveCount > 0 ? t("graph.hiddenArchive", { count: p.hiddenArchiveCount }) : ""}
            </span>
            {p.adrCoverage && (
              <GraphAdrCoverageBadge coverage={p.adrCoverage} spotlightOpen={p.adrSpotlightOpen ?? false} onToggleSpotlight={p.onToggleAdrSpotlight} />
            )}
          </>
        )
      }
      hint={p.viewMode === "http" ? t("graph.hintHttp") : t("graph.hintDefault")}
      tabs={
        <GraphModeControls viewMode={p.viewMode} hasWavesData={p.hasWavesData} effectiveLens={p.effectiveLens} onViewModeChange={p.onViewModeChange} onLensChange={p.onLensChange} />
      }
      actions={
        p.viewMode !== "waves" && p.viewMode !== "http" ? (
          <GraphZoomControls zoom={p.zoom} zoomMin={p.zoomMin} zoomMax={p.zoomMax} onZoomOut={p.onZoomOut} onZoomIn={p.onZoomIn} onResetOrFit={p.onResetOrFit} onFit={p.onFit} />
        ) : undefined
      }
      onClose={p.onClose}
    />
  );
}

export function GraphOverlayLegendFooter({ embedded, viewMode }: { embedded: boolean; viewMode: GraphViewMode }) {
  const t = useT();
  return (
    <footer
      onClick={(e) => e.stopPropagation()}
      className={cn(
        "shrink-0 flex flex-wrap items-center justify-between gap-2 text-[11px] text-muted-foreground",
        embedded ? "desk-glass-island mx-auto mt-1 rounded-2xl px-4 py-1.5" : "border-t border-border-subtle px-5 py-2.5",
      )}
    >
      <div className="flex flex-wrap items-center gap-3.5">
        <span className="inline-flex items-center gap-1.5"><span className="size-2 rounded-xs bg-c4-bar" /> {t("graph.legendC4")}</span>
        <span className="inline-flex items-center gap-1.5"><span className="size-2 rounded-full bg-l2-bar" /> ADR / OpenSpec</span>
        <span className="inline-flex items-center gap-1.5"><span className="size-2 rounded-full bg-l1-bar" /> {t("nav.diff")}</span>
        <span className="inline-flex items-center gap-1.5"><span className="size-2 rounded-full bg-muted-foreground/75" /> {t("graph.legendTask")}</span>
        <span className="inline-flex items-center gap-1.5"><span className="size-2 rounded-full bg-danger-fg" /> {t("graph.legendDiscrepancy")}</span>
        <span className="inline-flex items-center gap-1.5"><span className="inline-block h-[2px] w-4 rounded-full bg-info-fg/80" /> {t("graph.legendTrail")}</span>
      </div>
      <span className="font-mono text-[10.5px]">
        {viewMode === "horizon" ? t("graph.footerHorizon") : viewMode === "waves" ? t("graph.footerWaves") : t("graph.footerLayers")}
      </span>
    </footer>
  );
}
