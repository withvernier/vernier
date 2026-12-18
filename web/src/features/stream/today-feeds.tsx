import {
  AlertTriangle,
  ArrowRight,
  Box,
  ChevronRight,
  Clock,
  GitCommitHorizontal,
} from "lucide-react";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
import { cn } from "@/lib/cn";
import { formatShortDate, formatTime, t, useT } from "@/lib/i18n";
import { parsePriorityPrefix } from "@/lib/stream-items";
import type { ShiftEvent } from "@/lib/vernier-insights";
import type { DayOutOfBandItem } from "./stream-today";

export type ChronologyFilter = "all" | "merge" | "decision" | "oob";

export function formatLocalTime(iso?: string | null): string {
  if (!iso) return "";
  const ts = Date.parse(iso);
  if (!Number.isFinite(ts)) return iso;
  const now = Date.now();
  const diffMin = Math.round((now - ts) / 60_000);
  const d = new Date(ts);
  const hhmm = formatTime(d);
  if (diffMin >= 0 && diffMin < 2) return t("today.justNow", { time: hhmm });
  if (diffMin >= 2 && diffMin < 60) return t("today.minAgo", { min: diffMin, time: hhmm });
  if (diffMin >= 60 && diffMin < 18 * 60) {
    const h = Math.floor(diffMin / 60);
    return t("today.hoursAgo", { hours: h, time: hhmm });
  }
  const day = formatShortDate(d);
  return `${day}, ${hhmm}`;
}

function ChronologyEventRow({
  ev,
  onSelectEntity,
}: {
  ev: ShiftEvent;
  onSelectEntity: (code: string) => void;
}) {
  const { priority, cleanTitle } = parsePriorityPrefix(ev.title);
  const clickable = /^VRN-\d+|^MAIL-\d+|^PROP-\d+/i.test(ev.code);
  const rowContent = (
    <>
      <div className="flex items-start gap-2.5 min-w-0 flex-1">
        <span
          className={cn(
            "mt-1.5 size-1.5 shrink-0 rounded-full",
            ev.tone === "good"
              ? "bg-success-fg"
              : ev.tone === "danger"
                ? "bg-danger-fg"
                : "bg-info-fg",
          )}
        />
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-1.5 min-w-0">
            <span className="shrink-0 font-mono text-[11.5px] font-semibold text-foreground">
              {ev.code}
            </span>
            {priority && (
              <span className="shrink-0 rounded bg-surface-subtle px-1 py-0 font-mono text-[9.5px] font-semibold text-muted-foreground">
                {priority}
              </span>
            )}
            <span className="truncate text-[13px] font-medium text-foreground">
              {cleanTitle}
            </span>
          </div>
          <div className="mt-0.5 text-[11.5px] text-muted-foreground">{ev.detail}</div>
        </div>
      </div>
      <span className="inline-flex shrink-0 items-center gap-1.5 font-mono text-[11px] tabular-nums text-muted-foreground">
        {formatLocalTime(ev.at)}
        {clickable && <ChevronRight className="size-3.5 opacity-60" />}
      </span>
    </>
  );

  return clickable ? (
    <button
      type="button"
      onClick={() => onSelectEntity(ev.code)}
      className="flex w-full items-center justify-between gap-3 px-4 py-2.5 text-left hover:bg-surface-subtle/50 transition-colors cursor-pointer last:rounded-b-2xl"
    >
      {rowContent}
    </button>
  ) : (
    <div className="flex w-full items-center justify-between gap-3 px-4 py-2.5 text-left last:rounded-b-2xl">
      {rowContent}
    </div>
  );
}

export function TodayChronologyCard({
  events,
  chronoFilter,
  hasOutOfBand,
  onFilterChange,
  onSelectEntity,
  onSwitchToThreads,
}: {
  events: ShiftEvent[];
  chronoFilter: ChronologyFilter;
  hasOutOfBand: boolean;
  onFilterChange: (next: ChronologyFilter) => void;
  onSelectEntity: (code: string) => void;
  onSwitchToThreads: () => void;
}) {
  const tr = useT();
  const tabs: { id: ChronologyFilter; label: string }[] = [
    { id: "all", label: tr("today.filterAll") },
    { id: "merge", label: tr("today.filterMerges") },
    { id: "decision", label: tr("today.filterDecisions") },
    ...(hasOutOfBand ? [{ id: "oob" as const, label: "Git · main" }] : []),
  ];

  return (
    <Card data-today-chronology="true">
      <CardHeader className="border-b border-border-subtle py-3 flex-wrap gap-2">
        <CardTitle className="flex items-center gap-2">
          <Clock className="size-4 text-muted-foreground" />
          {tr("today.chronologyTitle")}
          <span className="font-mono text-[11px] font-normal text-muted-foreground tabular-nums">
            ({events.length})
          </span>
        </CardTitle>
        <div className="flex flex-wrap items-center gap-1.5">
          <SegmentedTrack>
            {tabs.map((tab) => (
              <SegmentedItem
                key={tab.id}
                active={chronoFilter === tab.id}
                onClick={() => onFilterChange(tab.id)}
              >
                {tab.label}
              </SegmentedItem>
            ))}
          </SegmentedTrack>
          <button
            type="button"
            onClick={onSwitchToThreads}
            className="inline-flex items-center gap-1 text-[11.5px] font-medium text-muted-foreground hover:text-foreground transition-colors cursor-pointer"
          >
            {tr("today.toStream")}
            <ArrowRight className="size-3" />
          </button>
        </div>
      </CardHeader>
      <CardContent className="divide-y divide-border-subtle p-0">
        {events.length > 0 ? (
          events.map((ev) => (
            <ChronologyEventRow key={ev.id} ev={ev} onSelectEntity={onSelectEntity} />
          ))
        ) : (
          <div className="px-4 py-6 text-center text-[12.5px] text-muted-foreground">
            {tr("today.chronologyEmpty")}
          </div>
        )}
      </CardContent>
    </Card>
  );
}

function OutOfBandRow({
  oob,
  onSelectEntity,
}: {
  oob: DayOutOfBandItem;
  onSelectEntity: (code: string) => void;
}) {
  const targetCode =
    typeof oob.letter_id === "number" && oob.letter_id > 0 ? `MAIL-${oob.letter_id}` : null;
  const shortSha = oob.commit_sha ? oob.commit_sha.slice(0, 7) : "commit";
  const c4List = Array.isArray(oob.affected_c4) ? oob.affected_c4 : [];

  const content = (
    <>
      <div className="min-w-0 flex-1 space-y-1">
        <div className="flex flex-wrap items-center gap-2">
          <span className="rounded-md border border-border-subtle bg-surface-subtle/80 px-1.5 py-0.5 font-mono text-[11px] font-medium text-foreground">
            {shortSha}
          </span>
          <span className="truncate text-[13px] font-medium text-foreground">
            {oob.subject || t("today.commitInBranch", { branch: oob.branch || "main" })}
          </span>
        </div>
        <div className="flex flex-wrap items-center gap-1.5 text-[11px] text-muted-foreground">
          <span className="font-mono">{oob.author || "git"}</span>
          <span>·</span>
          <span className="font-mono">{oob.branch || "main"}</span>
          {oob.detected_at && (
            <>
              <span>·</span>
              <span className="font-mono">{formatLocalTime(oob.detected_at)}</span>
            </>
          )}
          {c4List.slice(0, 3).map((compId) => (
            <span
              key={`${oob.id}-${compId}`}
              className="inline-flex items-center gap-1 rounded-md border border-c4-border/75 bg-c4-bg/45 px-1.5 py-0.5 font-mono text-[10px] font-medium text-c4-fg"
            >
              <Box className="size-2.5" />
              {compId}
            </span>
          ))}
          {c4List.length > 3 && <span className="font-mono text-[10px]">+{c4List.length - 3}</span>}
        </div>
      </div>
      {targetCode && (
        <span className="inline-flex shrink-0 items-center gap-1 font-mono text-[11px] text-muted-foreground">
          {targetCode}
          <ChevronRight className="size-3.5" />
        </span>
      )}
    </>
  );

  return targetCode ? (
    <button
      type="button"
      onClick={() => onSelectEntity(targetCode)}
      className="flex w-full items-center justify-between gap-3 px-4 py-3 text-left hover:bg-surface-subtle/50 transition-colors cursor-pointer last:rounded-b-2xl"
    >
      {content}
    </button>
  ) : (
    <div className="flex w-full items-center justify-between gap-3 px-4 py-3 text-left last:rounded-b-2xl">
      {content}
    </div>
  );
}

export function TodayOutOfBandCard({
  outOfBand,
  outOfBandCount,
  onSelectEntity,
}: {
  outOfBand: DayOutOfBandItem[];
  outOfBandCount: number;
  onSelectEntity: (code: string) => void;
}) {
  const tr = useT();
  if (outOfBand.length === 0) return null;
  return (
    <Card data-today-oob-card="true">
      <CardHeader className="border-b border-border-subtle py-3">
        <CardTitle className="flex items-center gap-2">
          <GitCommitHorizontal className="size-4 text-warning-fg" />
          {tr("today.oobTitle")}
        </CardTitle>
        <span className="inline-flex items-center gap-1 rounded-full border border-warning-border/80 bg-warning-bg/50 px-2 py-0.5 font-mono text-[11px] font-medium text-warning-fg">
          <AlertTriangle className="size-3" />
          {outOfBandCount}
        </span>
      </CardHeader>
      <CardContent className="divide-y divide-border-subtle p-0">
        {outOfBand.slice(0, 8).map((oob) => (
          <OutOfBandRow key={oob.id} oob={oob} onSelectEntity={onSelectEntity} />
        ))}
      </CardContent>
    </Card>
  );
}
