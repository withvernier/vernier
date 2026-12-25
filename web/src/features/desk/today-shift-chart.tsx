import * as React from "react";
import { Check, Copy, GitCommitHorizontal, GitMerge, Sparkles } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
import {
  formatClockHM,
  formatClockHMS,
  sampleAtTimestamp,
  type ActivityRangePreset,
  type ActivityTimelineInput,
  type ActivityTimelineModel,
  type TimelineBucket,
  type TimestampSample,
} from "@/lib/activity-timeline";
import { useT } from "@/lib/i18n";

const DEFAULT_SVG_W = 880;
const SVG_H = 228;
const PAD_L = 40;
const PAD_R = 40;
const PLOT_PAD_X = 28;
const PAD_T = 18;
const PAD_B = 30;
const PLOT_H = SVG_H - PAD_T - PAD_B;
const GRID_LEVELS = [0, 0.25, 0.5, 0.75, 1];

export function mapPointerToTimelineTs(params: {
  clientX: number;
  rect: { left: number; width: number; height: number };
  svgWidth: number;
  svgHeight?: number;
  padLeft?: number;
  padRight?: number;
  from: number;
  to: number;
}): number {
  const { clientX, rect, svgWidth, from, to } = params;
  const svgHeight = params.svgHeight ?? SVG_H;
  const padLeft = params.padLeft ?? PAD_L;
  const padRight = params.padRight ?? PAD_R;
  const plotWidth = Math.max(1, svgWidth - padLeft - padRight);
  const span = Math.max(1, to - from);
  if (rect.width <= 0) return from;
  // Account for SVG xMidYMid meet letterboxing when container aspect differs from viewBox.
  const scale = rect.height > 0 ? Math.min(rect.width / svgWidth, rect.height / svgHeight) : rect.width / svgWidth;
  const renderedWidth = svgWidth * scale;
  const offsetX = (rect.width - renderedWidth) / 2;
  const svgX = scale > 0 ? (clientX - rect.left - offsetX) / scale : 0;
  const ratio = Math.max(0, Math.min(1, (svgX - padLeft) / plotWidth));
  return Math.round(from + ratio * span);
}

function buildStepPaths(
  buckets: readonly TimelineBucket[],
  from: number,
  span: number,
  maxVal: number,
  plotWidth: number,
  getValue: (b: TimelineBucket) => number,
): { linePath: string; areaPath: string } {
  if (buckets.length === 0) return { linePath: "", areaPath: "" };
  const safeMax = Math.max(1, maxVal);
  const toX = (ts: number) => PLOT_PAD_X + ((ts - from) / span) * plotWidth;
  const toY = (v: number) => PAD_T + PLOT_H - (Math.min(v, safeMax) / safeMax) * PLOT_H;
  const baseY = PAD_T + PLOT_H;

  const lineParts: string[] = [];
  const areaParts: string[] = [];
  for (let i = 0; i < buckets.length; i += 1) {
    const b = buckets[i];
    const x0 = toX(b.ts).toFixed(1);
    const x1 = toX(b.endTs).toFixed(1);
    const y = toY(getValue(b)).toFixed(1);
    if (i === 0) {
      lineParts.push(`M ${x0} ${y} H ${x1}`);
      areaParts.push(`M ${x0} ${baseY} V ${y} H ${x1}`);
    } else {
      lineParts.push(`V ${y} H ${x1}`);
      areaParts.push(`V ${y} H ${x1}`);
    }
  }
  areaParts.push(`V ${baseY} Z`);
  return { linePath: lineParts.join(" "), areaPath: areaParts.join(" ") };
}

function buildAxisTicks(from: number, to: number, count = 6): number[] {
  const span = Math.max(1, to - from);
  return Array.from({ length: count }, (_, i) => Math.round(from + (span * i) / (count - 1)));
}

function useContainerWidth(ref: React.RefObject<HTMLDivElement | null>, fallback: number): number {
  const [width, setWidth] = React.useState(fallback);
  React.useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const apply = (raw: number) => {
      const next = Math.round(raw);
      if (next >= 200) setWidth((cur) => (cur === next ? cur : next));
    };
    const sync = () => apply(el.clientWidth || el.getBoundingClientRect().width);
    sync();
    const raf = typeof requestAnimationFrame === "function" ? requestAnimationFrame(sync) : 0;
    const obs = typeof ResizeObserver !== "undefined"
      ? new ResizeObserver((entries) => {
          const w = entries[0]?.contentRect?.width;
          if (typeof w === "number" && w > 0) apply(w);
          else sync();
        })
      : null;
    obs?.observe(el);
    window.addEventListener("resize", sync);
    return () => {
      if (raf && typeof cancelAnimationFrame === "function") cancelAnimationFrame(raf);
      obs?.disconnect();
      window.removeEventListener("resize", sync);
    };
  }, [ref]);
  return width;
}

function resolveSvgClientX(
  svg: SVGSVGElement,
  clientX: number,
  svgW: number,
  plotW: number,
  from: number,
  to: number,
): number {
  const span = Math.max(1, to - from);
  const ctm = svg.getScreenCTM?.();
  if (ctm && typeof svg.createSVGPoint === "function") {
    const pt = svg.createSVGPoint();
    pt.x = clientX;
    pt.y = 0;
    const svgX = pt.matrixTransform(ctm.inverse()).x;
    const ratio = Math.max(0, Math.min(1, (svgX - PLOT_PAD_X) / plotW));
    return Math.round(from + ratio * span);
  }
  return mapPointerToTimelineTs({
    clientX,
    rect: svg.getBoundingClientRect(),
    svgWidth: svgW,
    svgHeight: SVG_H,
    padLeft: PLOT_PAD_X,
    padRight: PLOT_PAD_X,
    from,
    to,
  });
}

function ShiftSvgPlot(props: {
  model: ActivityTimelineModel;
  sample: TimestampSample;
  onScrubTs: (ts: number) => void;
}) {
  const { model, sample, onScrubTs } = props;
  const tr = useT();
  const gradientId = React.useId();
  const agentsFillId = `${gradientId}-agents`;
  const commitsFillId = `${gradientId}-commits`;
  const containerRef = React.useRef<HTMLDivElement | null>(null);
  const svgRef = React.useRef<SVGSVGElement | null>(null);
  const draggingRef = React.useRef(false);
  const svgW = useContainerWidth(containerRef, DEFAULT_SVG_W);

  const plotW = Math.max(1, svgW - PLOT_PAD_X * 2);
  const span = Math.max(1, model.to - model.from);
  const agentScale = Math.max(1, model.maxAgents);
  const commitScale = Math.max(1, model.maxCommits10m);
  const tickCount = svgW < 520 ? 4 : svgW > 1100 ? 8 : 6;

  const paths = React.useMemo(
    () => ({
      agents: buildStepPaths(model.buckets, model.from, span, agentScale, plotW, (b) => b.concurrentAgents),
      commits: buildStepPaths(model.buckets, model.from, span, commitScale, plotW, (b) => b.commitsWindow10m),
      xTicks: buildAxisTicks(model.from, model.to, tickCount),
    }),
    [model.buckets, model.from, model.to, span, agentScale, commitScale, plotW, tickCount],
  );

  const cursorX = PLOT_PAD_X + ((sample.ts - model.from) / span) * plotW;
  const cursorAgentY = PAD_T + PLOT_H - (Math.min(sample.concurrentAgents, agentScale) / agentScale) * PLOT_H;
  const cursorCommitY = PAD_T + PLOT_H - (Math.min(sample.commitsWindow10m, commitScale) / commitScale) * PLOT_H;
  const peakX =
    model.kpi.peakTs !== null && model.kpi.peakTs >= model.from && model.kpi.peakTs <= model.to
      ? PLOT_PAD_X + ((model.kpi.peakTs - model.from) / span) * plotW
      : null;
  const peakY =
    model.kpi.peakConcurrency > 0
      ? PAD_T + PLOT_H - (Math.min(model.kpi.peakConcurrency, agentScale) / agentScale) * PLOT_H
      : null;

  const scrubClientX = (clientX: number) => {
    const svg = svgRef.current;
    if (!svg) return;
    onScrubTs(resolveSvgClientX(svg, clientX, svgW, plotW, model.from, model.to));
  };

  return (
    <div ref={containerRef} className="relative w-full select-none">
      <svg
        ref={svgRef}
        viewBox={`0 0 ${svgW} ${SVG_H}`}
        role="img"
        aria-label={tr("today.shift.chartTitle")}
        onPointerDown={(e) => { draggingRef.current = true; e.currentTarget.setPointerCapture?.(e.pointerId); scrubClientX(e.clientX); }}
        onPointerMove={(e) => { if (draggingRef.current) scrubClientX(e.clientX); }}
        onPointerUp={(e) => { draggingRef.current = false; e.currentTarget.releasePointerCapture?.(e.pointerId); }}
        onPointerCancel={(e) => { draggingRef.current = false; e.currentTarget.releasePointerCapture?.(e.pointerId); }}
        className="block h-[228px] w-full touch-none cursor-crosshair overflow-visible"
      >
        <defs>
          <linearGradient id={agentsFillId} x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor="var(--l4-bar)" stopOpacity="0.28" />
            <stop offset="100%" stopColor="var(--l4-bar)" stopOpacity="0.02" />
          </linearGradient>
          <linearGradient id={commitsFillId} x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor="var(--l3-bar)" stopOpacity="0.22" />
            <stop offset="100%" stopColor="var(--l3-bar)" stopOpacity="0.02" />
          </linearGradient>
        </defs>
        {GRID_LEVELS.map((ratio) => {
          const y = PAD_T + PLOT_H * (1 - ratio);
          return (
            <g key={ratio}>
              <line x1={PLOT_PAD_X} x2={svgW - PLOT_PAD_X} y1={y} y2={y} stroke="currentColor" strokeOpacity={ratio === 0 ? 0.18 : 0.08} strokeDasharray={ratio === 0 ? undefined : "3 4"} />
              <text x={PLOT_PAD_X - 6} y={y + 3} textAnchor="end" className="fill-l4-fg font-mono text-[10px]">{Math.round(agentScale * ratio)}</text>
              <text x={svgW - PLOT_PAD_X + 6} y={y + 3} textAnchor="start" className="fill-l3-fg font-mono text-[10px]">{Math.round(commitScale * ratio)}</text>
            </g>
          );
        })}
        {paths.xTicks.map((tickTs, idx) => (
          <text key={`${tickTs}-${idx}`} x={PLOT_PAD_X + ((tickTs - model.from) / span) * plotW} y={SVG_H - 8} textAnchor={idx === 0 ? "start" : idx === paths.xTicks.length - 1 ? "end" : "middle"} className="fill-muted-foreground font-mono text-[10px]">
            {formatClockHM(tickTs)}
          </text>
        ))}
        {paths.commits.areaPath && <path d={paths.commits.areaPath} fill={`url(#${commitsFillId})`} />}
        {paths.agents.areaPath && <path d={paths.agents.areaPath} fill={`url(#${agentsFillId})`} />}
        {paths.commits.linePath && <path d={paths.commits.linePath} fill="none" stroke="var(--l3-bar)" strokeWidth="1.75" strokeLinejoin="round" />}
        {paths.agents.linePath && <path d={paths.agents.linePath} fill="none" stroke="var(--l4-bar)" strokeWidth="2.1" strokeLinejoin="round" />}
        {peakX !== null && peakY !== null && (
          <g>
            <circle cx={peakX} cy={peakY} r="4.5" fill="var(--l4-bar)" fillOpacity="0.22" />
            <circle cx={peakX} cy={peakY} r="2.5" fill="var(--l4-bar)" />
          </g>
        )}
        <line x1={cursorX} x2={cursorX} y1={PAD_T} y2={PAD_T + PLOT_H} stroke="currentColor" strokeOpacity="0.45" strokeWidth="1.25" strokeDasharray="3 3" />
        <circle cx={cursorX} cy={cursorCommitY} r="3.5" fill="var(--l3-bar)" stroke="var(--surface)" strokeWidth="1.5" />
        <circle cx={cursorX} cy={cursorAgentY} r="4" fill="var(--l4-bar)" stroke="var(--surface)" strokeWidth="1.5" />
      </svg>
    </div>
  );
}

function ShiftScrubberCard(props: {
  sample: TimestampSample;
  isLive: boolean;
  onJumpLive: () => void;
  onSelectTask: (taskKey: string) => void;
}) {
  const { sample, isLive, onJumpLive, onSelectTask } = props;
  const tr = useT();
  const [copiedSha, setCopiedSha] = React.useState<string | null>(null);
  const copyTimerRef = React.useRef<number | null>(null);

  React.useEffect(() => () => {
    if (copyTimerRef.current !== null) window.clearTimeout(copyTimerRef.current);
  }, []);

  const handleCopySha = (sha: string) => {
    if (typeof navigator !== "undefined" && navigator.clipboard?.writeText) {
      void navigator.clipboard.writeText(sha);
    }
    setCopiedSha(sha);
    if (copyTimerRef.current !== null) window.clearTimeout(copyTimerRef.current);
    copyTimerRef.current = window.setTimeout(() => {
      copyTimerRef.current = null;
      setCopiedSha((cur) => (cur === sha ? null : cur));
    }, 1400);
  };

  return (
    <div data-today-scrubber-card="true" className="mt-3 rounded-xl border border-border-subtle bg-surface-subtle/60 p-3">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border-subtle pb-2">
        <div className="flex items-center gap-2">
          <span className="font-mono text-[13px] font-semibold text-foreground">{formatClockHMS(sample.ts)}</span>
          {!isLive && (
            <Button variant="ghost" size="xs" onClick={onJumpLive} className="h-6 px-2 text-[11px]">
              {tr("today.shift.scrubberLive")}
            </Button>
          )}
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          <Badge variant="success" mono className="text-[11px]">{tr("today.shift.scrubberAgents", { count: sample.concurrentAgents })}</Badge>
          <Badge variant="warning" mono className="text-[11px]">{tr("today.shift.scrubberCommits", { count: sample.commitsWindow10m })}</Badge>
        </div>
      </div>

      <div className="mt-2.5 grid grid-cols-1 gap-3 md:grid-cols-2">
        <div className="min-w-0">
          {sample.activeRuns.length === 0 ? (
            <p className="text-[11.5px] text-muted-foreground">{tr("today.shift.scrubberNoAgents")}</p>
          ) : (
            <div className="flex flex-wrap gap-1.5">
              {sample.activeRuns.map((run) => (
                <button
                  key={run.id}
                  type="button"
                  data-today-run-task={run.task}
                  onClick={() => run.task && onSelectTask(run.task)}
                  className="inline-flex items-center gap-1.5 rounded-lg border border-l4-border bg-l4-bg px-2 py-1 text-left text-[11.5px] transition-colors hover:bg-l4-bg/80 cursor-pointer"
                >
                  <span className="font-mono font-semibold text-l4-fg">
                    {run.task}{run.part ? ` ${run.part}` : ""}
                  </span>
                  {run.holder && <span className="max-w-[110px] truncate text-[10.5px] text-muted-foreground">{run.holder}</span>}
                </button>
              ))}
            </div>
          )}
        </div>

        <div className="min-w-0">
          {sample.commits.length === 0 ? (
            <p className="text-[11.5px] text-muted-foreground">{tr("today.shift.scrubberNoCommits")}</p>
          ) : (
            <ul className="space-y-1">
              {sample.commits.slice(0, 5).map((commit) => (
                <li key={commit.sha} className="flex items-center gap-1.5 text-[11.5px] min-w-0">
                  {commit.is_merge
                    ? <GitMerge className="size-3 shrink-0 text-l3-fg" />
                    : <GitCommitHorizontal className="size-3 shrink-0 text-muted-foreground" />}
                  <button
                    type="button"
                    title={copiedSha === commit.sha ? tr("today.shift.copiedSha", { sha: commit.short_sha }) : tr("today.shift.copySha", { sha: commit.short_sha })}
                    onClick={() => handleCopySha(commit.sha)}
                    className="inline-flex shrink-0 items-center gap-1 rounded border border-border-subtle bg-surface px-1.5 py-0.5 font-mono text-[10.5px] text-foreground hover:bg-surface-hover cursor-pointer"
                  >
                    {commit.short_sha}
                    {copiedSha === commit.sha ? <Check className="size-2.5 text-l4-fg" /> : <Copy className="size-2.5 text-muted-foreground" />}
                  </button>
                  {commit.task && (
                    <button type="button" onClick={() => onSelectTask(commit.task!)} className="shrink-0 font-mono text-[10.5px] font-medium text-info-fg hover:underline cursor-pointer">
                      {commit.task}
                    </button>
                  )}
                  <span className="truncate text-muted-foreground" title={commit.subject}>{commit.subject}</span>
                </li>
              ))}
              {sample.commits.length > 5 && (
                <li className="pt-0.5">
                  <Badge variant="neutral" mono className="text-[10px]">
                    +{sample.commits.length - 5}
                  </Badge>
                </li>
              )}
            </ul>
          )}
        </div>
      </div>
    </div>
  );
}

export interface TodayShiftChartProps {
  data: ActivityTimelineInput;
  model: ActivityTimelineModel;
  preset: ActivityRangePreset;
  onSelectPreset: (preset: ActivityRangePreset) => void;
  onSelectTask: (taskKey: string) => void;
  showWindowControls?: boolean;
}

export function TodayShiftChart({
  data,
  model,
  preset,
  onSelectPreset,
  onSelectTask,
  showWindowControls = true,
}: TodayShiftChartProps) {
  const tr = useT();
  const [cursorTs, setCursorTs] = React.useState<number>(model.to);

  React.useEffect(() => {
    setCursorTs((prev) => (prev < model.from || prev > model.to ? model.to : prev));
  }, [model.from, model.to]);

  const sample = React.useMemo(() => sampleAtTimestamp(data, cursorTs), [data, cursorTs]);

  const presets: Array<{ id: ActivityRangePreset; label: string; disabled?: boolean }> = [
    { id: "1h", label: tr("today.shift.window1h") },
    { id: "6h", label: tr("today.shift.window6h") },
    { id: "12h", label: tr("today.shift.window12h") },
    { id: "24h", label: tr("today.shift.window24h") },
    { id: "peak", label: tr("today.shift.windowPeak"), disabled: model.kpi.peakTs === null },
  ];

  return (
    <section data-today-shift-chart="true" className="rounded-xl border border-border-subtle bg-surface p-4">
      <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-3 min-w-0">
          <h3 className="text-[13px] font-semibold tracking-tight text-foreground">{tr("today.shift.chartTitle")}</h3>
          <div className="flex items-center gap-3 text-[11px] text-muted-foreground">
            <span className="inline-flex items-center gap-1.5"><span className="size-2 rounded-full bg-l4-bar" />{tr("today.shift.legendAgents")}</span>
            <span className="inline-flex items-center gap-1.5"><span className="size-2 rounded-full bg-l3-bar" />{tr("today.shift.legendCommits")}</span>
          </div>
        </div>
        {showWindowControls && (
          <SegmentedTrack role="group" aria-label={tr("today.shift.chartTitle")}>
            {presets.map((item) => {
              const isActive = preset === item.id;
              return (
                <SegmentedItem
                  key={item.id}
                  active={isActive}
                  aria-pressed={isActive}
                  disabled={item.disabled}
                  data-today-window-preset={item.id}
                  onClick={() => onSelectPreset(item.id)}
                  className="gap-1 px-2 text-[11px]"
                >
                  {item.id === "peak" && <Sparkles className="size-3 text-l4-fg" />}
                  {item.label}
                </SegmentedItem>
              );
            })}
          </SegmentedTrack>
        )}
      </div>

      <ShiftSvgPlot model={model} sample={sample} onScrubTs={setCursorTs} />

      <div className="mt-1.5 px-[28px]">
        <input
          type="range"
          min={model.from}
          max={model.to}
          step={1}
          value={sample.ts}
          aria-label={tr("today.shift.scrubberAria")}
          data-today-scrubber="true"
          onChange={(e) => setCursorTs(Number(e.target.value))}
          className="block h-1.5 w-full cursor-pointer accent-[var(--l4-bar)]"
        />
      </div>

      <ShiftScrubberCard sample={sample} isLive={sample.ts >= model.to} onJumpLive={() => setCursorTs(model.to)} onSelectTask={onSelectTask} />
    </section>
  );
}
