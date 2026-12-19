import * as React from "react";
import {
  Activity,
  Check,
  CheckCircle2,
  Copy,
  Database,
  RefreshCw,
} from "lucide-react";
import type { DaySummaryResponse } from "@/api/generated/model";
import { Status } from "@/components/dice/status";
import { Button } from "@/components/ui/button";
import { t, useT } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { ScrollFade } from "@/lib/use-scroll-fade";
import {
  buildShiftMarkdownDigest,
  computeGreenBatch,
  computeShiftInsights,
  type ShiftEvent,
} from "@/lib/vernier-insights";
import {
  TodayChronologyCard,
  TodayOutOfBandCard,
  type ChronologyFilter,
} from "./today-feeds";
import {
  TodayActiveRunsCard,
  TodayCollisionMap,
  TodayNextMoveHero,
  TodayTelemetryStrip,
} from "./today-sections";

export interface DayOutOfBandItem {
  id: number;
  commit_sha: string;
  branch: string;
  author: string;
  subject: string;
  affected_c4?: string[] | null;
  status: string;
  letter_id?: number | null;
  detected_at: string;
}

type DaySummaryWithOob = DaySummaryResponse & {
  out_of_band?: DayOutOfBandItem[] | null;
  out_of_band_count?: number | null;
};

function useTodaySnapshot(
  summary: DaySummaryWithOob | undefined,
  entities: StreamEntity[],
  chronoFilter: ChronologyFilter,
) {
  const pendingEntities = React.useMemo(
    () => entities.filter((e) => e.isPending),
    [entities],
  );
  const activeRuns = summary?.active_runs ?? [];
  const recentMerges = summary?.merges?.recent ?? [];
  const completedMerges =
    summary?.merges?.completed_count ?? recentMerges.length;
  const outOfBand = Array.isArray(summary?.out_of_band)
    ? summary.out_of_band
    : [];
  const outOfBandCount =
    typeof summary?.out_of_band_count === "number"
      ? summary.out_of_band_count
      : outOfBand.length;
  const openTasks = React.useMemo(
    () =>
      entities.filter(
        (e) =>
          !e.closedStatus &&
          e.kind !== "group" &&
          e.state !== "evidence_complete" &&
          e.state !== "done",
      ),
    [entities],
  );

  const insights = React.useMemo(
    () => computeShiftInsights(entities, summary),
    [entities, summary],
  );
  const greenBatch = React.useMemo(
    () => computeGreenBatch(entities),
    [entities],
  );

  const allChronoEvents = React.useMemo(() => {
    const out: ShiftEvent[] = [...insights.events];
    for (const oob of outOfBand) {
      if (!oob.detected_at || !Date.parse(oob.detected_at)) continue;
      const targetCode =
        typeof oob.letter_id === "number" && oob.letter_id > 0
          ? `MAIL-${oob.letter_id}`
          : oob.commit_sha.slice(0, 7);
      out.push({
        id: `oob-${oob.id}`,
        at: oob.detected_at,
        kind: "oob",
        code: targetCode,
        title: oob.subject || t("today.commitInBranch", { branch: oob.branch || "main" }),
        detail: `Git · ${oob.branch || "main"} · ${oob.author || "git"}`,
        tone: "danger",
      });
    }
    out.sort((a, b) => (Date.parse(b.at) || 0) - (Date.parse(a.at) || 0));
    return out.slice(0, 20);
  }, [insights.events, outOfBand]);

  const filteredChronoEvents = React.useMemo(
    () =>
      chronoFilter === "all"
        ? allChronoEvents
        : allChronoEvents.filter((ev) => ev.kind === chronoFilter),
    [allChronoEvents, chronoFilter],
  );
  return {
    pendingEntities,
    activeRuns,
    completedMerges,
    outOfBand,
    outOfBandCount,
    openTasks,
    insights,
    greenBatch,
    filteredChronoEvents,
  };
}

function useTodayDigest(
  entities: StreamEntity[],
  summary: DaySummaryWithOob | undefined,
  setCopiedDigest: (copied: boolean) => void,
) {
  const copyTimerRef = React.useRef<number | null>(null);
  React.useEffect(() => {
    return () => {
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
      }
    };
  }, []);

  const handleCopyDigest = () => {
    const md = buildShiftMarkdownDigest(entities, summary);
    navigator.clipboard?.writeText(md);
    setCopiedDigest(true);
    if (copyTimerRef.current !== null) {
      window.clearTimeout(copyTimerRef.current);
    }
    copyTimerRef.current = window.setTimeout(() => {
      copyTimerRef.current = null;
      setCopiedDigest(false);
    }, 1800);
  };
  return handleCopyDigest;
}

function useTodayCollisionSummary(
  insights: ReturnType<typeof computeShiftInsights>,
) {
  const nextMove = insights.nextBestMove;
  const nextMoveCollisions = React.useMemo(() => {
    if (!nextMove) return [];
    const code = nextMove.entity.code;
    return insights.activeCollisions
      .filter((c) => c.aCode === code || c.bCode === code)
      .map((c) => {
        const peer = c.aCode === code ? c.bCode : c.aCode;
        const rawPath = c.sharedPaths[0] ?? "";
        const clean = rawPath.replace(/\/+$/, "");
        const segs = clean.split("/");
        const shortPath =
          segs.length >= 2 && !segs[segs.length - 1].includes(".")
            ? segs.slice(-2).join("/")
            : segs[segs.length - 1] || clean;
        return { peer, shortPath, pathCount: c.sharedPaths.length };
      });
  }, [nextMove, insights.activeCollisions]);

  const collisionClusters = React.useMemo(() => {
    const byPath = new Map<string, Set<string>>();
    for (const c of insights.activeCollisions) {
      const key = c.sharedPaths[0] || t("today.sharedArea");
      const set = byPath.get(key) ?? new Set<string>();
      set.add(c.aCode);
      set.add(c.bCode);
      byPath.set(key, set);
    }
    return Array.from(byPath.entries())
      .map(([path, codes]) => ({
        path: path.replace(/\/+$/, ""),
        codes: Array.from(codes),
      }))
      .sort((a, b) => b.codes.length - a.codes.length)
      .slice(0, 4);
  }, [insights.activeCollisions]);
  return { nextMove, nextMoveCollisions, collisionClusters };
}

function TodayHeader({
  isInboxZero,
  isLive,
  copiedDigest,
  handleCopyDigest,
  onOpenZones,
  onRefresh,
}: {
  isInboxZero: boolean;
  isLive: boolean;
  copiedDigest: boolean;
  handleCopyDigest: () => void;
  onOpenZones: () => void;
  onRefresh: () => void;
}) {
  const tr = useT();
  return (
    <div className="flex flex-wrap items-start justify-between gap-3">
      <div className="space-y-1">
        {isInboxZero ? (
          <div className="flex items-center gap-2.5">
            <span className="inline-flex size-8 items-center justify-center rounded-xl border border-success-border bg-success-bg text-success-fg">
              <CheckCircle2 className="size-4.5" />
            </span>
            <div>
              <h2 className="text-[20px] font-semibold leading-tight text-foreground">
                {tr("stream.allDecided")}
              </h2>
              <p className="text-[12.5px] text-muted-foreground">
                {tr("today.inboxZeroSubtitle")}
              </p>
            </div>
          </div>
        ) : (
          <>
            <div className="flex items-center gap-2">
              <Activity className="size-4 text-muted-foreground" />
              <h2 className="text-[20px] font-semibold leading-tight text-foreground">
                {tr("nav.today")}
              </h2>
              <Status variant={isLive ? "success" : "neutral"} ping={isLive}>
                {isLive ? tr("header.modeLive") : tr("header.modeDemo")}
              </Status>
            </div>
            <p className="text-[12.5px] text-muted-foreground">
              {tr("today.subtitle")}
            </p>
          </>
        )}
      </div>

      <div className="flex items-center gap-1.5">
        <Button variant="outline" size="xs" onClick={handleCopyDigest}>
          {copiedDigest ? (
            <Check className="size-3 text-success-fg" />
          ) : (
            <Copy className="size-3" />
          )}
          {copiedDigest ? tr("common.copied") : tr("today.shiftDigest")}
        </Button>
        <Button variant="ghost" size="xs" onClick={onOpenZones}>
          <Database className="size-3.5" />
          {tr("today.contextZones")}
        </Button>
        <Button variant="outline" size="xs" onClick={onRefresh}>
          <RefreshCw className="size-3" />
          {tr("common.refresh")}
        </Button>
      </div>
    </div>
  );
}

export function StreamToday({
  summary,
  entities,
  isInboxZero = false,
  isLive,
  frameless = false,
  onRefresh,
  onSelectEntity,
  onSwitchToThreads,
  onOpenZones,
}: {
  summary?: DaySummaryWithOob;
  entities: StreamEntity[];
  isInboxZero?: boolean;
  isLive: boolean;
  frameless?: boolean;
  onRefresh: () => void;
  onSelectEntity: (code: string) => void;
  onSwitchToThreads: () => void;
  onOpenZones: () => void;
}) {
  const [chronoFilter, setChronoFilter] =
    React.useState<ChronologyFilter>("all");
  const [copiedDigest, setCopiedDigest] = React.useState(false);
  const {
    pendingEntities,
    activeRuns,
    completedMerges,
    outOfBand,
    outOfBandCount,
    openTasks,
    insights,
    greenBatch,
    filteredChronoEvents,
  } = useTodaySnapshot(summary, entities, chronoFilter);
  const handleCopyDigest = useTodayDigest(entities, summary, setCopiedDigest);
  const { nextMove, nextMoveCollisions, collisionClusters } =
    useTodayCollisionSummary(insights);

  return (
    <ScrollFade
      axis="y"
      fadeSize={26}
      className={
        frameless
          ? "min-h-0 flex-1 overflow-y-auto no-scrollbar px-4 py-4 pb-8"
          : "min-h-0 flex-1 overflow-y-auto no-scrollbar px-6 py-6 sm:px-8"
      }
    >
      <div
        className={frameless ? "space-y-4" : "mx-auto max-w-[860px] space-y-5"}
      >
        {!frameless && (
          <TodayHeader
            isInboxZero={isInboxZero}
            isLive={isLive}
            copiedDigest={copiedDigest}
            handleCopyDigest={handleCopyDigest}
            onOpenZones={onOpenZones}
            onRefresh={onRefresh}
          />
        )}

        <TodayNextMoveHero
          nextMove={nextMove}
          nextMoveCollisions={nextMoveCollisions}
          greenBatchCount={greenBatch.compatible.length}
          copiedDigest={copiedDigest}
          onCopyDigest={handleCopyDigest}
          onSelectEntity={onSelectEntity}
        />

        <TodayTelemetryStrip
          pendingCount={pendingEntities.length}
          activeCollisionsCount={insights.activeCollisions.length}
          openTasksCount={openTasks.length}
          activeRunsCount={activeRuns.length}
          budget={insights.budget}
          completedMerges={completedMerges}
          outOfBandCount={outOfBandCount}
        />

        <TodayCollisionMap
          collisionClusters={collisionClusters}
          totalCollisionPairs={insights.activeCollisions.length}
          nextMoveCode={nextMove?.entity.code}
          onSelectEntity={onSelectEntity}
        />

        <TodayActiveRunsCard
          activeRuns={activeRuns}
          onSelectEntity={onSelectEntity}
        />

        <TodayChronologyCard
          events={filteredChronoEvents}
          chronoFilter={chronoFilter}
          hasOutOfBand={outOfBand.length > 0}
          onFilterChange={setChronoFilter}
          onSelectEntity={onSelectEntity}
          onSwitchToThreads={onSwitchToThreads}
        />

        <TodayOutOfBandCard
          outOfBand={outOfBand}
          outOfBandCount={outOfBandCount}
          onSelectEntity={onSelectEntity}
        />
      </div>
    </ScrollFade>
  );
}
