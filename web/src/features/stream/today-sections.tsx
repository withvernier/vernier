import {
  ArrowRight,
  Check,
  CheckCircle2,
  ChevronRight,
  Copy,
  Cpu,
  Sparkles,
} from "lucide-react";
import type { DaySummaryResponse } from "@/api/generated/model";
import { Status } from "@/components/dice/status";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { cn } from "@/lib/cn";
import { LEVEL_COLOR } from "@/lib/color-coding";
import { useT } from "@/lib/i18n";
import { parsePriorityPrefix } from "@/lib/stream-items";
import type { computeShiftInsights } from "@/lib/vernier-insights";

type ShiftInsights = ReturnType<typeof computeShiftInsights>;
type ActiveRun = NonNullable<DaySummaryResponse["active_runs"]>[number];

export interface NextMoveCollision {
  peer: string;
  shortPath: string;
  pathCount: number;
}

export interface CollisionCluster {
  path: string;
  codes: string[];
}

function NextMoveCollisionList({
  collisions,
  onSelectEntity,
}: {
  collisions: NextMoveCollision[];
  onSelectEntity: (code: string) => void;
}) {
  if (collisions.length === 0) return null;
  return (
    <div className="flex flex-wrap items-center gap-1.5 pt-1">
      {collisions.slice(0, 4).map((col) => (
        <button
          key={col.peer}
          type="button"
          onClick={() => onSelectEntity(col.peer)}
          className="inline-flex items-center gap-1 rounded-lg border border-danger-border/70 bg-danger-bg/35 px-2 py-0.5 font-mono text-[11px] text-danger-fg transition-colors hover:bg-danger-bg/65 cursor-pointer"
        >
          <span>≠ {col.peer}</span>
          {col.shortPath && <span className="opacity-75">· {col.shortPath}</span>}
        </button>
      ))}
      {collisions.length > 4 && (
        <span className="font-mono text-[10.5px] text-muted-foreground">
          +{collisions.length - 4}
        </span>
      )}
    </div>
  );
}

export function TodayNextMoveHero({
  nextMove,
  nextMoveCollisions,
  greenBatchCount,
  copiedDigest,
  onCopyDigest,
  onSelectEntity,
}: {
  nextMove: ShiftInsights["nextBestMove"];
  nextMoveCollisions: NextMoveCollision[];
  greenBatchCount: number;
  copiedDigest: boolean;
  onCopyDigest: () => void;
  onSelectEntity: (code: string) => void;
}) {
  const t = useT();
  const nextMoveParsed = nextMove
    ? parsePriorityPrefix(nextMove.entity.taskItem?.title || nextMove.entity.title)
    : null;
  const nextMoveLevel = nextMove ? LEVEL_COLOR[nextMove.entity.level] : null;

  if (!nextMove || !nextMoveParsed || !nextMoveLevel) {
    return (
      <section className="flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-border bg-surface px-4 py-3.5 coss-panel">
        <div className="flex items-center gap-2.5">
          <CheckCircle2 className="size-4 text-success-fg shrink-0" />
          <div className="text-[13px] font-medium text-foreground">
            {t("today.queueEmptyAutonomous")}
          </div>
        </div>
        <Button variant="outline" size="xs" onClick={onCopyDigest}>
          {copiedDigest ? <Check className="size-3 text-success-fg" /> : <Copy className="size-3" />}
          {copiedDigest ? t("common.copied") : t("today.copyShiftDigest")}
        </Button>
      </section>
    );
  }

  return (
    <section
      data-today-next-move="true"
      className="rounded-2xl border border-border-strong/75 bg-surface p-4 coss-panel space-y-3"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2 min-w-0">
          <span className="inline-flex items-center gap-1.5 text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">
            <Sparkles className="size-3.5 text-foreground" />
            {t("today.nextBestMove")}
          </span>
          <span
            className={cn(
              "inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-[10.5px] font-medium",
              nextMoveLevel.pill,
            )}
          >
            <span className={cn("size-1.5 rounded-full", nextMoveLevel.dot)} />
            {nextMove.entity.level} · {nextMoveLevel.short}
          </span>
          {nextMove.colCount > 0 && (
            <span className="inline-flex items-center gap-1 rounded-full border border-danger-border/75 bg-danger-bg/50 px-2 py-0.5 font-mono text-[10.5px] font-medium text-danger-fg">
              {t("today.collisionsCount", { count: nextMove.colCount })}
            </span>
          )}
          {nextMove.unblockCount > 0 && (
            <span className="inline-flex items-center gap-1 rounded-full border border-border-subtle bg-surface-subtle px-2 py-0.5 font-mono text-[10.5px] text-foreground-secondary">
              {t("today.unblocksCount", { count: nextMove.unblockCount })}
            </span>
          )}
          {greenBatchCount >= 2 && (
            <span className="inline-flex items-center gap-1 rounded-full border border-success-border/75 bg-success-bg/45 px-2 py-0.5 font-mono text-[10.5px] font-medium text-success-fg">
              {t("today.batchCount", { count: greenBatchCount })}
            </span>
          )}
        </div>

        <div className="flex items-center gap-1.5 shrink-0">
          <Button variant="outline" size="xs" onClick={onCopyDigest}>
            {copiedDigest ? <Check className="size-3 text-success-fg" /> : <Copy className="size-3" />}
            {copiedDigest ? t("common.copied") : t("today.shiftDigest")}
          </Button>
          <Button variant="primary" size="xs" onClick={() => onSelectEntity(nextMove.entity.code)}>
            {t("today.openCode", { code: nextMove.entity.code })}
            <ArrowRight className="size-3" />
          </Button>
        </div>
      </div>

      <div className="flex items-start justify-between gap-4">
        <div className="min-w-0 space-y-1">
          <div className="flex items-center gap-2">
            <span className="font-mono text-[12px] font-semibold text-foreground">
              {nextMove.entity.code}
            </span>
            {nextMoveParsed.priority && (
              <span className="rounded bg-surface-subtle px-1.5 py-0 font-mono text-[10px] font-semibold text-foreground-secondary">
                {nextMoveParsed.priority}
              </span>
            )}
            <span className="truncate text-[14.5px] font-semibold text-foreground">
              {nextMoveParsed.cleanTitle}
            </span>
          </div>
          <p className="text-[12px] leading-relaxed text-muted-foreground">
            {nextMoveCollisions.length > 0
              ? t("today.nextMoveReasonCollision")
              : nextMove.unblockCount > 0
                ? t("today.nextMoveReasonUnblock", { count: nextMove.unblockCount })
                : nextMove.entity.level === "L4"
                  ? t("today.nextMoveReasonMerge")
                  : t("today.nextMoveReasonDefault")}
          </p>
          <NextMoveCollisionList
            collisions={nextMoveCollisions}
            onSelectEntity={onSelectEntity}
          />
        </div>
      </div>
    </section>
  );
}

export function TodayTelemetryStrip({
  pendingCount,
  activeCollisionsCount,
  openTasksCount,
  activeRunsCount,
  budget,
  completedMerges,
  outOfBandCount,
}: {
  pendingCount: number;
  activeCollisionsCount: number;
  openTasksCount: number;
  activeRunsCount: number;
  budget: ShiftInsights["budget"];
  completedMerges: number;
  outOfBandCount: number;
}) {
  const t = useT();
  return (
    <section
      aria-label={t("today.telemetryAria")}
      className="grid grid-cols-2 divide-y sm:grid-cols-4 sm:divide-y-0 sm:divide-x divide-border-subtle overflow-hidden rounded-2xl border border-border bg-surface"
    >
      <div className="px-4 py-3 space-y-0.5">
        <div className="text-[10.5px] font-semibold uppercase tracking-[0.06em] text-muted-foreground/85">
          {t("stream.sectionWaiting")}
        </div>
        <div className="flex items-baseline gap-2">
          <span className="font-mono text-[20px] font-semibold tabular-nums text-foreground">
            {pendingCount}
          </span>
          {activeCollisionsCount > 0 ? (
            <span className="font-mono text-[11px] font-medium text-danger-fg">
              ≠ {activeCollisionsCount}
            </span>
          ) : (
            <span className="text-[11px] text-muted-foreground">
              {pendingCount === 0 ? t("today.clean") : "L1–L4"}
            </span>
          )}
        </div>
      </div>

      <div className="px-4 py-3 space-y-0.5">
        <div className="text-[10.5px] font-semibold uppercase tracking-[0.06em] text-muted-foreground/85">
          {t("stream.sectionInWork")}
        </div>
        <div className="flex items-baseline gap-2">
          <span className="font-mono text-[20px] font-semibold tabular-nums text-foreground">
            {openTasksCount}
          </span>
          <span className="truncate text-[11px] text-muted-foreground">
            {activeRunsCount > 0 ? `${activeRunsCount} worktree` : t("today.openTasks")}
          </span>
        </div>
      </div>

      <div className="px-4 py-3 space-y-1">
        <div className="text-[10.5px] font-semibold uppercase tracking-[0.06em] text-muted-foreground/85">
          {t("today.manualDecisions")}
        </div>
        <div className="flex items-baseline justify-between gap-2">
          <span className="font-mono text-[20px] font-semibold tabular-nums text-foreground">
            {budget.ratioPercent}%
          </span>
          <span className="font-mono text-[10.5px] tabular-nums text-muted-foreground">
            L0: {budget.l0}
          </span>
        </div>
        <div className="h-[3px] w-full overflow-hidden rounded-full bg-surface-subtle">
          <div
            className={cn(
              "h-full rounded-full transition-[width]",
              budget.overload ? "bg-warning-fg" : "bg-success-fg",
            )}
            style={{ width: `${Math.min(100, Math.max(4, budget.ratioPercent * 3))}%` }}
          />
        </div>
      </div>

      <div className="px-4 py-3 space-y-0.5">
        <div className="text-[10.5px] font-semibold uppercase tracking-[0.06em] text-muted-foreground/85">
          {t("today.inMain")}
        </div>
        <div className="flex flex-wrap items-baseline gap-2">
          <span className="font-mono text-[20px] font-semibold tabular-nums text-foreground">
            {completedMerges}
          </span>
          {outOfBandCount > 0 ? (
            <span
              data-today-oob-chip="true"
              className="inline-flex items-center rounded-md border border-warning-border/80 bg-warning-bg/55 px-1.5 py-0 font-mono text-[10px] font-medium text-warning-fg"
            >
              {t("today.bypassCount", { count: outOfBandCount })}
            </span>
          ) : (
            <span className="text-[11px] text-muted-foreground">{t("today.mergesLabel")}</span>
          )}
        </div>
      </div>
    </section>
  );
}

export function TodayCollisionMap({
  collisionClusters,
  totalCollisionPairs,
  nextMoveCode,
  onSelectEntity,
}: {
  collisionClusters: CollisionCluster[];
  totalCollisionPairs: number;
  nextMoveCode?: string;
  onSelectEntity: (code: string) => void;
}) {
  const t = useT();
  if (collisionClusters.length === 0) return null;
  return (
    <section
      data-today-collisions="true"
      className="overflow-hidden rounded-2xl border border-danger-border/65 bg-surface"
    >
      <div className="flex items-center justify-between border-b border-border-subtle bg-danger-bg/20 px-4 py-2">
        <span className="text-[10.5px] font-semibold uppercase tracking-[0.06em] text-danger-fg">
          {t("today.pathOverlapsTitle")}
        </span>
        <span className="font-mono text-[10.5px] tabular-nums text-danger-fg/80">
          {t("today.pairsCount", { count: totalCollisionPairs })}
        </span>
      </div>
      <div className="divide-y divide-border-subtle">
        {collisionClusters.map((cluster) => (
          <div
            key={cluster.path}
            className="flex flex-wrap items-center justify-between gap-2 px-4 py-2"
          >
            <span className="font-mono text-[11.5px] text-foreground-secondary truncate">
              {cluster.path}
            </span>
            <div className="flex flex-wrap items-center gap-1.5">
              {cluster.codes.map((code) => (
                <button
                  key={code}
                  type="button"
                  onClick={() => onSelectEntity(code)}
                  className={cn(
                    "rounded-md border px-1.5 py-0.5 font-mono text-[11px] font-medium transition-colors cursor-pointer",
                    nextMoveCode === code
                      ? "border-success-border bg-success-bg/50 text-success-fg hover:bg-success-bg"
                      : "border-border-subtle bg-surface-subtle/60 text-foreground hover:border-border-strong hover:bg-surface-subtle",
                  )}
                >
                  {code}
                </button>
              ))}
            </div>
          </div>
        ))}
      </div>
    </section>
  );
}

export function TodayActiveRunsCard({
  activeRuns,
  onSelectEntity,
}: {
  activeRuns: ActiveRun[];
  onSelectEntity: (code: string) => void;
}) {
  const t = useT();
  if (activeRuns.length === 0) return null;
  return (
    <Card>
      <CardHeader className="border-b border-border-subtle py-3">
        <CardTitle className="flex items-center gap-2">
          <Cpu className="size-4 text-info-fg" />
          {t("today.activeRunsTitle")}
        </CardTitle>
        <Status variant="info" ping>
          {t("today.activeRunsCount", { count: activeRuns.length })}
        </Status>
      </CardHeader>
      <CardContent className="p-2 space-y-1">
        {activeRuns.map((run) => (
          <button
            key={`${run.task}-${run.part}`}
            type="button"
            onClick={() => onSelectEntity(run.task)}
            className="flex w-full items-center justify-between gap-3 rounded-xl px-3 py-2.5 text-left hover:bg-surface-subtle/70 transition-colors cursor-pointer"
          >
            <div className="min-w-0">
              <div className="flex items-center gap-2">
                <span className="font-mono text-[12px] font-medium text-foreground">
                  {run.task}
                </span>
                <Badge variant="outline" mono>
                  {run.part}
                </Badge>
                <span className="truncate font-mono text-[12px] text-foreground-secondary">
                  {run.branch}
                </span>
              </div>
              <div className="mt-0.5 font-mono text-[11px] text-muted-foreground">
                run #{run.run_id} · {run.holder || "agent"}
              </div>
            </div>
            <ChevronRight className="size-4 shrink-0 text-muted-foreground" />
          </button>
        ))}
      </CardContent>
    </Card>
  );
}
