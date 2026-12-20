import { QueryClient, QueryClientContext } from "@tanstack/react-query";
import { Check, ChevronRight, Terminal } from "lucide-react";
import * as React from "react";
import { isDeskLiveMode } from "@/api/desk/sse";
import type { RawTask } from "@/api/desk/types";
import { useGetState } from "@/api/generated/desk";
import { CopyChip } from "@/components/ui/copy-chip";
import { MarkdownProse } from "@/components/ui/markdown";
import { TaskTimeline } from "@/features/task-timeline/task-timeline";
import { isTextRedundantWithBody } from "@/features/task-timeline/task-timeline-prose";
import { hasTimeline } from "@/features/task-timeline/timeline";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import { parsePriorityPrefix, type StreamEntity } from "@/lib/stream-items";
import type { EntitySheetProps } from "./use-entity-sheet";

const INERT_GROUP_QUERY_CLIENT = new QueryClient({
  defaultOptions: {
    queries: {
      enabled: false,
      retry: false,
      staleTime: Infinity,
    },
  },
});

const MAX_VISIBLE_GROUP_CHILDREN = 8;

function isChildDone(entity: StreamEntity): boolean {
  return (
    entity.state === "evidence_complete" ||
    entity.state === "done" ||
    entity.closedStatus === "done" ||
    entity.closedStatus === "merged"
  );
}

function findGroupChildren(
  entity: StreamEntity,
  allEntities: StreamEntity[],
): StreamEntity[] {
  const keys = new Set<string>();
  const addKey = (val?: string | null) => {
    const trimmed = val?.trim();
    if (trimmed) keys.add(trimmed.toUpperCase());
  };
  addKey(entity.id);
  addKey(entity.code);
  addKey(entity.taskItem?.id);

  return allEntities.filter((candidate) => {
    if (candidate.id === entity.id && candidate.code === entity.code) {
      return false;
    }
    const parentRef = (
      candidate.parentTaskId ??
      candidate.taskItem?.parent ??
      ""
    ).trim();
    return Boolean(parentRef && keys.has(parentRef.toUpperCase()));
  });
}

function GroupChildStatusDot({ child }: { child: StreamEntity }) {
  if (isChildDone(child)) {
    return (
      <span
        aria-hidden="true"
        className="inline-flex size-4 shrink-0 items-center justify-center rounded-full border border-success-border bg-success-bg text-success-fg"
      >
        <Check className="size-2.5" />
      </span>
    );
  }
  if (child.closedStatus) {
    return (
      <span
        aria-hidden="true"
        className="inline-block size-2 shrink-0 rounded-full bg-muted-foreground/50"
      />
    );
  }
  if (child.isPending) {
    return (
      <span
        aria-hidden="true"
        className="inline-block size-2 shrink-0 rounded-full bg-warning-fg"
      />
    );
  }
  return (
    <span
      aria-hidden="true"
      className="inline-block size-2 shrink-0 rounded-full bg-info-fg"
    />
  );
}

function GroupMetricsGrid({
  inProgressCount,
  waitingCount,
  doneCount,
}: {
  inProgressCount: number;
  waitingCount: number;
  doneCount: number;
}) {
  const t = useT();
  return (
    <div className="grid grid-cols-3 gap-2">
      <div
        data-group-metric="in-progress"
        className="rounded-xl border border-border-subtle bg-surface-subtle/50 px-3 py-2"
      >
        <div className="font-mono text-[15px] font-semibold tabular-nums text-info-fg">
          {inProgressCount}
        </div>
        <div className="text-[11px] text-muted-foreground">{t("stream.sectionInWork")}</div>
      </div>
      <div
        data-group-metric="waiting"
        className="rounded-xl border border-border-subtle bg-surface-subtle/50 px-3 py-2"
      >
        <div className="font-mono text-[15px] font-semibold tabular-nums text-warning-fg">
          {waitingCount}
        </div>
        <div className="text-[11px] text-muted-foreground">{t("stream.sectionWaiting")}</div>
      </div>
      <div
        data-group-metric="done"
        className="rounded-xl border border-border-subtle bg-surface-subtle/50 px-3 py-2"
      >
        <div className="font-mono text-[15px] font-semibold tabular-nums text-success-fg">
          {doneCount}
        </div>
        <div className="text-[11px] text-muted-foreground">{t("sheet.groupDone")}</div>
      </div>
    </div>
  );
}

function GroupChildrenList({
  items,
  onOpenRelatedTask,
}: {
  items: StreamEntity[];
  onOpenRelatedTask: EntitySheetProps["onOpenRelatedTask"];
}) {
  const t = useT();
  const [showAll, setShowAll] = React.useState(false);

  if (items.length === 0) {
    return (
      <div
        data-group-empty="true"
        className="rounded-xl border border-dashed border-border bg-surface-subtle/35 px-3.5 py-3 text-[12px] text-muted-foreground"
      >
        {t("sheet.groupEmpty")}
      </div>
    );
  }

  const visibleChildren = showAll
    ? items
    : items.slice(0, MAX_VISIBLE_GROUP_CHILDREN);
  const hiddenCount = Math.max(0, items.length - MAX_VISIBLE_GROUP_CHILDREN);

  return (
    <div className="overflow-hidden rounded-xl border border-border-subtle bg-surface divide-y divide-border-subtle">
      {visibleChildren.map((child) => {
        const { cleanTitle } = parsePriorityPrefix(child.title);
        return (
          <button
            key={child.code}
            type="button"
            data-group-child={child.code}
            onClick={() => onOpenRelatedTask(child.code)}
            className="flex w-full items-center gap-2.5 px-3 py-2 text-left text-[12px] transition-colors hover:bg-surface-subtle/60 cursor-pointer"
          >
            <GroupChildStatusDot child={child} />
            <span className="shrink-0 font-mono text-[11px] font-semibold text-foreground">
              {child.code}
            </span>
            <span className="min-w-0 flex-1 truncate text-foreground-secondary">
              {cleanTitle}
            </span>
            <ChevronRight className="size-3.5 shrink-0 text-muted-foreground" />
          </button>
        );
      })}
      {hiddenCount > 0 && (
        <button
          type="button"
          data-group-children-toggle="true"
          onClick={() => setShowAll((v) => !v)}
          className="flex w-full items-center justify-center px-3 py-1.5 text-[11px] font-medium text-muted-foreground transition-colors hover:bg-surface-subtle/60 hover:text-foreground cursor-pointer"
        >
          {showAll ? t("common.collapse") : t("sheet.showAllPlus", { count: hiddenCount })}
        </button>
      )}
    </div>
  );
}

function mapRawGroupChild(raw: RawTask): StreamEntity {
  const code = `VRN-${raw.number}`;
  const state = raw.state || "open";
  return {
    id: raw.id,
    code,
    number: raw.number,
    title: raw.title || code,
    kind: raw.kind === "group" ? "group" : "work",
    level: "L2",
    risk: "low",
    riskReason: "",
    origin: "internal",
    isPending: false,
    state,
    closedStatus: raw.closed_status ?? null,
    closedReason: raw.closed_reason ?? null,
    verdict: raw.verdict ?? null,
    unread: false,
    time: "",
    author: "",
    summary: "",
    branch: raw.branch || "",
    parentTaskId: raw.parent ?? null,
    paths: [],
    unblocks: [],
    openspecFiles: [],
    parts: [],
    runs: [],
    inputChecks: [],
    history: [],
    letters: [],
    timeline: [],
    markdownBody: "",
    hasConversation: false,
    hasDiff: false,
  };
}

function useGroupChildren(
  entity: StreamEntity,
  allEntities: StreamEntity[],
): StreamEntity[] {
  const contextClient = React.useContext(QueryClientContext);
  const directChildren = React.useMemo(
    () => findGroupChildren(entity, allEntities),
    [entity, allEntities],
  );
  const shouldHydrate =
    entity.kind === "group" &&
    Boolean(contextClient) &&
    isDeskLiveMode();

  const fullSummaryQuery = useGetState(
    { mode: "summary", closed_limit: 1000, include_sources: false },
    {
      query: {
        enabled: shouldHydrate,
        retry: false,
        staleTime: 60_000,
      },
    },
    contextClient ?? INERT_GROUP_QUERY_CLIENT,
  );

  return React.useMemo(() => {
    const byCode = new Map<string, StreamEntity>();
    for (const child of directChildren) {
      byCode.set(child.code.toUpperCase(), child);
    }

    const rawData = fullSummaryQuery.data?.data as { tasks?: RawTask[] } | undefined;
    const rawTasks = Array.isArray(rawData?.tasks) ? rawData.tasks : [];
    if (rawTasks.length > 0) {
      const keys = new Set<string>();
      const addKey = (val?: string | null) => {
        const trimmed = val?.trim();
        if (trimmed) keys.add(trimmed.toUpperCase());
      };
      addKey(entity.id);
      addKey(entity.code);
      addKey(entity.taskItem?.id);

      for (const task of rawTasks) {
        const parentRef = (task.parent ?? "").trim().toUpperCase();
        if (!parentRef || !keys.has(parentRef)) continue;
        const code = `VRN-${task.number}`;
        if (!byCode.has(code)) {
          byCode.set(code, mapRawGroupChild(task));
        }
      }
    }

    return Array.from(byCode.values()).sort((a, b) => a.number - b.number);
  }, [directChildren, fullSummaryQuery.data, entity.id, entity.code, entity.taskItem?.id]);
}

function GroupSummaryCard({
  entity,
  allEntities,
  onOpenRelatedTask,
}: Pick<EntitySheetProps, "entity" | "allEntities" | "onOpenRelatedTask">) {
  const t = useT();
  const children = useGroupChildren(entity, allEntities);

  const total = children.length;
  const doneCount = children.filter(isChildDone).length;
  const waitingCount = children.filter(
    (c) => !isChildDone(c) && !c.closedStatus && c.isPending,
  ).length;
  const inProgressCount = children.filter(
    (c) => !isChildDone(c) && !c.closedStatus && !c.isPending,
  ).length;
  const percent = total > 0 ? Math.round((doneCount / total) * 100) : 0;

  return (
    <section data-group-summary="true" className="space-y-3">
      <div className="flex items-center justify-between gap-2 text-[11.5px] text-muted-foreground">
        <span>
          {t("footer.taskGroup")}
          {total > 0 ? t("sheet.groupProgressSuffix", { percent }) : ""}
        </span>
        <span
          data-group-progress-ratio="true"
          className="font-mono font-semibold tabular-nums text-foreground"
        >
          {doneCount}/{total}
        </span>
      </div>

      <div
        data-group-progress="true"
        role="progressbar"
        aria-valuenow={percent}
        aria-valuemin={0}
        aria-valuemax={100}
        className="h-1.5 w-full overflow-hidden rounded-full bg-border-subtle"
      >
        <div
          className="h-full rounded-full bg-success-fg transition-all"
          style={{ width: `${percent}%` }}
        />
      </div>

      <GroupMetricsGrid
        inProgressCount={inProgressCount}
        waitingCount={waitingCount}
        doneCount={doneCount}
      />
      <GroupChildrenList
        items={children}
        onOpenRelatedTask={onOpenRelatedTask}
      />
    </section>
  );
}

/**
 * Clean Editorial Title + Gate-Adaptive Primary Content block.
 * Decision Passport sits directly beneath the title & status line so risks, collisions,
 * and Plan/Diff launchers are immediately above the fold on both desktop and mobile.
 */
export function EntityOverview({
  entity,
  allEntities,
  onOpenRelatedTask,
  blockerNotice,
  heroSlot,
  caliperSlot,
  passportSlot,
  hideProvenance,
}: Pick<EntitySheetProps, "entity" | "allEntities" | "onOpenRelatedTask"> & {
  blockerNotice?: React.ReactNode;
  heroSlot?: React.ReactNode;
  caliperSlot?: React.ReactNode;
  passportSlot?: React.ReactNode;
  hideProvenance?: boolean;
}) {
  const t = useT();
  const { priority, cleanTitle } = parsePriorityPrefix(entity.title);
  const summaryRedundantWithFirstLetter = Boolean(
    entity.summary &&
      entity.letters.length > 0 &&
      isTextRedundantWithBody(entity.summary, entity.letters[0]?.body),
  );

  return (
    <div className="space-y-3.5">
      {hasTimeline(entity) ? (
        <TaskTimeline
          key={entity.code}
          entity={entity}
          allEntities={allEntities}
          onOpenRelatedTask={onOpenRelatedTask}
          blockerNotice={blockerNotice}
          heroSlot={heroSlot}
          caliperSlot={caliperSlot}
          passportSlot={passportSlot}
          hideProvenance={hideProvenance}
        />
      ) : (
        <>
          <h2 className="text-[19px] font-semibold leading-[1.28] tracking-[-0.02em] text-foreground [overflow-wrap:anywhere]">
            {priority && (
              <span
                className={cn(
                  "mr-2 inline-flex align-[2px] items-center rounded border px-1.5 py-0.5 font-mono text-[10px] font-semibold leading-none",
                  priority === "P0"
                    ? "border-danger-border/80 bg-danger-bg/60 text-danger-fg"
                    : priority === "P1"
                      ? "border-border bg-surface-subtle text-foreground-secondary"
                      : "border-border-subtle bg-surface-subtle/60 text-muted-foreground",
                )}
              >
                {priority}
              </span>
            )}
            {cleanTitle}
          </h2>
          {blockerNotice}
          {entity.summary &&
            !summaryRedundantWithFirstLetter &&
            entity.summary.trim().toLowerCase() !== cleanTitle.toLowerCase() &&
            (entity.summary.includes("`") ? (
              <MarkdownProse
                content={entity.summary}
                className="text-[13px] leading-[1.58] text-foreground/90"
              />
            ) : (
              <p className="text-[13px] leading-[1.58] text-foreground/90">
                {entity.summary}
              </p>
            ))}
          {entity.kind === "group" ? (
            <GroupSummaryCard
              key={entity.code}
              entity={entity}
              allEntities={allEntities}
              onOpenRelatedTask={onOpenRelatedTask}
            />
          ) : (
            <>
              {heroSlot}
              {caliperSlot ?? passportSlot}
            </>
          )}
        </>
      )}

      {/* Needs-plan command bar */}
      {entity.kind !== "group" &&
        !entity.closedStatus &&
        entity.state === "needs_plan" &&
        entity.parts.length === 0 && (
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-warning-border bg-warning-bg/35 px-4 py-2.5 text-[12px]">
            <span className="inline-flex items-center gap-1.5 font-medium text-warning-fg">
              <Terminal className="size-3.5 shrink-0" />
              {t("sheet.needsPlanBanner")}
            </span>
            <CopyChip
              kind="cmd"
              value={`vrn agent context ${entity.code}`}
              className="bg-surface text-[11.5px]"
            />
          </div>
        )}
    </div>
  );
}
