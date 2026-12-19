import * as React from "react";
import {
  Activity,
  AlertTriangle,
  ArrowRight,
  Check,
  CheckCircle2,
  Clock,
  Copy,
  Database,
  GitMerge,
  RefreshCw,
} from "lucide-react";
import type { DaySummaryResponse } from "@/api/generated/model";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/cn";
import { formatTime, t, useT } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { useScrollFadeCallback } from "@/lib/use-scroll-fade";
import {
  buildShiftMarkdownDigest,
  computeShiftInsights,
  type ShiftEvent,
} from "@/lib/vernier-insights";

export interface CoordinatorShiftSummaryProps {
  daySummary?: DaySummaryResponse;
  entities: StreamEntity[];
  isInboxZero?: boolean;
  onOpenTask?: (code: string) => void;
  onRefresh?: () => void;
  onSwitchToThreads?: () => void;
  onOpenZones?: () => void;
}

function formatEventTime(iso: string): string {
  return formatTime(iso);
}

function eventToneDot(tone: ShiftEvent["tone"]): string {
  switch (tone) {
    case "good":
      return "bg-success-fg";
    case "danger":
      return "bg-danger-fg";
    case "focus":
      return "bg-info-fg";
    default:
      return "bg-muted-foreground/60";
  }
}

function buildCollisionClusters(
  activeCollisions: ReturnType<typeof computeShiftInsights>["activeCollisions"],
) {
  const byPath = new Map<string, Set<string>>();
  for (const c of activeCollisions) {
    const key = (c.sharedPaths[0] || t("today.sharedArea")).replace(/\/+$/, "");
    const set = byPath.get(key) ?? new Set<string>();
    set.add(c.aCode);
    set.add(c.bCode);
    byPath.set(key, set);
  }
  return Array.from(byPath.entries())
    .map(([path, codes]) => ({ path, codes: Array.from(codes) }))
    .sort((a, b) => b.codes.length - a.codes.length)
    .slice(0, 4);
}

function ShiftChronologyList({
  events,
  onOpenTask,
  onSwitchToThreads,
}: {
  events: ShiftEvent[];
  onOpenTask?: (code: string) => void;
  onSwitchToThreads?: () => void;
}) {
  return (
    <section
      data-hq-shift-chronology="true"
      className="rounded-2xl border border-border-subtle bg-surface/90 p-3 space-y-2"
    >
      <div className="flex items-center justify-between gap-2">
        <span className="inline-flex items-center gap-1.5 text-[11.5px] font-semibold text-foreground">
          <Clock className="size-3.5 text-muted-foreground" />
          {t("coordinator.shiftChronologyTitle")}
        </span>
        {onSwitchToThreads && (
          <button
            type="button"
            onClick={onSwitchToThreads}
            className="text-[11px] text-info-fg hover:underline cursor-pointer"
          >
            {t("coordinator.shiftToStream")}
          </button>
        )}
      </div>
      {events.length === 0 ? (
        <p className="text-[11.5px] text-muted-foreground">
          {t("coordinator.shiftNoEvents")}
        </p>
      ) : (
        <ul className="space-y-1.5">
          {events.slice(0, 6).map((ev) => (
            <li key={ev.id} className="flex items-start gap-2 text-[11.5px] leading-snug">
              <span className={cn("mt-1.5 size-1.5 shrink-0 rounded-full", eventToneDot(ev.tone))} />
              <div className="min-w-0 flex-1">
                <div className="flex items-center justify-between gap-1.5">
                  {onOpenTask && ev.code ? (
                    <button
                      type="button"
                      onClick={() => onOpenTask(ev.code)}
                      className="font-mono text-[10.5px] font-semibold text-foreground hover:text-info-fg hover:underline truncate cursor-pointer"
                    >
                      {ev.code} · {ev.detail}
                    </button>
                  ) : (
                    <span className="font-mono text-[10.5px] font-semibold text-foreground truncate">
                      {ev.code} · {ev.detail}
                    </span>
                  )}
                  <span className="shrink-0 font-mono text-[10px] text-muted-foreground">
                    {formatEventTime(ev.at)}
                  </span>
                </div>
                <div className="truncate text-muted-foreground">{ev.title}</div>
              </div>
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

function ShiftCollisionsCard({
  collisionClusters,
  totalCollisions,
  onOpenTask,
}: {
  collisionClusters: Array<{ path: string; codes: string[] }>;
  totalCollisions: number;
  onOpenTask?: (code: string) => void;
}) {
  return (
    <section
      data-hq-shift-collisions="true"
      className="rounded-2xl border border-border-subtle bg-surface/90 p-3 space-y-2"
    >
      <div className="flex items-center justify-between gap-2">
        <span className="inline-flex items-center gap-1.5 text-[11.5px] font-semibold text-foreground">
          <AlertTriangle className={cn("size-3.5", collisionClusters.length > 0 ? "text-warning-fg" : "text-muted-foreground")} />
          {t("coordinator.shiftCollisionsTitle")}
        </span>
        <Badge variant={collisionClusters.length > 0 ? "warning" : "neutral"} mono className="h-4 px-1.5 text-[10px]">
          {totalCollisions}
        </Badge>
      </div>
      {collisionClusters.length === 0 ? (
        <p className="text-[11.5px] text-muted-foreground">
          {t("coordinator.shiftNoCollisions")}
        </p>
      ) : (
        <div className="space-y-1.5">
          {collisionClusters.map((cluster) => (
            <div key={cluster.path} className="rounded-xl border border-warning-border/60 bg-warning-bg/25 px-2.5 py-1.5 space-y-1">
              <div className="truncate font-mono text-[10.5px] text-warning-fg">{cluster.path}</div>
              <div className="flex flex-wrap gap-1">
                {cluster.codes.map((code) => (
                  <button
                    key={code}
                    type="button"
                    onClick={() => onOpenTask?.(code)}
                    className="rounded-md border border-border-subtle bg-surface px-1.5 py-0.5 font-mono text-[10px] font-medium text-foreground hover:border-info-border hover:text-info-fg cursor-pointer"
                  >
                    {code}
                  </button>
                ))}
              </div>
            </div>
          ))}
        </div>
      )}
    </section>
  );
}

function ShiftNextMoveCard({
  nextMove,
  isInboxZero,
  onOpenTask,
}: {
  nextMove: ReturnType<typeof computeShiftInsights>["nextBestMove"];
  isInboxZero: boolean;
  onOpenTask?: (code: string) => void;
}) {
  if (nextMove) {
    return (
      <section className="rounded-2xl border border-info-border/70 bg-info-bg/30 p-3 space-y-1.5">
        <div className="flex items-center justify-between gap-2">
          <span className="text-[10.5px] font-semibold uppercase tracking-wide text-info-fg">
            {t("coordinator.shiftNextMove")}
          </span>
          <Badge variant="info" mono className="h-4 px-1.5 text-[10px]">
            {nextMove.entity.code}
          </Badge>
        </div>
        <div className="text-[12.5px] font-semibold leading-snug text-foreground line-clamp-2">
          {nextMove.entity.title}
        </div>
        <div className="flex items-center justify-between gap-2 pt-0.5">
          <span className="truncate text-[11px] text-muted-foreground">
            {nextMove.unblockCount > 0
              ? t("coordinator.shiftUnblocks", { count: nextMove.unblockCount })
              : nextMove.colCount > 0
                ? t("sheet.caliperCollisionsCount", { count: nextMove.colCount })
                : t("coordinator.shiftReadyForDecision")}
          </span>
          {onOpenTask && (
            <Button variant="outline" size="xs" onClick={() => onOpenTask(nextMove.entity.code)}>
              {t("common.open")}
              <ArrowRight className="size-3" />
            </Button>
          )}
        </div>
      </section>
    );
  }
  if (!isInboxZero) return null;
  return (
    <div className="flex items-center gap-2 rounded-2xl border border-success-border/70 bg-success-bg/30 px-3 py-2.5 text-[12px] text-success-fg">
      <CheckCircle2 className="size-4 shrink-0" />
      <span>{t("coordinator.shiftInboxZero")}</span>
    </div>
  );
}

export function CoordinatorShiftSummary({
  daySummary,
  entities,
  isInboxZero = false,
  onOpenTask,
  onRefresh,
  onSwitchToThreads,
  onOpenZones,
}: CoordinatorShiftSummaryProps) {
  const tr = useT();
  const summaryScrollRef = useScrollFadeCallback<HTMLElement>("y", { fadeSize: 26 });
  const [copiedDigest, setCopiedDigest] = React.useState(false);
  const copyTimerRef = React.useRef<number | null>(null);
  React.useEffect(
    () => () => {
      if (copyTimerRef.current !== null) window.clearTimeout(copyTimerRef.current);
    },
    [],
  );

  const insights = React.useMemo(
    () => computeShiftInsights(entities, daySummary),
    [entities, daySummary],
  );
  const collisionClusters = React.useMemo(
    () => buildCollisionClusters(insights.activeCollisions),
    [insights.activeCollisions],
  );
  const pendingCount = React.useMemo(
    () => entities.filter((e) => e.isPending).length,
    [entities],
  );
  const completedMerges =
    daySummary?.merges?.completed_count ?? daySummary?.merges?.recent?.length ?? 0;
  const activeRunsCount = daySummary?.active_runs?.length ?? 0;
  const nextMove = insights.nextBestMove;

  const handleCopyDigest = () => {
    const md = buildShiftMarkdownDigest(entities, daySummary);
    navigator.clipboard?.writeText(md);
    setCopiedDigest(true);
    if (copyTimerRef.current !== null) window.clearTimeout(copyTimerRef.current);
    copyTimerRef.current = window.setTimeout(() => {
      copyTimerRef.current = null;
      setCopiedDigest(false);
    }, 1800);
  };

  return (
    <aside
      ref={summaryScrollRef}
      data-hq-shift-summary="true"
      aria-label={tr("coordinator.shiftSummaryAria")}
      className="flex min-w-0 flex-col gap-2.5 pb-2 lg:min-h-0 lg:overflow-y-auto no-scrollbar"
    >
      <div className="flex flex-wrap items-center justify-between gap-1.5 rounded-2xl border border-border-subtle bg-surface/90 px-3 py-2">
        <div className="flex items-center gap-1.5 min-w-0">
          <Activity className="size-3.5 text-info-fg shrink-0" />
          <span className="text-[12px] font-semibold text-foreground">{tr("coordinator.shiftSummaryTitle")}</span>
        </div>
        <div className="flex items-center gap-1">
          <Button variant="ghost" size="xs" onClick={handleCopyDigest} title={tr("coordinator.shiftCopyTitle")}>
            {copiedDigest ? <Check className="size-3 text-success-fg" /> : <Copy className="size-3" />}
            <span className="hidden sm:inline">{copiedDigest ? tr("common.copied") : tr("coordinator.shiftDigestShort")}</span>
          </Button>
          {onOpenZones && (
            <Button variant="ghost" size="xs" onClick={onOpenZones} title={tr("today.contextZones")}>
              <Database className="size-3" />
            </Button>
          )}
          {onRefresh && (
            <Button variant="ghost" size="xs" onClick={onRefresh} title={tr("coordinator.shiftRefreshTitle")}>
              <RefreshCw className="size-3" />
            </Button>
          )}
        </div>
      </div>

      <div className="grid grid-cols-3 gap-2">
        <div className="rounded-xl border border-border-subtle bg-surface/90 px-2.5 py-2">
          <div className="text-[10.5px] text-muted-foreground">{tr("coordinator.metricWaiting")}</div>
          <div className="font-mono text-[15px] font-semibold text-foreground">{pendingCount}</div>
        </div>
        <div className="rounded-xl border border-border-subtle bg-surface/90 px-2.5 py-2">
          <div className="text-[10.5px] text-muted-foreground">{tr("coordinator.dispatches")}</div>
          <div className="font-mono text-[15px] font-semibold text-foreground">{activeRunsCount}</div>
        </div>
        <div className="rounded-xl border border-border-subtle bg-surface/90 px-2.5 py-2">
          <div className="flex items-center gap-1 text-[10.5px] text-muted-foreground">
            <GitMerge className="size-3 text-success-fg" />
            {tr("today.filterMerges")}
          </div>
          <div className="font-mono text-[15px] font-semibold text-foreground">{completedMerges}</div>
        </div>
      </div>

      <ShiftNextMoveCard nextMove={nextMove} isInboxZero={isInboxZero} onOpenTask={onOpenTask} />

      <ShiftCollisionsCard
        collisionClusters={collisionClusters}
        totalCollisions={insights.activeCollisions.length}
        onOpenTask={onOpenTask}
      />

      <ShiftChronologyList
        events={insights.events}
        onOpenTask={onOpenTask}
        onSwitchToThreads={onSwitchToThreads}
      />
    </aside>
  );
}
