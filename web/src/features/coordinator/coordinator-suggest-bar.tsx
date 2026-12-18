import * as React from "react";
import {
  AlertTriangle,
  Check,
  ChevronDown,
  ChevronUp,
  Cpu,
  Play,
  SkipForward,
} from "lucide-react";
import { BadgeOverflow } from "@/components/dice/badge-overflow";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { SmoothCollapse } from "@/components/ui/smooth-collapse";
import { cn } from "@/lib/cn";
import {
  normalizeDispatches,
  normalizeRunners,
  resolveDefaultProfileId,
  type CoordinatorStatusResponse,
  type DetectedRunner,
  type Dispatch,
} from "./types";
import {
  useCoordinator,
  type DispatchApprovalSelection,
} from "./use-coordinator";

export interface CoordinatorSuggestBarViewProps {
  status: CoordinatorStatusResponse | null;
  runners: DetectedRunner[];
  defaultProfile?: string;
  busyAction: string | null;
  onApprove: (selections: DispatchApprovalSelection[]) => void | Promise<unknown>;
  onSkip: (ids: number[]) => void | Promise<unknown>;
  onResumeSuggest?: () => void | Promise<unknown>;
  onOpenTask?: (taskCode: string) => void;
}

function useSuggestSelectionState(
  pending: Dispatch[],
  runnerList: DetectedRunner[],
  fallbackProfile: string,
) {
  const [selectedIds, setSelectedIds] = React.useState<Set<number>>(
    () => new Set(pending.map((d) => d.id)),
  );
  const [profileById, setProfileById] = React.useState<Record<number, string>>(() => {
    const initial: Record<number, string> = {};
    for (const d of pending) {
      initial[d.id] = resolveDefaultProfileId(
        runnerList,
        d.profile_id || fallbackProfile,
      );
    }
    return initial;
  });
  const seenPendingRef = React.useRef<Set<number>>(new Set(pending.map((d) => d.id)));

  React.useEffect(() => {
    const activeSet = new Set(pending.map((d) => d.id));
    setSelectedIds((prev) => {
      const next = new Set<number>();
      for (const id of prev) {
        if (activeSet.has(id)) next.add(id);
      }
      for (const d of pending) {
        if (!seenPendingRef.current.has(d.id)) next.add(d.id);
      }
      return next;
    });
    setProfileById((prev) => {
      const next: Record<number, string> = {};
      for (const d of pending) {
        next[d.id] =
          prev[d.id] ||
          resolveDefaultProfileId(runnerList, d.profile_id || fallbackProfile);
      }
      return next;
    });
    seenPendingRef.current = activeSet;
  }, [pending, runnerList, fallbackProfile]);

  const toggleId = React.useCallback((id: number) => {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }, []);

  const setProfileFor = React.useCallback((id: number, nextProfile: string) => {
    setProfileById((prev) => ({ ...prev, [id]: nextProfile }));
  }, []);

  return { selectedIds, profileById, toggleId, setProfileFor };
}

function SuggestDispatchRow({
  dispatch,
  selected,
  profileId,
  runners,
  disabled,
  onToggle,
  onChangeProfile,
  onOpenTask,
}: {
  dispatch: Dispatch;
  selected: boolean;
  profileId: string;
  runners: DetectedRunner[];
  disabled: boolean;
  onToggle: () => void;
  onChangeProfile: (next: string) => void;
  onOpenTask?: (code: string) => void;
}) {
  const paths = Array.isArray(dispatch.paths) ? dispatch.paths : [];

  return (
    <div
      data-suggest-dispatch-id={dispatch.id}
      className={cn(
        "space-y-1.5 rounded-lg border px-2.5 py-2 text-[12px] transition-colors",
        selected
          ? "border-border bg-surface text-foreground"
          : "border-border-subtle/80 bg-surface-subtle/40 text-muted-foreground",
      )}
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 flex-1 items-center gap-2">
          <button
            type="button"
            role="checkbox"
            aria-checked={selected}
            aria-label={`Выбрать ${dispatch.task_key} ${dispatch.part_key}`}
            data-suggest-toggle={dispatch.id}
            disabled={disabled}
            onClick={onToggle}
            className={cn(
              "flex size-4 shrink-0 items-center justify-center rounded border transition-colors cursor-pointer",
              selected
                ? "border-foreground/50 bg-surface-subtle text-foreground"
                : "border-border bg-surface text-transparent",
            )}
          >
            <Check className="size-3" />
          </button>

          {onOpenTask ? (
            <button
              type="button"
              onClick={() => onOpenTask(dispatch.task_key)}
              className="shrink-0 font-mono text-[11.5px] font-semibold text-foreground hover:underline cursor-pointer"
            >
              {dispatch.task_key}
            </button>
          ) : (
            <span className="shrink-0 font-mono text-[11.5px] font-semibold text-foreground">
              {dispatch.task_key}
            </span>
          )}
          <Badge variant="neutral" mono>
            {dispatch.part_key}
          </Badge>
          <span className="min-w-0 truncate text-[12px] text-foreground-secondary">
            {dispatch.task_title}
          </span>
        </div>

        <label className="inline-flex shrink-0 items-center gap-1.5 text-[11px] text-muted-foreground">
          <span className="hidden sm:inline">Агент</span>
          <span className="relative inline-flex items-center">
            <select
              aria-label={`Профиль агента для ${dispatch.task_key} ${dispatch.part_key}`}
              data-suggest-profile={dispatch.id}
              disabled={disabled}
              value={profileId}
              onChange={(e) => onChangeProfile(e.target.value)}
              className="h-7 appearance-none rounded-lg border border-border-subtle bg-surface pl-2.5 pr-6 font-mono text-[11px] font-medium text-foreground shadow-[0_1px_1px_oklch(0_0_0/3%)] outline-none transition-colors hover:border-border focus:border-border-strong cursor-pointer"
            >
              {runners.map((runner) => (
                <option key={runner.id} value={runner.id}>
                  {runner.id}
                  {!runner.available ? " (не найден)" : ""}
                </option>
              ))}
            </select>
            <ChevronDown className="pointer-events-none absolute right-1.5 size-3 text-muted-foreground" />
          </span>
        </label>
      </div>

      {paths.length > 0 && (
        <div className="pl-6">
          <BadgeOverflow
            items={paths}
            max={3}
            getKey={(p) => p}
            renderBadge={(p) => (
              <Badge variant="outline" mono className="text-[10px]">
                {p}
              </Badge>
            )}
          />
        </div>
      )}
    </div>
  );
}

function BreakerAlertBanner({
  pauseReason,
  hasPending,
  isBusy,
  onResumeSuggest,
}: {
  pauseReason?: string;
  hasPending: boolean;
  isBusy: boolean;
  onResumeSuggest?: () => void | Promise<unknown>;
}) {
  return (
    <div
      data-coordinator-breaker-banner="true"
      className={cn(
        "flex flex-wrap items-center justify-between gap-2 bg-warning-bg/75 px-3 py-2 text-[11.5px] text-warning-fg",
        hasPending && "border-b border-warning-border/70",
      )}
    >
      <span className="inline-flex min-w-0 items-center gap-1.5">
        <AlertTriangle className="size-3.5 shrink-0" />
        <span className="truncate font-medium">
          {pauseReason || "Координатор поставлен на паузу предохранителем"}
        </span>
      </span>
      {onResumeSuggest && (
        <Button
          variant="outline"
          size="xs"
          disabled={isBusy}
          onClick={() => void onResumeSuggest()}
          className="h-6 border-warning-border bg-surface text-warning-fg hover:bg-warning-bg"
        >
          Возобновить (Совет)
        </Button>
      )}
    </div>
  );
}

function SuggestToolbar({
  totalCount,
  selectedCount,
  isBusy,
  collapsed,
  onApprove,
  onSkip,
  onToggleCollapse,
}: {
  totalCount: number;
  selectedCount: number;
  isBusy: boolean;
  collapsed: boolean;
  onApprove: () => void;
  onSkip: () => void;
  onToggleCollapse: () => void;
}) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-2">
      <div className="flex min-w-0 items-center gap-2">
        <Cpu className="size-3.5 shrink-0 text-info-fg" />
        <span className="text-[12.5px] font-semibold text-foreground">Подтверждение запуска</span>
        <Badge variant="info" mono>
          {totalCount}
        </Badge>
      </div>
      <div className="flex flex-wrap items-center gap-1.5 shrink-0">
        <Button
          variant="success"
          size="xs"
          data-suggest-approve="true"
          disabled={isBusy || selectedCount === 0}
          onClick={onApprove}
        >
          <Play className="size-3" />
          Запустить ({selectedCount})
        </Button>
        <Button
          variant="outline"
          size="xs"
          data-suggest-skip="true"
          disabled={isBusy || selectedCount === 0}
          onClick={onSkip}
        >
          <SkipForward className="size-3" />
          Пропустить
        </Button>
        <Button
          variant="ghost"
          size="icon-sm"
          aria-label={collapsed ? "Развернуть предложения" : "Свернуть предложения"}
          onClick={onToggleCollapse}
          className="size-6"
        >
          {collapsed ? <ChevronDown className="size-3.5" /> : <ChevronUp className="size-3.5" />}
        </Button>
      </div>
    </div>
  );
}

export function CoordinatorSuggestBarView({
  status,
  runners,
  defaultProfile,
  busyAction,
  onApprove,
  onSkip,
  onResumeSuggest,
  onOpenTask,
}: CoordinatorSuggestBarViewProps) {
  const pending = React.useMemo(
    () => normalizeDispatches(status).filter((d) => d.status === "pending_confirm"),
    [status],
  );
  const runnerList = React.useMemo(() => normalizeRunners(runners), [runners]);
  const fallbackProfile = React.useMemo(
    () => resolveDefaultProfileId(runnerList, defaultProfile || status?.default_profile),
    [runnerList, defaultProfile, status?.default_profile],
  );

  const [collapsed, setCollapsed] = React.useState(false);
  const { selectedIds, profileById, toggleId, setProfileFor } =
    useSuggestSelectionState(pending, runnerList, fallbackProfile);

  const showBreaker = Boolean(status?.paused_by_breaker);
  if (pending.length === 0 && !showBreaker) return null;

  const selectedPending = pending.filter((d) => selectedIds.has(d.id));
  const isBusy = Boolean(busyAction);

  return (
    <Card
      aria-label="Подтверждение запусков координатора"
      data-coordinator-suggest-bar="true"
      className="overflow-hidden"
    >
      {showBreaker && (
        <BreakerAlertBanner
          pauseReason={status?.pause_reason}
          hasPending={pending.length > 0}
          isBusy={isBusy}
          onResumeSuggest={onResumeSuggest}
        />
      )}

      {pending.length > 0 && (
        <div className="space-y-2 p-3">
          <SuggestToolbar
            totalCount={pending.length}
            selectedCount={selectedPending.length}
            isBusy={isBusy}
            collapsed={collapsed}
            onApprove={() => {
              if (selectedPending.length === 0) return;
              void onApprove(
                selectedPending.map((d) => ({
                  id: d.id,
                  profileId:
                    profileById[d.id] ||
                    resolveDefaultProfileId(runnerList, d.profile_id || fallbackProfile),
                })),
              );
            }}
            onSkip={() => void onSkip(selectedPending.map((d) => d.id))}
            onToggleCollapse={() => setCollapsed((v) => !v)}
          />

          <SmoothCollapse open={!collapsed}>
            <div className="space-y-1.5 pt-0.5">
              {pending.map((dispatch) => (
                <SuggestDispatchRow
                  key={dispatch.id}
                  dispatch={dispatch}
                  selected={selectedIds.has(dispatch.id)}
                  profileId={
                    profileById[dispatch.id] ||
                    resolveDefaultProfileId(runnerList, dispatch.profile_id || fallbackProfile)
                  }
                  runners={runnerList}
                  disabled={isBusy}
                  onToggle={() => toggleId(dispatch.id)}
                  onChangeProfile={(nextProfile) => setProfileFor(dispatch.id, nextProfile)}
                  onOpenTask={onOpenTask}
                />
              ))}
            </div>
          </SmoothCollapse>
        </div>
      )}
    </Card>
  );
}

export function CoordinatorSuggestBar({
  enabled,
  onOpenTask,
}: {
  enabled: boolean;
  onOpenTask?: (taskCode: string) => void;
}) {
  const coord = useCoordinator(enabled);

  if (!enabled) return null;

  return (
    <CoordinatorSuggestBarView
      status={coord.status}
      runners={coord.runners}
      defaultProfile={coord.defaultProfile}
      busyAction={coord.busyAction}
      onApprove={coord.approveSelections}
      onSkip={coord.skipDispatches}
      onResumeSuggest={() => coord.setMode({ mode: "suggest" })}
      onOpenTask={onOpenTask}
    />
  );
}
