import * as React from "react";
import { AlertTriangle, Ban, Clock, Eye, RefreshCw, RotateCcw, ShieldCheck, SlidersHorizontal } from "lucide-react";
import type { DaySummaryResponse } from "@/api/generated/model";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { QuietMetricItem, QuietMetricStrip } from "@/components/ui/overlay-shell";
import { t, useT } from "@/lib/i18n";
import {
  AUTONOMY_MODES, normalizeAutonomyMode, type CoordinatorAutonomyStatus,
} from "./coordinator-header-pill";
import { getTotalActiveRuns, type CoordinatorStatusResponse } from "./types";

export function formatVetoSecondsLeft(vetoUntil: string | null | undefined, nowMs: number): number | null {
  if (!vetoUntil) return null;
  const ts = Date.parse(vetoUntil);
  if (!Number.isFinite(ts)) return null;
  return Math.max(0, Math.ceil((ts - nowMs) / 1000));
}

export function CoordinatorAutonomyBarView({
  autonomy, enabled, busyAction, nowMs, onVetoMerge, onUndoMerge, onOpenTask,
}: {
  autonomy: CoordinatorAutonomyStatus | null; enabled: boolean; busyAction: string | null; nowMs: number;
  onVetoMerge?: (id: number, reason?: string) => Promise<unknown> | void;
  onUndoMerge?: (id: number, reason?: string) => Promise<unknown> | void;
  onOpenTask?: (taskCode: string) => void;
}) {
  if (!enabled || !autonomy) return null;
  const pending = autonomy.pending_merges ?? [];
  const undoable = (autonomy.recent_merges ?? []).filter((e) => e.status !== "reverted" && e.status !== "vetoed" && !e.reverted_sha).slice(0, 3);
  const sampled = (autonomy.audit_log ?? []).filter((e) => e.audit_sampled).slice(0, 4);
  if (pending.length === 0 && undoable.length === 0 && sampled.length === 0) return null;
  const isBusy = Boolean(busyAction);

  return (
    <div data-autonomy-bar="true" className="shrink-0 space-y-1.5">
      {pending.map((entry) => {
        const secs = formatVetoSecondsLeft(entry.veto_until, nowMs);
        return (
          <div key={`veto-${entry.id}`} role="alert" data-autonomy-veto-entry={entry.id} className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-warning-border bg-warning-bg/75 px-3 py-2 text-[11.5px] text-warning-fg">
            <div className="flex flex-wrap items-center gap-1.5 min-w-0">
              <Clock className="size-3.5 shrink-0" />
              <Badge variant="warning" mono data-autonomy-veto-countdown={entry.id} className="h-4 px-1.5 py-0 text-[10px]">
                {secs !== null ? t("coordinator.vetoCountdown", { sec: secs }) : t("coordinator.vetoWindow")}
              </Badge>
              <span className="font-mono font-semibold text-foreground">{entry.task_key}</span>
              <span className="font-mono text-[10.5px] opacity-85">{entry.part_key}</span>
              <span className="truncate text-[11px] opacity-90">{entry.source_branch ? `${entry.source_branch} -> ${entry.target_branch || "main"}` : entry.reason}</span>
            </div>
            <Button type="button" variant="destructive-outline" size="xs" disabled={isBusy || !onVetoMerge} data-autonomy-veto-btn={entry.id} onClick={() => void onVetoMerge?.(entry.id)}>
              <Ban className="size-3" />{busyAction === `veto:${entry.id}` ? t("coordinator.cancelling") : t("coordinator.cancelAutoMerge")}
            </Button>
          </div>
        );
      })}
      {undoable.map((entry) => (
        <div key={`undo-${entry.id}`} data-autonomy-recent-merge={entry.id} className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-success-border/75 bg-success-bg/45 px-3 py-1.5 text-[11.5px] text-success-fg">
          <div className="flex flex-wrap items-center gap-1.5 min-w-0">
            <Badge variant="success" mono className="h-4 px-1.5 py-0 text-[10px]">{t("coordinator.l4MergedBadge", { sha: entry.merged_sha ? ` · ${entry.merged_sha.slice(0, 7)}` : "" })}</Badge>
            <span className="font-mono font-semibold text-foreground">{entry.task_key}</span>
            <span className="font-mono text-[10.5px] opacity-85">{entry.part_key}</span>
            <span className="text-[11px] text-muted-foreground">{t("coordinator.localPushManual")}</span>
          </div>
          <Button type="button" variant="outline" size="xs" disabled={isBusy || !onUndoMerge} data-autonomy-undo-btn={entry.id} onClick={() => void onUndoMerge?.(entry.id)}>
            <RotateCcw className="size-3" />{busyAction === `undo:${entry.id}` ? t("coordinator.rollingBack") : t("coordinator.rollbackL4")}
          </Button>
        </div>
      ))}
      {sampled.length > 0 && (
        <div data-autonomy-audit-strip="true" className="flex flex-wrap items-center gap-1.5 rounded-xl border border-info-border/75 bg-info-bg/45 px-3 py-1.5 text-[11px] text-info-fg">
          {sampled.map((entry) => (
            <span key={`audit-${entry.id}`} data-autonomy-audit-sampled={entry.id} className="inline-flex flex-wrap items-center gap-1.5 rounded-lg bg-surface/80 px-2 py-0.5 text-foreground">
              <Badge variant="warning" className="h-4 px-1.5 py-0 text-[10px]"><Eye className="size-2.5" />{t("coordinator.sampledAudit")}</Badge>
              {onOpenTask ? (
                <button type="button" onClick={() => onOpenTask(entry.task_key)} className="font-mono font-semibold hover:underline cursor-pointer">{entry.task_key}</button>
              ) : (
                <span className="font-mono font-semibold">{entry.task_key}</span>
              )}
              <span className="font-mono text-[10px] text-muted-foreground">{entry.part_key} · {entry.stage}</span>
              {entry.reason && <span className="text-[10.5px] text-muted-foreground">{entry.reason}</span>}
            </span>
          ))}
        </div>
      )}
    </div>
  );
}

export function CoordinatorAutonomyBar(props: {
  autonomy: CoordinatorAutonomyStatus | null; enabled: boolean; busyAction: string | null; nowMs?: number;
  onVetoMerge?: (id: number, reason?: string) => Promise<unknown> | void;
  onUndoMerge?: (id: number, reason?: string) => Promise<unknown> | void;
  onOpenTask?: (taskCode: string) => void;
}) {
  useT();
  const [tickMs, setTickMs] = React.useState(() => props.nowMs ?? Date.now());
  const pendingCount = props.autonomy?.pending_merges?.length ?? 0;
  React.useEffect(() => {
    if (props.nowMs !== undefined || pendingCount === 0) return;
    const t = setInterval(() => setTickMs(Date.now()), 1000);
    return () => clearInterval(t);
  }, [props.nowMs, pendingCount]);
  return <CoordinatorAutonomyBarView {...props} nowMs={props.nowMs ?? tickMs} />;
}

export function CoordinatorQuietTelemetry({
  status, daySummary, autonomy, enabled, limitsOpen, busyAction,
  onToggleLimits, onResetWave, onOpenAutonomySettings,
}: {
  status: CoordinatorStatusResponse | null; daySummary?: DaySummaryResponse;
  autonomy: CoordinatorAutonomyStatus | null; enabled: boolean; limitsOpen: boolean; busyAction: string | null;
  onToggleLimits: () => void; onResetWave: () => Promise<unknown> | void; onOpenAutonomySettings: () => void;
}) {
  const t = useT();
  if (!status && !daySummary) return null;
  const active = status ? getTotalActiveRuns(status) : daySummary?.active_runs?.length;
  const isUnlimited = status?.wave_budget === 0;
  const isExhausted = Boolean(status && status.wave_budget > 0 && status.wave_used >= status.wave_budget);
  const completedMerges = daySummary?.merges?.completed_count ?? daySummary?.merges?.recent?.length ?? 0;
  const autonomyMode = enabled && autonomy ? normalizeAutonomyMode(autonomy.autonomy_mode) : "strict";

  return (
    <QuietMetricStrip
      data-coordinator-metric-strip="true"
      trailing={
        <>
          {status && status.stalled_count > 0 && (
            <Badge variant="warning" mono className="h-5 px-1.5 text-[10px]">
              <AlertTriangle className="size-2.5" />
              {t("coordinator.stalledCount", { count: status.stalled_count })}
            </Badge>
          )}
          {enabled && autonomyMode !== "strict" && (
            <button
              type="button"
              onClick={onOpenAutonomySettings}
              data-coordinator-autonomy-pill={autonomyMode}
              className="inline-flex items-center gap-1 rounded-md border border-border-subtle bg-surface-subtle/70 px-2 py-0.5 text-[10.5px] font-medium text-foreground-secondary hover:border-border hover:text-foreground cursor-pointer"
            >
              <ShieldCheck className="size-3 text-success-fg" />
              {AUTONOMY_MODES[autonomyMode].shortLabel}
            </button>
          )}
          {enabled && status && (
            <Button
              variant={limitsOpen ? "secondary" : "ghost"}
              size="xs"
              data-coordinator-limits-toggle="true"
              aria-expanded={limitsOpen}
              aria-label={t("coordinator.editLimitsAria")}
              onClick={onToggleLimits}
              className="h-6 px-2 text-[11px] text-muted-foreground hover:text-foreground"
            >
              <SlidersHorizontal className="size-3" />
              {t("coordinator.limitsBtn")}
            </Button>
          )}
        </>
      }
    >
      <QuietMetricItem
        label={t("coordinator.metricActive")}
        value={active ?? "—"}
        tone={(active ?? 0) > 0 ? "success" : "default"}
      />
      <QuietMetricItem
        label={t("coordinator.metricWaiting")}
        value={status?.ready_count ?? "—"}
        tone={(status?.ready_count ?? 0) > 0 ? "info" : "default"}
      />
      {status && (
        <QuietMetricItem
          label={t("coordinator.metricWave")}
          data-coordinator-wave-card="true"
          data-wave-state={isUnlimited ? "unlimited" : isExhausted ? "exhausted" : "ok"}
          value={isUnlimited ? t("coordinator.waveUnlimited") : `${status.wave_used}/${status.wave_budget}`}
          secondary={
            isUnlimited
              ? t("coordinator.waveUsedPar", { used: status.wave_used, parallel: status.max_parallel })
              : t("coordinator.wavePar", { parallel: status.max_parallel })
          }
          tone={isExhausted ? "warning" : "default"}
          action={
            isExhausted && enabled ? (
              <Button
                type="button"
                variant="outline"
                size="xs"
                disabled={Boolean(busyAction)}
                data-coordinator-reset-wave="true"
                onClick={() => void onResetWave()}
                className="h-5 border-warning-border/80 px-1.5 text-[10px] text-warning-fg hover:bg-warning-bg/60"
              >
                <RefreshCw className="size-2.5" />
                {t("coordinator.resetWave")}
              </Button>
            ) : undefined
          }
        />
      )}
      <QuietMetricItem
        label={t("coordinator.metricMergesToday")}
        value={completedMerges}
        tone={completedMerges > 0 ? "success" : "default"}
      />
    </QuietMetricStrip>
  );
}
