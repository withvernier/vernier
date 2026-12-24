import {
  ACTIONABILITY_PATH,
  type ActionabilityPage,
  type BoundActionabilityCommand,
  type TaskActionability,
  fetchActionability,
  getActionabilityCommand,
  isActionabilityUnavailable,
  matchesActionabilityCommand,
  paginateActionabilitySnapshot,
  subscribeActionabilityUpdates,
} from "@/api/desk/actionability";
import { resolveDeskUrl, useAuthRequired } from "@/api/desk/auth-session";
import { useCurrentUserSnapshot } from "@/api/desk/capabilities";
import { getDeskApiError } from "@/api/desk/http-helpers";
import { normalizeMinRev } from "@/api/desk/sse-state-sync";
import type { RawDeskData } from "@/api/desk/types";
import { Button } from "@/components/ui/button";
import { useLocale, useT } from "@/lib/i18n";
import { formatTaskKey } from "@/lib/task-prefix";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import { ActionabilityCard } from "./actionability-card";
import {
  type ActionabilityGroup,
  type ActionabilitySnapshot,
  type ActionabilityTask,
  adaptActionabilitySnapshot,
} from "./actionability-model";
import { ActionabilityQueue } from "./actionability-queue";
import { SignalsSection } from "./signals-section";

const PAGE_SIZE = 50;
const COPY = {
  en: {
    select: "Select a task to see its next step.",
    loadError: "Could not load task actionability.",
    fallback:
      "Showing the local Desk snapshot. Actions require a live projection.",
    stale: "Desk has changed. Check the refreshed action.",
    actionError: "Could not open or run the action.",
    previous: "Previous page",
    next: "Next page",
    actions: {
      plan: "Prepare plan",
      review_plan: "Review plan",
      review_result: "Review result",
      review_critical: "Review critical request",
      return: "Return for changes",
      start: "Start work",
      submit: "Submit result",
      rework: "Rework part",
      renew_critical: "Renew critical request",
      merge: "Merge",
    },
  },
  ru: {
    select: "Выберите задачу, чтобы увидеть следующий шаг.",
    loadError: "Не удалось загрузить доступные действия.",
    fallback:
      "Показан локальный снимок Desk. Для действий нужна актуальная проекция.",
    stale: "Desk изменился. Проверьте обновлённое действие.",
    actionError: "Не удалось открыть или выполнить действие.",
    previous: "Предыдущая страница",
    next: "Следующая страница",
    actions: {
      plan: "Подготовить план",
      review_plan: "Рассмотреть план",
      review_result: "Рассмотреть результат",
      review_critical: "Рассмотреть критический запрос",
      return: "Вернуть на доработку",
      start: "Начать работу",
      submit: "Отправить результат",
      rework: "Доработать часть",
      renew_critical: "Обновить критический запрос",
      merge: "Слить",
    },
  },
};

type ActionHandler = (command: BoundActionabilityCommand, signal: AbortSignal) => void | Promise<void>;

export type WorkbenchActionPanel = (props: {
  command: BoundActionabilityCommand;
  projection: TaskActionability;
  disabled: boolean;
  execute: (handler: ActionHandler) => Promise<void>;
  close: () => void;
}) => ReactNode;

type ActionabilityWorkbenchProps = {
  snapshot?: ActionabilitySnapshot;
  onAction?: ActionHandler;
  renderActionPanel?: WorkbenchActionPanel;
};

function toQueueTask(
  projection: TaskActionability,
  local: ActionabilityTask | undefined,
  taskPrefix?: string,
): ActionabilityTask {
  const partKeys = [
    ...(projection.primary_part ? [projection.primary_part] : []),
    ...(projection.secondary_parts ?? []).map(({ part }) => part),
  ];
  const code =
    projection.code ??
    (projection.number
      ? formatTaskKey(projection.number, taskPrefix)
      : (local?.code ?? ""));
  return {
    id: projection.task_id,
    code,
    title: projection.title || local?.title || code || projection.task_id,
    group: projection.group,
    parts: partKeys.map((key) => ({
      key,
      text: local?.parts.find((part) => part.key === key)?.text ?? "",
    })),
    primaryAction: null,
    projection: null,
  };
}

function actionLabel(
  command: BoundActionabilityCommand,
  copy: (typeof COPY)[keyof typeof COPY],
) {
  const { action } = command;
  if (typeof action !== "string" && action.label?.trim()) return action.label;
  const kind = typeof action === "string" ? action : action.kind;
  return Object.hasOwn(copy.actions, kind)
    ? copy.actions[kind as keyof typeof copy.actions]
    : kind;
}

export function ActionabilityWorkbench(props: ActionabilityWorkbenchProps) {
  const deskUrl = resolveDeskUrl(ACTIONABILITY_PATH);
  const actor = useCurrentUserSnapshot()?.actor_id;
  const { authRequired } = useAuthRequired();
  const t = useT();
  if (authRequired) return <p role="status">{t("common.loading")}</p>;

  const scope = JSON.stringify([deskUrl, actor]);
  return <ScopedActionabilityWorkbench key={scope} {...props} scope={scope} />;
}

function useActionabilityPage(
  scope: string,
  group: ActionabilityGroup,
  offset: number,
  snapshotRev?: number,
) {
  const client = useQueryClient();
  const [eventRev, setEventRev] = useState(0);
  const latestEventRev = useRef(0);
  const prefix = useMemo(() => ["actionability", scope], [scope]);
  const queryKey = [...prefix, group, offset];
  const options = { group, offset, limit: PAGE_SIZE };
  const page = useQuery({
    queryKey,
    queryFn: async ({ signal }) => {
      try {
        return await fetchActionability(options, signal);
      } catch (error) {
        if (isActionabilityUnavailable(error)) return null;
        throw error;
      }
    },
    retry: false,
    placeholderData: (previous) => previous,
  });
  const minRev = Math.max(snapshotRev ?? 0, eventRev);
  const refresh = () => client.invalidateQueries({ queryKey: prefix });

  useEffect(
    () =>
      subscribeActionabilityUpdates((rev) => {
        if (rev !== undefined) {
          latestEventRev.current = Math.max(latestEventRev.current, rev);
          setEventRev(latestEventRev.current);
        }
        void client.invalidateQueries({ queryKey: prefix });
      }),
    [client, prefix],
  );

  const pageRev = page.data?.rev;
  useEffect(() => {
    if (pageRev !== undefined && pageRev < minRev) {
      void client.invalidateQueries({ queryKey: prefix });
    }
  }, [client, prefix, minRev, pageRev]);

  return { page, options, queryKey, minRev, latestEventRev, refresh };
}

function useBoundAction(
  feed: ReturnType<typeof useActionabilityPage>,
) {
  const client = useQueryClient();
  const active = useRef<AbortController | null>(null);
  const [busy, setBusy] = useState(false);
  const [issue, setIssue] = useState<"stale" | "actionError" | null>(null);
  useEffect(() => () => active.current?.abort(), []);

  async function execute(command: BoundActionabilityCommand, onAction?: ActionHandler) {
    if (
      !onAction ||
      active.current ||
      feed.page.isFetching ||
      command.rev < feed.minRev
    )
      return;

    const controller = new AbortController();
    active.current = controller;
    setBusy(true);
    setIssue(null);
    try {
      const current = await fetchActionability(feed.options, controller.signal);
      if (controller.signal.aborted) return;
      const cached = client.getQueryData<ActionabilityPage>(feed.queryKey);
      if (current.rev < feed.latestEventRev.current) {
        setIssue("stale");
        await feed.refresh();
        return;
      }
      if (
        (cached && cached.rev > current.rev) ||
        !matchesActionabilityCommand(current, command)
      ) {
        setIssue("stale");
        client.setQueryData<ActionabilityPage>(feed.queryKey, (previous) =>
          previous && previous.rev > current.rev ? previous : current,
        );
        return;
      }
      await onAction(command, controller.signal);
      if (!controller.signal.aborted) await feed.refresh();
    } catch (error) {
      if (controller.signal.aborted) return;
      const stale =
        getDeskApiError(error)?.status === 409 ||
        isActionabilityUnavailable(error);
      setIssue(stale ? "stale" : "actionError");
      await feed.refresh();
    } finally {
      active.current = null;
      if (!controller.signal.aborted) setBusy(false);
    }
  }

  return { execute, busy, issue, clearIssue: () => setIssue(null) };
}

function ScopedActionabilityWorkbench({
  snapshot,
  onAction,
  renderActionPanel,
  scope,
}: ActionabilityWorkbenchProps & { scope: string }) {
  const [locale] = useLocale();
  const copy = COPY[locale as keyof typeof COPY] ?? COPY.en;
  const t = useT();
  const [group, setGroup] = useState<ActionabilityGroup>("mine");
  const [offset, setOffset] = useState(0);
  const [selectedId, setSelectedId] = useState<string>();
  const [showSignals, setShowSignals] = useState(false);
  const feed = useActionabilityPage(
    scope,
    group,
    offset,
    normalizeMinRev((snapshot?.data as RawDeskData | undefined)?.rev),
  );
  const { page } = feed;
  const action = useBoundAction(feed);
  const local = useMemo(
    () => (snapshot ? adaptActionabilitySnapshot(snapshot) : []),
    [snapshot],
  );
  const fallback =
    page.data === null && snapshot
      ? paginateActionabilitySnapshot(local, feed.options)
      : undefined;
  const counts = page.data?.counts ?? fallback?.counts;
  const liveItems = page.isPlaceholderData ? undefined : page.data?.items;
  const liveTasks = useMemo(() => {
    const byId = new Map(local.map((task) => [task.id, task]));
    return liveItems?.map((item) =>
      toQueueTask(item, byId.get(item.task_id), snapshot?.task_prefix),
    );
  }, [liveItems, local, snapshot?.task_prefix]);
  const tasks = liveTasks ?? fallback?.items ?? [];
  const selected = tasks.find(({ id }) => id === selectedId) ?? tasks[0];
  const projection = liveItems?.find(({ task_id }) => task_id === selected?.id);
  const command =
    projection && page.data
      ? getActionabilityCommand(projection, page.data.rev)
      : null;

  function changePage(nextGroup: ActionabilityGroup, nextOffset: number) {
    setGroup(nextGroup);
    setOffset(nextOffset);
    setSelectedId(undefined);
    action.clearIssue();
  }

  return (
    <div className="grid min-w-0 items-start gap-4 lg:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
      <div className="min-w-0 space-y-3">
        {page.isPending && <p role="status">{t("common.loading")}</p>}
        {(page.isError || (page.data === null && !snapshot)) && (
          <div
            role="alert"
            className="flex flex-wrap items-center gap-2 text-sm text-danger-fg"
          >
            {copy.loadError}
            <Button
              size="sm"
              variant="outline"
              onClick={() => void page.refetch()}
            >
              {t("common.retry")}
            </Button>
          </div>
        )}
        {fallback && (
          <p role="status" className="text-sm text-muted-foreground">
            {copy.fallback}
          </p>
        )}
        {counts && !page.isError && (
          <>
            <ActionabilityQueue
              tasks={tasks}
              counts={counts}
              group={group}
              onGroupChange={(next) => changePage(next, 0)}
              selectedId={selected?.id}
              onSelect={(id) => {
                setSelectedId(id);
                setShowSignals(false);
                action.clearIssue();
              }}
            />
            <QueuePagination
              offset={offset}
              count={counts[group]}
              copy={copy}
              onPage={(next) => changePage(group, next)}
            />
          </>
        )}
      </div>
      <WorkbenchDetail
        key={showSignals ? "signals" : JSON.stringify(command)}
        selected={page.isError ? undefined : selected}
        projection={projection}
        command={onAction || renderActionPanel ? command : null}
        onAction={onAction}
        renderActionPanel={renderActionPanel}
        pending={page.isPending}
        disabled={
          action.busy ||
          page.isFetching ||
          (command !== null && command.rev < feed.minRev)
        }
        showSignals={showSignals}
        toggleSignals={() => setShowSignals(!showSignals)}
        action={action}
        copy={copy}
      />
    </div>
  );
}

type WorkbenchCopy = (typeof COPY)[keyof typeof COPY];

function QueuePagination({
  offset,
  count,
  copy,
  onPage,
}: {
  offset: number;
  count: number;
  copy: WorkbenchCopy;
  onPage: (offset: number) => void;
}) {
  if (offset === 0 && count <= PAGE_SIZE) return null;
  return (
    <div className="flex flex-wrap gap-2">
      <Button
        size="sm"
        variant="outline"
        disabled={offset === 0}
        onClick={() => onPage(offset - PAGE_SIZE)}
      >
        {copy.previous}
      </Button>
      <Button
        size="sm"
        variant="outline"
        disabled={offset + PAGE_SIZE >= count}
        onClick={() => onPage(offset + PAGE_SIZE)}
      >
        {copy.next}
      </Button>
    </div>
  );
}

function WorkbenchDetail({
  selected,
  projection,
  command,
  onAction,
  renderActionPanel,
  pending,
  disabled,
  showSignals,
  toggleSignals,
  action,
  copy,
}: {
  selected?: ActionabilityTask;
  projection?: TaskActionability;
  command: BoundActionabilityCommand | null;
  onAction?: ActionHandler;
  renderActionPanel?: WorkbenchActionPanel;
  pending: boolean;
  disabled: boolean;
  showSignals: boolean;
  toggleSignals: () => void;
  action: ReturnType<typeof useBoundAction>;
  copy: WorkbenchCopy;
}) {
  const t = useT();
  const [actionOpen, setActionOpen] = useState(false);
  const panel = command && projection && renderActionPanel?.({
    command,
    projection,
    disabled,
    execute: (handler) => action.execute(command, handler),
    close: () => setActionOpen(false),
  });
  return (
    <div className="min-w-0 space-y-3">
      <Button
        size="sm"
        variant="outline"
        aria-pressed={showSignals}
        onClick={toggleSignals}
      >
        {t("stream.sectionExternal")}
      </Button>
      {action.issue && (
        <p role="alert" className="text-sm text-danger-fg">
          {copy[action.issue]}
        </p>
      )}
      {showSignals ? (
        <SignalsSection />
      ) : selected ? (
        <ActionabilityCard
          key={selected.id}
          task={selected}
          liveProjection={projection}
          primaryAction={
            command && (panel || onAction) && !actionOpen
              ? {
                  label: actionLabel(command, copy),
                  part: command.part,
                  disabled,
                  onClick: () => panel ? setActionOpen(true) : void action.execute(command, onAction),
                }
              : undefined
          }
        />
      ) : (
        !pending && (
          <p className="text-sm text-muted-foreground">{copy.select}</p>
        )
      )}
      {!showSignals && actionOpen && panel}
    </div>
  );
}
