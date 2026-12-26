import { useQueryClient } from "@tanstack/react-query";
import { AlertTriangle, CalendarClock, MessageSquare, RefreshCw, Sparkles } from "lucide-react";
import * as React from "react";
import type { WaveEconomicsReport } from "@/api/desk/types";
import {
  getGetOptimizationMetricsQueryKey,
  useGetActivityTimeline,
  useGetOptimizationMetrics,
} from "@/api/generated/desk";
import type { RetrospectiveTaskMutation } from "@/api/desk/use-desk-mutations";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { OverlayHeader, OverlaySubBar } from "@/components/ui/overlay-shell";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
import {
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
import type { RealityGraph } from "@/lib/reality-graph";
import type { StreamEntity } from "@/lib/stream-items";
import { ScrollFade } from "@/lib/use-scroll-fade";
import { TodayShiftAgentHealth } from "./today-shift-agent-health";
import { TodayShiftChart } from "./today-shift-chart";
import { type FrictionTaskDraft, TodayShiftFriction } from "./today-shift-friction";
import {
  retrospectiveEvidenceId,
  retrospectiveJournalQueryKey,
  TodayShiftRetrospective,
  TodayShiftRetrospectiveEvidence,
} from "./today-shift-retrospective";
import { TodayShiftWaveEconomics } from "./today-shift-wave-economics";

export interface TodayShiftOverlayProps {
  isLive: boolean;
  onClose: () => void;
  onOpenEntity: (code: string) => void;
  onOpenChat?: () => void;
  entities?: readonly StreamEntity[];
  realityGraph?: RealityGraph;
  onCreateFrictionTask?: (draft: FrictionTaskDraft) => void;
  retrospectiveTask?: RetrospectiveTaskMutation;
}

const DEMO_ANCHOR_TS = 1_745_000_000;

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

function KpiCell({ label, value, sub }: { label: string; value: string; sub?: string }) {
  return (
    <div className="px-4 py-2.5">
      <div className="text-[10.5px] font-medium text-muted-foreground">{label}</div>
      <div className="mt-0.5 font-mono text-[17px] font-semibold tracking-tight text-foreground tabular-nums">
        {value}
      </div>
      {sub && <div className="mt-0.5 truncate text-[10.5px] text-muted-foreground">{sub}</div>}
    </div>
  );
}

function ShiftKpiRow({ kpi }: { kpi: ActivityTimelineKPI }) {
  const tr = useT();
  return (
    <div className="grid grid-cols-2 divide-y sm:grid-cols-3 lg:grid-cols-5 lg:divide-y-0 sm:divide-x divide-border-subtle overflow-hidden rounded-xl border border-border-subtle bg-surface">
      <KpiCell label={tr("today.shift.kpiWallTime")} value={formatDuration(kpi.wallMinutes, tr)} />
      <KpiCell label={tr("today.shift.kpiAgentTime")} value={formatDuration(kpi.agentMinutes, tr)} />
      <KpiCell label={tr("today.shift.kpiParallelism")} value={`${kpi.effectiveParallelism.toFixed(2)}x`} />
      <KpiCell
        label={tr("today.shift.kpiPeak")}
        value={`${kpi.peakConcurrency}`}
        sub={kpi.peakTs !== null ? tr("today.shift.kpiPeakAt", { time: formatClockHMS(kpi.peakTs) }) : undefined}
      />
      <KpiCell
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
    <section data-today-hourly-table="true" className="rounded-xl border border-border-subtle bg-surface p-4">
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

type ShiftSectionTab = "overview" | "health" | "retro";

function hasWaveEconomicsData(report?: WaveEconomicsReport | null): boolean {
  if (!report) return false;
  const touchpoints = Object.values(report.human_touchpoints ?? {}).reduce(
    (total, outcomes) =>
      total + Object.values(outcomes).reduce((sum, count) => sum + count, 0),
    0,
  );
  return (
    (report.coverage?.attempts ?? 0) > 0 ||
    (report.agent_compute_time ?? 0) > 0 ||
    (report.active_wall_time ?? 0) > 0 ||
    (report.rework_time ?? 0) > 0 ||
    (report.verification_time?.recorded_seconds ?? 0) > 0 ||
    (report.pipeline_waiting_time?.union_seconds ?? 0) > 0 ||
    touchpoints > 0
  );
}

function hasShiftFrictionData(
  friction: ActivityTimelineInput["friction"] | null | undefined,
  optFrictionCount: number,
): boolean {
  if (optFrictionCount > 0) return true;
  if (!friction) return false;
  return (
    (friction.total_events ?? 0) > 0 ||
    (friction.items?.length ?? 0) > 0 ||
    friction.returns > 0 ||
    friction.failed_runs > 0 ||
    friction.test_guard_fails > 0 ||
    friction.pending_reviews > 0 ||
    friction.waivers > 0
  );
}

function TodayShiftBody(props: {
  isLive: boolean;
  windowKey: ActivityWindowKey;
  isLoading: boolean;
  isError: boolean;
  onRetry: () => void;
  normalizedData: ActivityTimelineInput | null;
  displayModel: ReturnType<typeof buildActivityTimeline> | null;
  preset: ActivityRangePreset;
  onSelectPreset: (next: ActivityRangePreset) => void;
  onSelectTask: (taskKey: string) => void;
  entities?: readonly StreamEntity[];
  realityGraph?: RealityGraph;
  onCreateFrictionTask?: (draft: FrictionTaskDraft) => void;
  healthSectionRef?: React.RefObject<HTMLDivElement | null>;
}) {
  const {
    isLive, windowKey, isLoading, isError, onRetry, normalizedData, displayModel,
    preset, onSelectPreset, onSelectTask, entities, realityGraph, onCreateFrictionTask,
    healthSectionRef,
  } = props;
  const tr = useT();
  const { data: optMetrics } = useGetOptimizationMetrics(
    { window: windowKey },
    {
      query: {
        enabled: isLive && normalizedData !== null,
        retry: false,
        staleTime: 15_000,
        select: (data) => ({
          waveEconomics: data?.wave_economics,
          optFrictionCount: (data?.top_friction ?? []).filter((r) => r.events > 0).length,
        }),
      },
    },
  );
  const waveEconomics = optMetrics?.waveEconomics;
  const hasWaveEconomics = isLive && hasWaveEconomicsData(waveEconomics);
  const hasFriction = hasShiftFrictionData(normalizedData?.friction, optMetrics?.optFrictionCount ?? 0);
  const isEmptyShift =
    isLive && normalizedData !== null && normalizedData.runs.length === 0 && normalizedData.commits.length === 0;

  if (isLive && isLoading && !normalizedData) {
    return (
      <div className="flex min-h-[260px] items-center justify-center rounded-xl border border-border-subtle bg-surface text-[12.5px] text-muted-foreground">
        {tr("today.shift.loading")}
      </div>
    );
  }
  if (isLive && isError && !normalizedData) {
    return (
      <div className="flex min-h-[220px] flex-col items-center justify-center gap-3 rounded-xl border border-danger-border bg-surface p-6 text-center">
        <AlertTriangle className="size-5 text-danger-fg" />
        <div className="text-[13.5px] font-medium text-foreground">{tr("today.shift.errorTitle")}</div>
        <Button variant="outline" size="xs" onClick={onRetry}>{tr("today.shift.retry")}</Button>
      </div>
    );
  }
  if (!normalizedData || !displayModel) return null;

  return (
    <div className="space-y-4">
      <ShiftKpiRow kpi={displayModel.kpi} />
      <TodayShiftChart
        data={normalizedData}
        model={displayModel}
        preset={preset}
        showWindowControls={false}
        onSelectPreset={onSelectPreset}
        onSelectTask={onSelectTask}
      />
      {isEmptyShift && (
        <div className="rounded-xl border border-border-subtle bg-surface px-5 py-6 text-center">
          <div className="text-[13.5px] font-semibold text-foreground">{tr("today.shift.emptyTitle")}</div>
          <p className="mt-1 text-[12px] text-muted-foreground">{tr("today.shift.emptyDesc")}</p>
        </div>
      )}
      <div ref={healthSectionRef} className="space-y-4 scroll-mt-3">
        <TodayShiftAgentHealth isLive={isLive} windowKey={windowKey} />
        {hasWaveEconomics && <TodayShiftWaveEconomics report={waveEconomics} />}
      </div>
      {hasFriction ? (
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-[minmax(0,1.65fr)_minmax(0,1fr)]">
          <HourlyDeliveryCard rows={displayModel.hourlyRows} onSelectTask={onSelectTask} />
          <TodayShiftFriction
            friction={normalizedData.friction}
            isLive={isLive}
            windowKey={windowKey}
            entities={entities}
            realityGraph={realityGraph}
            onSelectTask={onSelectTask}
            onCreateFrictionTask={onCreateFrictionTask}
          />
        </div>
      ) : (
        <HourlyDeliveryCard rows={displayModel.hourlyRows} onSelectTask={onSelectTask} />
      )}
    </div>
  );
}

function TodayShiftSectionTabs({
  sectionTab,
  onSelect,
}: {
  sectionTab: ShiftSectionTab;
  onSelect: (next: ShiftSectionTab) => void;
}) {
  const tr = useT();
  const items: Array<{ id: ShiftSectionTab; label: string }> = [
    { id: "overview", label: tr("today.shift.tabOverview") },
    { id: "health", label: tr("today.shift.tabHealth") },
    { id: "retro", label: tr("today.shift.tabRetro") },
  ];
  return (
    <SegmentedTrack role="tablist" aria-label={tr("today.shift.title")}>
      {items.map((item) => (
        <SegmentedItem
          key={item.id}
          active={sectionTab === item.id}
          role="tab"
          aria-selected={sectionTab === item.id}
          onClick={() => onSelect(item.id)}
        >
          {item.label}
        </SegmentedItem>
      ))}
    </SegmentedTrack>
  );
}

function TodayShiftWindowBar({
  displayModel,
  hasPeak,
  preset,
  onSelectPreset,
}: {
  displayModel: ReturnType<typeof buildActivityTimeline> | null;
  hasPeak: boolean;
  preset: ActivityRangePreset;
  onSelectPreset: (next: ActivityRangePreset) => void;
}) {
  const tr = useT();
  const windowPresets: Array<{ id: ActivityRangePreset; label: string; disabled?: boolean }> = [
    { id: "1h", label: tr("today.shift.window1h") },
    { id: "6h", label: tr("today.shift.window6h") },
    { id: "12h", label: tr("today.shift.window12h") },
    { id: "24h", label: tr("today.shift.window24h") },
    { id: "peak", label: tr("today.shift.windowPeak"), disabled: !hasPeak },
  ];
  return (
    <OverlaySubBar>
      <span className="text-[11.5px] text-muted-foreground">
        {tr("today.shift.hint")}
        {displayModel ? (
          <span className="ml-2 font-mono text-[11px] text-foreground-secondary tabular-nums">
            {formatClockHM(displayModel.from)}–{formatClockHM(displayModel.to)}
          </span>
        ) : null}
      </span>
      <SegmentedTrack role="group" aria-label={tr("today.shift.chartTitle")}>
        {windowPresets.map((item) => {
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
    </OverlaySubBar>
  );
}

function useTodayShiftData(isLive: boolean, windowKey: ActivityWindowKey, preset: ActivityRangePreset) {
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

  const fullModel = React.useMemo(
    () => (normalizedData ? buildActivityTimeline(normalizedData) : null),
    [normalizedData],
  );
  const displayModel = React.useMemo(() => {
    if (!normalizedData || !fullModel) return null;
    if (preset === "peak" && fullModel.kpi.peakWindowFrom !== null && fullModel.kpi.peakWindowTo !== null) {
      return buildActivityTimeline(normalizedData, undefined, {
        from: fullModel.kpi.peakWindowFrom,
        to: fullModel.kpi.peakWindowTo,
      });
    }
    return fullModel;
  }, [normalizedData, fullModel, preset]);

  return { query, normalizedData, fullModel, displayModel };
}

function TodayShiftHeaderActions(props: {
  isLive: boolean; isFetching: boolean; onOpenChat?: () => void; onRefresh: () => void;
}) {
  const tr = useT();
  if (!props.onOpenChat && !props.isLive) return null;
  return (
    <>
      {props.onOpenChat && (
        <Button variant="ghost" size="xs" data-today-open-chat="true" onClick={props.onOpenChat}>
          <MessageSquare className="size-3.5" />
          {tr("nav.chatAgent")}
        </Button>
      )}
      {props.isLive && (
        <Button variant="ghost" size="xs" onClick={props.onRefresh} disabled={props.isFetching}>
          <RefreshCw className={`size-3.5 ${props.isFetching ? "animate-spin" : ""}`} />
          {tr("today.shift.refresh")}
        </Button>
      )}
    </>
  );
}

function TodayShiftHeaderMeta(props: {
  isLive: boolean;
  displayModel: ReturnType<typeof buildActivityTimeline> | null;
}) {
  const tr = useT();
  if (!props.isLive) {
    return <Badge variant="neutral" className="text-[10.5px]">{tr("today.shift.demoNotice")}</Badge>;
  }
  if (!props.displayModel) return null;
  return (
    <span className="font-mono text-[11px] text-muted-foreground tabular-nums">
      {formatClockHM(props.displayModel.from)}–{formatClockHM(props.displayModel.to)}
    </span>
  );
}

export function TodayShiftOverlay(props: TodayShiftOverlayProps) {
  const { isLive, onClose, onOpenEntity, onOpenChat, entities, realityGraph, onCreateFrictionTask, retrospectiveTask } = props;
  const queryClient = useQueryClient();
  const evidenceId = retrospectiveEvidenceId();
  const tr = useT();
  const [windowKey, setWindowKey] = React.useState<ActivityWindowKey>("12h");
  const [preset, setPreset] = React.useState<ActivityRangePreset>("12h");
  const [sectionTab, setSectionTab] = React.useState<ShiftSectionTab>("overview");
  const overviewRef = React.useRef<HTMLDivElement | null>(null);
  const healthRef = React.useRef<HTMLDivElement | null>(null);
  const retroRef = React.useRef<HTMLDivElement | null>(null);

  const jumpToSection = React.useCallback((next: ShiftSectionTab) => {
    setSectionTab(next);
    const target = next === "overview" ? overviewRef.current : next === "health" ? healthRef.current : retroRef.current;
    target?.scrollIntoView({ behavior: "smooth", block: "start" });
  }, []);

  const { query, normalizedData, fullModel, displayModel } = useTodayShiftData(isLive, windowKey, preset);
  const isEmptyLiveShift = isLive && normalizedData !== null && normalizedData.runs.length === 0 && normalizedData.commits.length === 0;
  const showRetrospective = (isLive && (!isEmptyLiveShift || sectionTab === "retro")) || Boolean(evidenceId);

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
  const handleCreateFrictionTask = React.useMemo(
    () => (onCreateFrictionTask ? (draft: FrictionTaskDraft) => { onClose(); onCreateFrictionTask(draft); } : undefined),
    [onClose, onCreateFrictionTask],
  );
  const handleRefresh = () => {
    void query.refetch();
    void queryClient.invalidateQueries({ queryKey: getGetOptimizationMetricsQueryKey({ window: windowKey }) });
    void queryClient.invalidateQueries({ queryKey: retrospectiveJournalQueryKey() });
  };

  return (
    <div
      role="dialog" aria-modal="true" aria-label={tr("today.shift.title")} data-today-shift-overlay="true"
      onClick={(e) => e.stopPropagation()} className="flex h-full w-full flex-col overflow-hidden"
    >
      <OverlayHeader
        icon={<CalendarClock className="size-4 text-l4-fg" />}
        title={tr("today.shift.title")}
        meta={<TodayShiftHeaderMeta isLive={isLive} displayModel={displayModel} />}
        tabs={<TodayShiftSectionTabs sectionTab={sectionTab} onSelect={jumpToSection} />}
        actions={<TodayShiftHeaderActions isLive={isLive} isFetching={query.isFetching} onOpenChat={onOpenChat} onRefresh={handleRefresh} />}
        onClose={onClose}
      />
      <TodayShiftWindowBar
        displayModel={displayModel}
        hasPeak={Boolean(fullModel && fullModel.kpi.peakTs !== null)}
        preset={preset}
        onSelectPreset={handleSelectPreset}
      />
      <ScrollFade className="min-h-0 flex-1 overflow-y-auto no-scrollbar bg-canvas/35 p-4 sm:p-5">
        <div ref={overviewRef} className="space-y-4 scroll-mt-3">
          {evidenceId && <TodayShiftRetrospectiveEvidence id={evidenceId} isLive={isLive} />}
          <TodayShiftBody
            isLive={isLive} windowKey={windowKey} isLoading={query.isLoading} isError={query.isError}
            onRetry={() => void query.refetch()} normalizedData={normalizedData} displayModel={displayModel}
            preset={preset} onSelectPreset={handleSelectPreset} onSelectTask={handleSelectTask}
            entities={entities} realityGraph={realityGraph} onCreateFrictionTask={handleCreateFrictionTask}
            healthSectionRef={healthRef}
          />
          {showRetrospective && (
            <div ref={retroRef} className="scroll-mt-3">
              <TodayShiftRetrospective isLive={isLive} taskMutation={retrospectiveTask} />
            </div>
          )}
        </div>
      </ScrollFade>
    </div>
  );
}
