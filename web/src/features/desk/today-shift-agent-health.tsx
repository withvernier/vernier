import { QueryClient, QueryClientContext } from "@tanstack/react-query";
import { Activity, AlertTriangle, CheckCircle2, Cpu } from "lucide-react";
import * as React from "react";
import { useGetOptimizationMetrics } from "@/api/generated/desk";
import type { OptimizationMetricsResponse, RunnerEconomicsRow } from "@/api/generated/model";
import { Badge } from "@/components/ui/badge";
import type { ActivityWindowKey } from "@/lib/activity-timeline";
import { getLocale, INTL_LOCALE_BY_CODE, type Locale, useLocale, useT } from "@/lib/i18n";
import { TodayShiftExternalEpisodes } from "./today-shift-external-episodes";

const INERT_OPT_QUERY_CLIENT = new QueryClient({
  defaultOptions: {
    queries: { enabled: false, retry: false, staleTime: Number.POSITIVE_INFINITY },
  },
});

export interface AgentHealthAggregate {
  coverageStatus: string;
  coveragePct: number;
  dispatchesTotal: number;
  activeTotal: number;
  telemetryRunsTotal: number;
  blindEditsTotal: number;
  editFailLoopsTotal: number;
  contextRotTotal: number;
  rotAbortsTotal: number;
  autoCompactionsTotal: number;
  untestedRunsTotal: number;
  rows: RunnerEconomicsRow[];
}

export type AgentHealthMetricsInput = Pick<
  OptimizationMetricsResponse,
  "telemetry_coverage" | "telemetry_coverage_pct" | "runner_economics"
> & Partial<Pick<OptimizationMetricsResponse, "friction_summary">>;

export function buildDemoAgentHealthMetrics(): AgentHealthMetricsInput {
  return {
    telemetry_coverage: "complete",
    telemetry_coverage_pct: 100,
    runner_economics: [
      {
        runner_profile: "codex",
        runs: 2,
        dispatches_total: 2,
        dispatches_started: 2,
        active: 0,
        completed: 2,
        failed: 0,
        stopped: 0,
        interrupted: 0,
        telemetry_runs: 2,
        telemetry_with_tokens: 2,
        telemetry_coverage_pct: 100,
        blind_edits: 0,
        edit_fail_loops: 0,
        rot_aborts: 0,
        auto_compactions: 0,
        denied_actions: 0,
        test_runs: 2,
        untested_runs: 0,
        tokens_in: 42000,
        tokens_out: 6800,
        cached_tokens: 28000,
        thinking_tokens: 0,
        cache_hit_ratio_pct: 66.7,
        cost_usd: 0.36,
        cost_per_completed_usd: 0.18,
        avg_duration_ms: 120000,
      },
      {
        runner_profile: "claude",
        runs: 1,
        dispatches_total: 1,
        dispatches_started: 1,
        active: 1,
        completed: 0,
        failed: 0,
        stopped: 0,
        interrupted: 0,
        telemetry_runs: 1,
        telemetry_with_tokens: 1,
        telemetry_coverage_pct: 100,
        blind_edits: 0,
        edit_fail_loops: 0,
        rot_aborts: 0,
        auto_compactions: 0,
        denied_actions: 0,
        test_runs: 1,
        untested_runs: 0,
        tokens_in: 18500,
        tokens_out: 2900,
        cached_tokens: 11000,
        thinking_tokens: 0,
        cache_hit_ratio_pct: 59.5,
        cost_usd: 0.21,
        cost_per_completed_usd: 0,
        avg_duration_ms: 90000,
      },
    ],
  };
}

export function aggregateAgentHealth(
  metrics: AgentHealthMetricsInput | null | undefined,
): AgentHealthAggregate {
  const rows = Array.isArray(metrics?.runner_economics) ? metrics.runner_economics : [];
  let dispatchesTotal = 0;
  let activeTotal = 0;
  let telemetryRunsTotal = 0;
  let blindEditsTotal = 0;
  let editFailLoopsTotal = 0;
  let rotAbortsTotal = 0;
  let autoCompactionsTotal = 0;
  let untestedRunsTotal = 0;

  for (const row of rows) {
    dispatchesTotal += Math.max(0, row.dispatches_total || row.runs || 0);
    activeTotal += Math.max(0, row.active || 0);
    telemetryRunsTotal += Math.max(0, row.telemetry_runs || 0);
    blindEditsTotal += Math.max(0, row.blind_edits || 0);
    editFailLoopsTotal += Math.max(0, row.edit_fail_loops || 0);
    rotAbortsTotal += Math.max(0, row.rot_aborts || 0);
    autoCompactionsTotal += Math.max(0, row.auto_compactions || 0);
    untestedRunsTotal += Math.max(0, row.untested_runs || 0);
  }

  return {
    coverageStatus: metrics?.telemetry_coverage || (rows.length > 0 ? "none" : "no_runs"),
    coveragePct: Math.max(0, Math.min(100, Math.round(metrics?.telemetry_coverage_pct ?? 0))),
    dispatchesTotal,
    activeTotal,
    telemetryRunsTotal,
    blindEditsTotal,
    editFailLoopsTotal,
    contextRotTotal: rotAbortsTotal + autoCompactionsTotal,
    rotAbortsTotal,
    autoCompactionsTotal,
    untestedRunsTotal,
    rows,
  };
}

const usdCurrencyFormatters = new Map<string, Intl.NumberFormat>();

function getUsdCurrencyFormatter(locale: Locale): Intl.NumberFormat {
  const intlTag = INTL_LOCALE_BY_CODE[locale] ?? "en";
  let formatter = usdCurrencyFormatters.get(intlTag);
  if (!formatter) {
    formatter = new Intl.NumberFormat(intlTag, {
      style: "currency",
      currency: "USD",
    });
    usdCurrencyFormatters.set(intlTag, formatter);
  }
  return formatter;
}

export function formatUsdCost(value: number, locale: Locale = getLocale()): string {
  if (!Number.isFinite(value) || value <= 0) return "-";
  const formatter = getUsdCurrencyFormatter(locale);
  if (value < 0.01) return `<${formatter.format(0.01)}`;
  return formatter.format(value);
}

function CoverageBadge({
  status,
  pct,
}: {
  status: string;
  pct: number;
}) {
  const tr = useT();
  const variant =
    status === "complete" ? "success" : status === "partial" ? "warning" : "neutral";
  const value =
    status === "no_runs" ? tr("today.agentHealth.coverageNoRuns") : `${pct}%`;

  return (
    <Badge variant={variant} mono data-agent-health-coverage={status}>
      {tr("today.agentHealth.coverageLabel", { value })}
    </Badge>
  );
}

function AggregateSignalPills({ summary }: { summary: AgentHealthAggregate }) {
  const tr = useT();
  const hasAnomalies =
    summary.blindEditsTotal > 0 ||
    summary.editFailLoopsTotal > 0 ||
    summary.contextRotTotal > 0 ||
    summary.untestedRunsTotal > 0;

  return (
    <div className="flex flex-wrap items-center gap-1.5">
      <Badge variant="neutral" mono data-agent-health-dispatches={summary.dispatchesTotal}>
        {tr("today.agentHealth.dispatches", { count: summary.dispatchesTotal })}
      </Badge>
      {summary.activeTotal > 0 && (
        <Badge variant="info" mono dot pulse data-agent-health-active={summary.activeTotal}>
          {tr("today.agentHealth.active", { count: summary.activeTotal })}
        </Badge>
      )}
      <Badge
        variant="neutral"
        mono
        data-agent-health-telemetry={`${summary.telemetryRunsTotal}/${summary.dispatchesTotal}`}
      >
        {tr("today.agentHealth.telemetryRuns", {
          covered: summary.telemetryRunsTotal,
          total: summary.dispatchesTotal,
        })}
      </Badge>

      {summary.blindEditsTotal > 0 && (
        <Badge variant="warning" mono data-agent-health-blind-edits={summary.blindEditsTotal}>
          <AlertTriangle className="size-3 shrink-0" aria-hidden="true" />
          {tr("today.agentHealth.blindEdits", { count: summary.blindEditsTotal })}
        </Badge>
      )}
      {summary.editFailLoopsTotal > 0 && (
        <Badge variant="warning" mono data-agent-health-edit-loops={summary.editFailLoopsTotal}>
          <AlertTriangle className="size-3 shrink-0" aria-hidden="true" />
          {tr("today.agentHealth.editFailLoops", { count: summary.editFailLoopsTotal })}
        </Badge>
      )}
      {summary.contextRotTotal > 0 && (
        <Badge
          variant={summary.rotAbortsTotal > 0 ? "danger" : "warning"}
          mono
          data-agent-health-context-rot={summary.contextRotTotal}
        >
          <AlertTriangle className="size-3 shrink-0" aria-hidden="true" />
          {tr("today.agentHealth.contextRot", { count: summary.contextRotTotal })}
        </Badge>
      )}
      {summary.untestedRunsTotal > 0 && (
        <Badge variant="warning" mono data-agent-health-untested={summary.untestedRunsTotal}>
          {tr("today.agentHealth.untestedRuns", { count: summary.untestedRunsTotal })}
        </Badge>
      )}

      {!hasAnomalies && (
        <Badge variant="success" data-agent-health-clean="true">
          <CheckCircle2 className="size-3 shrink-0" aria-hidden="true" />
          {tr("today.agentHealth.noAnomalies")}
        </Badge>
      )}
    </div>
  );
}

function ProfileHealthRow({ row }: { row: RunnerEconomicsRow }) {
  const tr = useT();
  const [locale] = useLocale();
  const total = row.dispatches_total || row.runs || 0;
  const covPct = Math.max(0, Math.min(100, Math.round(row.telemetry_coverage_pct || 0)));
  const contextRot = (row.rot_aborts || 0) + (row.auto_compactions || 0);
  const hasRowAnomaly =
    row.blind_edits > 0 || row.edit_fail_loops > 0 || contextRot > 0 || row.untested_runs > 0;

  return (
    <tr data-agent-health-profile={row.runner_profile} className="align-middle">
      <td className="py-2 pr-3 font-mono text-[11.5px] font-medium text-foreground whitespace-nowrap">
        <span className="inline-flex items-center gap-1.5">
          <Cpu className="size-3 shrink-0 text-muted-foreground" aria-hidden="true" />
          <span>{row.runner_profile}</span>
          {row.active > 0 && (
            <Badge variant="info" mono dot className="h-4 px-1 text-[10px]">
              {row.active}
            </Badge>
          )}
        </span>
      </td>
      <td className="py-2 px-2 text-right font-mono text-[11.5px] tabular-nums text-foreground whitespace-nowrap">
        {row.completed}/{total}
        {row.failed > 0 && (
          <span className="ml-1 text-danger-fg">({row.failed}!)</span>
        )}
      </td>
      <td className="py-2 px-2 text-right font-mono text-[11.5px] tabular-nums text-muted-foreground whitespace-nowrap">
        {row.telemetry_runs}/{total} · {covPct}%
      </td>
      <td className="py-2 px-2 text-right font-mono text-[11.5px] tabular-nums text-muted-foreground whitespace-nowrap">
        {formatUsdCost(row.cost_per_completed_usd, locale)}
      </td>
      <td className="py-2 pl-3">
        {hasRowAnomaly ? (
          <div className="flex flex-wrap items-center gap-1">
            {row.blind_edits > 0 && (
              <Badge variant="warning" mono className="h-4 px-1.5 text-[10px]">
                {tr("today.agentHealth.blindEdits", { count: row.blind_edits })}
              </Badge>
            )}
            {row.edit_fail_loops > 0 && (
              <Badge variant="warning" mono className="h-4 px-1.5 text-[10px]">
                {tr("today.agentHealth.editFailLoops", { count: row.edit_fail_loops })}
              </Badge>
            )}
            {contextRot > 0 && (
              <Badge
                variant={row.rot_aborts > 0 ? "danger" : "warning"}
                mono
                className="h-4 px-1.5 text-[10px]"
              >
                {tr("today.agentHealth.contextRot", { count: contextRot })}
              </Badge>
            )}
            {row.untested_runs > 0 && (
              <Badge variant="warning" mono className="h-4 px-1.5 text-[10px]">
                {tr("today.agentHealth.untestedRuns", { count: row.untested_runs })}
              </Badge>
            )}
          </div>
        ) : (
          <span className="text-[11px] text-muted-foreground">-</span>
        )}
      </td>
    </tr>
  );
}

export interface TodayShiftAgentHealthProps {
  isLive: boolean;
  windowKey: ActivityWindowKey;
  metrics?: AgentHealthMetricsInput | null;
}

export function TodayShiftAgentHealth({
  isLive,
  windowKey,
  metrics: metricsProp,
}: TodayShiftAgentHealthProps) {
  const tr = useT();
  const contextClient = React.useContext(QueryClientContext);
  const shouldFetch = isLive && metricsProp === undefined && Boolean(contextClient);

  const query = useGetOptimizationMetrics(
    { window: windowKey },
    {
      query: {
        enabled: shouldFetch,
        retry: false,
        staleTime: 15_000,
      },
    },
    contextClient ?? INERT_OPT_QUERY_CLIENT,
  );

  const resolvedMetrics = React.useMemo<AgentHealthMetricsInput | null>(() => {
    if (metricsProp !== undefined) return metricsProp;
    if (!isLive) return buildDemoAgentHealthMetrics();
    return query.data ?? null;
  }, [metricsProp, isLive, query.data]);

  const summary = React.useMemo(
    () => (resolvedMetrics ? aggregateAgentHealth(resolvedMetrics) : null),
    [resolvedMetrics],
  );

  if (!resolvedMetrics || !summary) return null;

  return (
    <section
      data-today-agent-health="true"
      className="rounded-2xl border border-border-subtle bg-surface/90 p-4"
    >
      <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-2">
          <Activity className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
          <h3 className="truncate text-[13.5px] font-semibold tracking-tight text-foreground">
            {tr("today.agentHealth.title")}
          </h3>
          {!isLive && metricsProp === undefined && (
            <Badge variant="neutral" className="text-[10px]">
              {tr("today.agentHealth.demoNotice")}
            </Badge>
          )}
        </div>
        <CoverageBadge status={summary.coverageStatus} pct={summary.coveragePct} />
      </div>

      {summary.rows.length === 0 ? (
        <p data-agent-health-empty="true" className="text-[12px] text-muted-foreground">
          {tr("today.agentHealth.empty")}
        </p>
      ) : (
        <div className="space-y-3">
          <AggregateSignalPills summary={summary} />
          <div className="overflow-x-auto">
            <table className="w-full border-collapse text-left text-[12px]">
              <thead>
                <tr className="border-b border-border-subtle text-[11px] text-muted-foreground">
                  <th className="py-1.5 pr-3 font-medium">{tr("today.agentHealth.colProfile")}</th>
                  <th className="py-1.5 px-2 text-right font-medium">
                    {tr("today.agentHealth.colDispatches")}
                  </th>
                  <th className="py-1.5 px-2 text-right font-medium">
                    {tr("today.agentHealth.colTelemetry")}
                  </th>
                  <th className="py-1.5 px-2 text-right font-medium">
                    {tr("today.agentHealth.colCost")}
                  </th>
                  <th className="py-1.5 pl-3 font-medium">{tr("today.agentHealth.colSignals")}</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-border-subtle/60">
                {summary.rows.map((row) => (
                  <ProfileHealthRow key={row.runner_profile} row={row} />
                ))}
              </tbody>
            </table>
          </div>
        </div>
      )}
      <TodayShiftExternalEpisodes rows={resolvedMetrics.friction_summary?.external_by_source} />
    </section>
  );
}
