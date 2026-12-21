import { AlertTriangle, CalendarClock, RefreshCw } from "lucide-react";
import { motion } from "motion/react";
import * as React from "react";
import { useGetActivityTimeline } from "@/api/generated/desk";
import type { ActivityTimelineOversight } from "@/api/generated/model/activityTimelineOversight";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { OverlayHeader } from "@/components/ui/overlay-shell";
import {
  type ActivityFrictionInput,
  type ActivityRangePreset,
  type ActivityTimelineInput,
  type ActivityTimelineKPI,
  type ActivityWindowKey,
  buildActivityTimeline,
  formatClockHM,
  formatClockHMS,
  type HourlyDeliveryRow,
} from "@/lib/activity-timeline";
import { useT } from "@/lib/i18n";
import { OVERLAY_PANEL_VARIANTS } from "@/lib/motion";
import { ScrollFade } from "@/lib/use-scroll-fade";
import { TodayShiftChart } from "./today-shift-chart";
import { TodayShiftOversight } from "./today-shift-oversight";

export interface TodayShiftOverlayProps {
  isLive: boolean;
  onClose: () => void;
  onOpenEntity: (code: string) => void;
}

const DEMO_ANCHOR_TS = 1_745_000_000;

const DEMO_OVERSIGHT: ActivityTimelineOversight = {
  decisions_total: 5,
  approved_count: 4,
  interventions_count: 1,
  intervention_rate: 0.2,
  median_review_sec: 48,
  fast_streak_max: 1,
  rubber_stamp_risk: "low",
  cooldown_recommended: false,
};

function buildDemoTimeline(windowKey: ActivityWindowKey): ActivityTimelineInput {
  const spanSec =
    windowKey === "1h" ? 3600 : windowKey === "6h" ? 6 * 3600 : windowKey === "24h" ? 24 * 3600 : 12 * 3600;
  const to = DEMO_ANCHOR_TS;
  const from = to - spanSec;
  const waveStart = to - Math.min(spanSec - 300, 3 * 3600);
  return {
    window: windowKey,
    from,
    to,
    now: to,
    runs: [
      { id: "demo-1", task: "VRN-768", part: "R1", holder: "codex-1", status: "submitted", start_ts: waveStart, end_ts: waveStart + 2400 },
      { id: "demo-2", task: "VRN-771", part: "R1", holder: "claude-1", status: "submitted", start_ts: waveStart + 600, end_ts: waveStart + 3300 },
      { id: "demo-3", task: "VRN-775", part: "R1", holder: "agy-1", status: "running", start_ts: waveStart + 1200, end_ts: null },
    ],
    commits: [
      { sha: "a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2", short_sha: "a1b2c3d", ts: waveStart + 2500, is_merge: false, subject: "feat(desk): VRN-768 timeline endpoint", task: "VRN-768" },
      { sha: "b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3", short_sha: "b2c3d4e", ts: waveStart + 2650, is_merge: true, subject: "Merge branch 'feat/vrn-768-r1' into main", task: "VRN-768" },
      { sha: "c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4", short_sha: "c3d4e5f", ts: waveStart + 3400, is_merge: false, subject: "feat(web): VRN-771 shift scrubber", task: "VRN-771" },
    ],
    friction: {
      returns: 1,
      failed_runs: 0,
      test_guard_fails: 0,
      pending_reviews: 1,
      waivers: 0,
      total_events: 2,
      items: [
        { kind: "return", task: "VRN-768", part: "R1", summary: "Expand unit coverage for window clamping", ts: waveStart + 1800 },
        { kind: "pending_review", task: "VRN-775", part: "R1", summary: "pending_review", ts: to - 300 },
      ],
    },
  };
}

function formatDuration(minutes: number, tr: ReturnType<typeof useT>): string {
  const rounded = Math.max(0, Math.round(minutes));
  const hours = Math.floor(rounded / 60);
  const mins = rounded % 60;
  return hours > 0
    ? tr("today.shift.durationHm", { hours, minutes: mins })
    : tr("today.shift.durationM", { minutes: mins });
}

function KpiCard({ label, value, sub }: { label: string; value: string; sub?: string }) {
  return (
    <div className="rounded-xl border border-border-subtle bg-surface/90 px-3.5 py-2.5">
      <div className="text-[11px] font-medium text-muted-foreground">{label}</div>
      <div className="mt-1 font-mono text-[18px] font-semibold tracking-tight text-foreground">{value}</div>
      {sub && <div className="mt-0.5 truncate text-[11px] text-muted-foreground">{sub}</div>}
    </div>
  );
}

function ShiftKpiRow({ kpi }: { kpi: ActivityTimelineKPI }) {
  const tr = useT();
  return (
    <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-3 lg:grid-cols-5">
      <KpiCard label={tr("today.shift.kpiWallTime")} value={formatDuration(kpi.wallMinutes, tr)} />
      <KpiCard label={tr("today.shift.kpiAgentTime")} value={formatDuration(kpi.agentMinutes, tr)} />
      <KpiCard label={tr("today.shift.kpiParallelism")} value={`${kpi.effectiveParallelism.toFixed(2)}x`} />
      <KpiCard
        label={tr("today.shift.kpiPeak")}
        value={`${kpi.peakConcurrency}`}
        sub={kpi.peakTs !== null ? tr("today.shift.kpiPeakAt", { time: formatClockHMS(kpi.peakTs) }) : undefined}
      />
      <KpiCard
        label={tr("today.shift.kpiCommits")}
        value={`${kpi.totalCommits}`}
        sub={tr("today.shift.kpiCommitsSplit", { nonMerge: kpi.nonMergeCommits, merge: kpi.mergeCommits })}
      />
    </div>
  );
}

function HourlyDeliveryCard(props: { rows: readonly HourlyDeliveryRow[]; onSelectTask: (code: string) => void }) {
  const { rows, onSelectTask } = props;
  const tr = useT();
  return (
    <section data-today-hourly-table="true" className="rounded-2xl border border-border-subtle bg-surface/90 p-4">
      <h3 className="mb-3 text-[13.5px] font-semibold tracking-tight text-foreground">{tr("today.shift.hourlyTitle")}</h3>
      {rows.length === 0 ? (
        <p className="text-[12px] text-muted-foreground">{tr("today.shift.hourlyEmpty")}</p>
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full border-collapse text-left text-[12px]">
            <thead>
              <tr className="border-b border-border-subtle text-[11px] text-muted-foreground">
                <th className="py-1.5 pr-3 font-medium">{tr("today.shift.hourlyColHour")}</th>
                <th className="py-1.5 px-2 font-medium text-right">{tr("today.shift.hourlyColTotal")}</th>
                <th className="py-1.5 px-2 font-medium text-right">{tr("today.shift.hourlyColRegular")}</th>
                <th className="py-1.5 px-2 font-medium text-right">{tr("today.shift.hourlyColMerge")}</th>
                <th className="py-1.5 pl-3 font-medium">{tr("today.shift.hourlyColContent")}</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-border-subtle/60">
              {rows.map((row) => (
                <tr key={row.hourStartTs} className="align-top">
                  <td className="py-2 pr-3 font-mono text-[11.5px] text-foreground whitespace-nowrap">{row.label}</td>
                  <td className="py-2 px-2 text-right font-mono font-semibold text-foreground">{row.total}</td>
                  <td className="py-2 px-2 text-right font-mono text-muted-foreground">{row.nonMerge}</td>
                  <td className="py-2 px-2 text-right font-mono text-l3-fg">{row.merge}</td>
                  <td className="py-2 pl-3">
                    {row.tasks.length > 0 && (
                      <div className="mb-1 flex flex-wrap gap-1">
                        {row.tasks.map((taskKey) => (
                          <button
                            key={taskKey}
                            type="button"
                            onClick={() => onSelectTask(taskKey)}
                            className="rounded border border-border-subtle bg-surface-subtle px-1.5 py-0 font-mono text-[10.5px] font-medium text-info-fg hover:bg-surface-hover cursor-pointer"
                          >
                            {taskKey}
                          </button>
                        ))}
                      </div>
                    )}
                    {row.highlights.length > 0 && (
                      <div className="line-clamp-2 text-[11.5px] text-muted-foreground">{row.highlights.join(" · ")}</div>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}

function frictionBadgeVariant(kind: string): "danger" | "warning" | "info" | "neutral" {
  if (kind === "failed_run" || kind === "test_guard") return "danger";
  if (kind === "return" || kind === "waiver") return "warning";
  if (kind === "pending_review") return "info";
  return "neutral";
}

function ShiftFrictionCard(props: { friction: ActivityFrictionInput; onSelectTask: (code: string) => void }) {
  const { friction, onSelectTask } = props;
  const tr = useT();
  const labelFor = (kind: string) => {
    switch (kind) {
      case "return": return tr("today.shift.frictionReturns");
      case "failed_run": return tr("today.shift.frictionFailedRuns");
      case "test_guard": return tr("today.shift.frictionTestGuard");
      case "waiver": return tr("today.shift.frictionWaivers");
      case "pending_review": return tr("today.shift.frictionPendingReviews");
      default: return kind;
    }
  };
  const counters = [
    { label: tr("today.shift.frictionReturns"), value: friction.returns },
    { label: tr("today.shift.frictionFailedRuns"), value: friction.failed_runs },
    { label: tr("today.shift.frictionTestGuard"), value: friction.test_guard_fails },
    { label: tr("today.shift.frictionPendingReviews"), value: friction.pending_reviews },
  ];

  return (
    <section data-today-friction-card="true" className="rounded-2xl border border-border-subtle bg-surface/90 p-4">
      <div className="mb-3 flex items-center justify-between gap-2">
        <h3 className="text-[13.5px] font-semibold tracking-tight text-foreground">{tr("today.shift.frictionTitle")}</h3>
        <Badge variant={friction.total_events > 0 ? "warning" : "success"} mono className="text-[11px]">{friction.total_events}</Badge>
      </div>
      <div className="grid grid-cols-2 gap-2 text-[11.5px]">
        {counters.map((c) => (
          <div key={c.label} className="flex items-center justify-between rounded-lg border border-border-subtle bg-surface-subtle/60 px-2.5 py-1.5">
            <span className="text-muted-foreground">{c.label}</span>
            <span className="font-mono font-semibold text-foreground">{c.value}</span>
          </div>
        ))}
      </div>
      {friction.waivers > 0 && (
        <div className="mt-2 flex items-center justify-between rounded-lg border border-border-subtle bg-surface-subtle/60 px-2.5 py-1.5 text-[11.5px]">
          <span className="text-muted-foreground">{tr("today.shift.frictionWaivers")}</span>
          <span className="font-mono font-semibold text-foreground">{friction.waivers}</span>
        </div>
      )}
      {friction.items.length === 0 ? (
        <p className="mt-3 text-[12px] text-muted-foreground">{tr("today.shift.frictionClean")}</p>
      ) : (
        <ul className="mt-3 space-y-1.5">
          {friction.items.slice(0, 8).map((item, idx) => (
            <li key={`${item.kind}-${item.task}-${item.ts}-${idx}`} className="flex items-start justify-between gap-2 rounded-lg border border-border-subtle/70 bg-surface-subtle/40 px-2.5 py-1.5 text-[11.5px]">
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-1.5">
                  <Badge variant={frictionBadgeVariant(item.kind)} className="text-[10px]">{labelFor(item.kind)}</Badge>
                  {item.task && (
                    <button type="button" onClick={() => onSelectTask(item.task)} className="font-mono text-[11px] font-semibold text-info-fg hover:underline cursor-pointer">
                      {item.task}{item.part ? ` ${item.part}` : ""}
                    </button>
                  )}
                </div>
                {item.summary && item.summary !== item.kind && (
                  <div className="mt-0.5 line-clamp-2 text-[11px] text-muted-foreground">{item.summary}</div>
                )}
              </div>
              <span className="shrink-0 font-mono text-[10.5px] text-muted-foreground">{formatClockHM(item.ts)}</span>
            </li>
          ))}
          {friction.items.length > 8 && (
            <li className="pt-0.5">
              <Badge variant="neutral" mono className="text-[10px]">
                +{friction.items.length - 8}
              </Badge>
            </li>
          )}
        </ul>
      )}
    </section>
  );
}

export function TodayShiftOverlay({ isLive, onClose, onOpenEntity }: TodayShiftOverlayProps) {
  const tr = useT();
  const [windowKey, setWindowKey] = React.useState<ActivityWindowKey>("12h");
  const [preset, setPreset] = React.useState<ActivityRangePreset>("12h");

  const query = useGetActivityTimeline(
    { window: windowKey },
    { query: { enabled: isLive, staleTime: 10_000, refetchInterval: isLive ? 30_000 : false } },
  );

  const normalizedData = React.useMemo<ActivityTimelineInput | null>(() => {
    if (!isLive) return buildDemoTimeline(windowKey);
    if (!query.data) return null;
    return {
      window: query.data.window,
      from: query.data.from,
      to: query.data.to,
      now: query.data.now,
      runs: query.data.runs ?? [],
      commits: query.data.commits ?? [],
      friction: { ...query.data.friction, items: query.data.friction.items ?? [] },
    };
  }, [isLive, query.data, windowKey]);

  const oversight = React.useMemo<ActivityTimelineOversight | undefined>(
    () => (isLive ? query.data?.oversight : DEMO_OVERSIGHT),
    [isLive, query.data?.oversight],
  );

  const fullModel = React.useMemo(() => (normalizedData ? buildActivityTimeline(normalizedData) : null), [normalizedData]);
  const displayModel = React.useMemo(() => {
    if (!normalizedData || !fullModel) return null;
    if (preset === "peak" && fullModel.kpi.peakWindowFrom !== null && fullModel.kpi.peakWindowTo !== null) {
      return buildActivityTimeline(normalizedData, undefined, { from: fullModel.kpi.peakWindowFrom, to: fullModel.kpi.peakWindowTo });
    }
    return fullModel;
  }, [normalizedData, fullModel, preset]);

  const handleSelectPreset = (next: ActivityRangePreset) => {
    setPreset(next);
    if (next !== "peak") setWindowKey(next);
  };
  const handleSelectTask = React.useCallback((taskKey: string) => {
    const clean = taskKey.trim();
    if (!clean) return;
    onClose();
    onOpenEntity(clean);
  }, [onClose, onOpenEntity]);

  const isEmptyShift = isLive && normalizedData !== null && normalizedData.runs.length === 0 && normalizedData.commits.length === 0;

  return (
    <motion.div
      key="overlay-today" role="dialog" aria-modal="true" aria-label={tr("today.shift.title")} data-today-shift-overlay="true"
      variants={OVERLAY_PANEL_VARIANTS} initial="hidden" animate="visible" exit="exit" onClick={(e) => e.stopPropagation()}
      className="flex h-full w-full max-w-[1600px] flex-col overflow-hidden"
    >
      <OverlayHeader
        icon={<CalendarClock className="size-4 text-l4-fg" />}
        title={tr("today.shift.title")}
        meta={!isLive
          ? <Badge variant="neutral" className="text-[10.5px]">{tr("today.shift.demoNotice")}</Badge>
          : displayModel
            ? <span className="font-mono text-[11px] text-muted-foreground">{formatClockHM(displayModel.from)}–{formatClockHM(displayModel.to)}</span>
            : null}
        hint={tr("today.shift.hint")}
        actions={isLive ? (
          <Button variant="ghost" size="xs" onClick={() => void query.refetch()} disabled={query.isFetching}>
            <RefreshCw className={`size-3.5 ${query.isFetching ? "animate-spin" : ""}`} />
            {tr("today.shift.refresh")}
          </Button>
        ) : null}
        onClose={onClose}
      />

      <ScrollFade className="min-h-0 flex-1 overflow-y-auto no-scrollbar px-1 py-1 pb-8">
        {isLive && query.isLoading && !normalizedData ? (
          <div className="flex min-h-[260px] items-center justify-center rounded-2xl border border-border-subtle bg-surface/80 text-[12.5px] text-muted-foreground">
            {tr("today.shift.loading")}
          </div>
        ) : isLive && query.isError && !normalizedData ? (
          <div className="flex min-h-[220px] flex-col items-center justify-center gap-3 rounded-2xl border border-danger-border bg-surface/90 p-6 text-center">
            <AlertTriangle className="size-5 text-danger-fg" />
            <div className="text-[13.5px] font-medium text-foreground">{tr("today.shift.errorTitle")}</div>
            <Button variant="outline" size="xs" onClick={() => void query.refetch()}>{tr("today.shift.retry")}</Button>
          </div>
        ) : normalizedData && displayModel ? (
          <div className="space-y-4">
            <ShiftKpiRow kpi={displayModel.kpi} />
            <TodayShiftChart data={normalizedData} model={displayModel} preset={preset} onSelectPreset={handleSelectPreset} onSelectTask={handleSelectTask} />
            <TodayShiftOversight oversight={oversight} />
            {isEmptyShift && (
              <div className="rounded-2xl border border-border-subtle bg-surface/85 px-5 py-6 text-center">
                <div className="text-[13.5px] font-semibold text-foreground">{tr("today.shift.emptyTitle")}</div>
                <p className="mt-1 text-[12px] text-muted-foreground">{tr("today.shift.emptyDesc")}</p>
              </div>
            )}
            <div className="grid grid-cols-1 gap-4 lg:grid-cols-[minmax(0,1.65fr)_minmax(0,1fr)]">
              <HourlyDeliveryCard rows={displayModel.hourlyRows} onSelectTask={handleSelectTask} />
              <ShiftFrictionCard friction={normalizedData.friction} onSelectTask={handleSelectTask} />
            </div>
          </div>
        ) : null}
      </ScrollFade>
    </motion.div>
  );
}
