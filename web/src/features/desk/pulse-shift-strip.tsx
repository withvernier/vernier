import { Activity, CalendarClock, ChevronRight } from "lucide-react";
import * as React from "react";
import { cn } from "@/lib/cn";
import { type Locale, useLocale } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";

export interface PulseShiftMetrics {
  activeRunsCount: number;
  waitingCount: number;
  mergeReadyCount: number;
  collisionCount: number;
  firstActiveCode?: string;
}

export interface PulseShiftStripProps extends PulseShiftMetrics {
  onOpenChat?: () => void;
  onOpenToday?: () => void;
  onOpenEntity?: (code: string) => void;
  className?: string;
}

interface PulseShiftCopy {
  regionLabel: string;
  idle: string;
  agents: (count: number) => string;
  waiting: (count: number) => string;
  mergeReady: (count: number) => string;
  collisions: (count: number) => string;
  shiftLink: string;
  shiftTitle: string;
  fleetTitle: string;
  focusActiveTitle: (code: string) => string;
}

function ruPlural(count: number, one: string, few: string, many: string): string {
  const mod100 = Math.abs(count) % 100;
  const mod10 = mod100 % 10;
  if (mod100 >= 11 && mod100 <= 19) return many;
  if (mod10 === 1) return one;
  if (mod10 >= 2 && mod10 <= 4) return few;
  return many;
}

const PULSE_COPY: Partial<Record<Locale, PulseShiftCopy>> = {
  en: {
    regionLabel: "Shift pulse",
    idle: "Quiet · no active agents",
    agents: (n) => (n === 1 ? "1 agent active" : `${n} agents active`),
    waiting: (n) => (n === 1 ? "1 decision" : `${n} decisions`),
    mergeReady: (n) => `${n} ready to merge`,
    collisions: (n) => (n === 1 ? "1 overlap" : `${n} overlaps`),
    shiftLink: "Shift",
    shiftTitle: "Open shift review (S)",
    fleetTitle: "Open live agents and chat",
    focusActiveTitle: (code) => `Focus active task ${code}`,
  },
  ru: {
    regionLabel: "Пульс смены",
    idle: "Тихо · активных агентов нет",
    agents: (n) => `${n} ${ruPlural(n, "агент", "агента", "агентов")}`,
    waiting: (n) => `${n} ${ruPlural(n, "решение", "решения", "решений")}`,
    mergeReady: (n) => `к слиянию ${n}`,
    collisions: (n) =>
      `${n} ${ruPlural(n, "пересечение", "пересечения", "пересечений")}`,
    shiftLink: "Смена",
    shiftTitle: "Открыть разбор смены (S)",
    fleetTitle: "Открыть живой флот и чат",
    focusActiveTitle: (code) => `Открыть активную задачу ${code}`,
  },
};

export function derivePulseShiftMetrics(params: {
  entities: readonly StreamEntity[];
  waitingItems: readonly StreamEntity[];
  inWorkItems: readonly StreamEntity[];
  mergeBatchCount: number;
  activeCollisionsByCode: ReadonlyMap<string, ReadonlyArray<{ id: string }>>;
}): PulseShiftMetrics {
  const {
    entities,
    waitingItems,
    inWorkItems,
    mergeBatchCount,
    activeCollisionsByCode,
  } = params;

  let activeRunsCount = 0;
  let firstActiveCode: string | undefined;

  for (const item of inWorkItems) {
    if (item.runs.length > 0 && !firstActiveCode) {
      firstActiveCode = item.code;
    }
  }
  for (const entity of entities) {
    if (entity.runs.length > 0) {
      activeRunsCount += entity.runs.length;
      if (!firstActiveCode) firstActiveCode = entity.code;
    }
  }

  let singleMergeReadyCount = 0;
  for (const item of waitingItems) {
    if (
      item.kind === "merge" &&
      item.liveRef?.merge?.canMerge &&
      !item.liveRef?.merge?.mergeBlocked
    ) {
      singleMergeReadyCount += 1;
    }
  }

  const seenCollisions = new Set<string>();
  for (const list of activeCollisionsByCode.values()) {
    for (const collision of list) {
      seenCollisions.add(collision.id);
    }
  }

  return {
    activeRunsCount,
    waitingCount: waitingItems.length,
    mergeReadyCount: Math.max(mergeBatchCount, singleMergeReadyCount),
    collisionCount: seenCollisions.size,
    firstActiveCode,
  };
}

function PulseFleetMarker({
  activeRunsCount,
  collisionCount,
  firstActiveCode,
  copy,
  onOpenChat,
  onOpenEntity,
}: {
  activeRunsCount: number;
  collisionCount: number;
  firstActiveCode?: string;
  copy: PulseShiftCopy;
  onOpenChat?: () => void;
  onOpenEntity?: (code: string) => void;
}) {
  const hasCollision = collisionCount > 0;
  const label =
    activeRunsCount > 0
      ? copy.agents(activeRunsCount)
      : copy.collisions(collisionCount);
  const handleClick = onOpenChat
    ? onOpenChat
    : firstActiveCode && onOpenEntity
      ? () => onOpenEntity(firstActiveCode)
      : undefined;
  const title = onOpenChat
    ? copy.fleetTitle
    : firstActiveCode
      ? copy.focusActiveTitle(firstActiveCode)
      : label;

  const dot = (
    <span
      aria-hidden="true"
      className={cn(
        "size-1.5 shrink-0 rounded-full",
        hasCollision ? "bg-warning-fg" : "bg-info-fg",
      )}
    />
  );

  const content = (
    <>
      {dot}
      <Activity className="size-3 shrink-0 opacity-80" aria-hidden="true" />
      <span className="whitespace-nowrap font-medium tabular-nums">{label}</span>
    </>
  );

  if (handleClick) {
    return (
      <button
        type="button"
        title={title}
        data-pulse-fleet-marker="true"
        onClick={handleClick}
        className={cn(
          "inline-flex shrink-0 whitespace-nowrap items-center gap-1.5 rounded-md px-1.5 py-0.5 transition-colors cursor-pointer",
          hasCollision
            ? "text-warning-fg hover:bg-warning-bg/45"
            : "text-foreground-secondary hover:bg-surface-hover/70 hover:text-foreground",
        )}
      >
        {content}
      </button>
    );
  }

  return (
    <span
      title={title}
      data-pulse-fleet-marker="true"
      className={cn(
        "inline-flex shrink-0 whitespace-nowrap items-center gap-1.5 px-1 py-0.5",
        hasCollision ? "text-warning-fg" : "text-foreground-secondary",
      )}
    >
      {content}
    </span>
  );
}

interface PulseFact {
  key: string;
  text: string;
  toneClass: string;
}

function buildPulseSecondaryFacts(params: {
  activeRunsCount: number;
  waitingCount: number;
  mergeReadyCount: number;
  collisionCount: number;
  copy: PulseShiftCopy;
}): PulseFact[] {
  const { activeRunsCount, waitingCount, mergeReadyCount, collisionCount, copy } = params;
  const facts: PulseFact[] = [];
  if (waitingCount > 0) {
    facts.push({ key: "waiting", text: copy.waiting(waitingCount), toneClass: "text-warning-fg" });
  }
  if (mergeReadyCount > 0) {
    facts.push({ key: "merge", text: copy.mergeReady(mergeReadyCount), toneClass: "text-l4-fg" });
  }
  if (activeRunsCount > 0 && collisionCount > 0) {
    facts.push({
      key: "collisions",
      text: copy.collisions(collisionCount),
      toneClass: "text-warning-fg",
    });
  }
  return facts;
}

/**
 * Quiet Precision 1-line ambient pulse strip for the top of StreamSheet (Zoom 0).
 * Surfaces live fleet activity, pending decisions, and merge-ready facts without loud chrome.
 */
export function PulseShiftStrip({
  activeRunsCount,
  waitingCount,
  mergeReadyCount = 0,
  collisionCount = 0,
  firstActiveCode,
  onOpenChat,
  onOpenToday,
  onOpenEntity,
  className,
}: PulseShiftStripProps) {
  const [locale] = useLocale();
  const copy = PULSE_COPY[locale] ?? PULSE_COPY.en!;

  const hasFleetSignal = activeRunsCount > 0 || collisionCount > 0;
  const isIdle =
    activeRunsCount === 0 &&
    waitingCount === 0 &&
    mergeReadyCount === 0 &&
    collisionCount === 0;
  const pulseState = isIdle
    ? "idle"
    : collisionCount > 0 || waitingCount > 0
      ? "attention"
      : "active";
  const secondaryFacts = buildPulseSecondaryFacts({
    activeRunsCount,
    waitingCount,
    mergeReadyCount,
    collisionCount,
    copy,
  });

  return (
    <div
      role="region"
      aria-label={copy.regionLabel}
      data-pulse-shift-strip="true"
      data-pulse-state={pulseState}
      data-pulse-agents={activeRunsCount}
      data-pulse-waiting={waitingCount}
      data-pulse-merge-ready={mergeReadyCount}
      data-pulse-collisions={collisionCount}
      className={cn(
        "shrink-0 flex min-h-7 items-center justify-between gap-2 border-b border-border-subtle/70 bg-surface-subtle/30 px-3 py-1.5 text-[11px] leading-tight",
        className,
      )}
    >
      <div
        data-pulse-facts="true"
        className="flex min-w-0 flex-1 flex-wrap items-center gap-x-2 gap-y-1"
      >
        {isIdle ? (
          <span
            data-pulse-idle="true"
            title={copy.idle}
            className="inline-flex min-w-0 items-center gap-1.5 text-muted-foreground"
          >
            <span aria-hidden="true" className="size-1.5 shrink-0 rounded-full bg-muted-foreground/45" />
            <span className="whitespace-nowrap">{copy.idle}</span>
          </span>
        ) : (
          <>
            {hasFleetSignal && (
              <PulseFleetMarker
                activeRunsCount={activeRunsCount}
                collisionCount={collisionCount}
                firstActiveCode={firstActiveCode}
                copy={copy}
                onOpenChat={onOpenChat}
                onOpenEntity={onOpenEntity}
              />
            )}
            {secondaryFacts.map((fact) => (
              <span
                key={fact.key}
                data-pulse-fact={fact.key}
                title={fact.text}
                className={cn(
                  "shrink-0 whitespace-nowrap font-medium tabular-nums",
                  fact.toneClass,
                )}
              >
                {fact.text}
              </span>
            ))}
          </>
        )}
      </div>

      {onOpenToday && (
        <button
          type="button"
          title={copy.shiftTitle}
          data-pulse-open-today="true"
          onClick={onOpenToday}
          className="inline-flex shrink-0 whitespace-nowrap items-center gap-1 rounded-md px-1.5 py-0.5 text-[11px] font-medium text-muted-foreground transition-colors hover:bg-surface-hover/70 hover:text-foreground cursor-pointer"
        >
          <CalendarClock className="size-3 shrink-0 opacity-75" aria-hidden="true" />
          <span>{copy.shiftLink}</span>
          <ChevronRight className="size-3 shrink-0 opacity-60" aria-hidden="true" />
        </button>
      )}
    </div>
  );
}
