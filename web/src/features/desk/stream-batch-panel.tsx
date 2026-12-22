import * as React from "react";
import {
  AlertTriangle,
  Check,
  CheckCheck,
  ChevronDown,
  GitMerge,
  Loader2,
  ShieldCheck,
} from "lucide-react";
import { toast } from "sonner";
import { useGetState, usePostDecisionsBatch } from "@/api/generated/desk";
import type {
  DecideBatchRequest,
  DecideBatchResponse,
  MergeBatchRequest,
  MergeBatchResponse,
  StateSnapshot,
} from "@/api/generated/model";
import { isConflictError } from "@/api/use-desk-data";
import {
  ActionBar,
  ActionBarClose,
  ActionBarGroup,
  ActionBarSelection,
} from "@/components/dice/action-bar";
import { Button } from "@/components/ui/button";
import { Tooltip } from "@/components/ui/tooltip";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import {
  buildDecideBatchPayload,
  selectCompatibleMergeBatch,
  selectGreenBatchCandidates,
  type CompatibleMergeBatch,
  type GreenBatchCandidate,
} from "./batch-selection";

type BunImportMeta = ImportMeta & {
  require?: (specifier: string) => Record<string, unknown>;
};

const bunRequire =
  typeof window === "undefined"
    ? (import.meta as BunImportMeta).require
    : undefined;
const isBunSsr = typeof bunRequire === "function";

const LazyBatchMergeDialog = (
  typeof bunRequire === "function"
    ? bunRequire("./batch-merge-dialog").BatchMergeDialog
    : React.lazy(() =>
        import("./batch-merge-dialog").then((m) => ({
          default: m.BatchMergeDialog,
        })),
      )
) as typeof import("./batch-merge-dialog").BatchMergeDialog;

export interface StreamBatchState {
  compatibleMergeBatch: CompatibleMergeBatch | null;
  greenCandidates: GreenBatchCandidate[];
  greenByTaskCode: Map<string, GreenBatchCandidate[]>;
  excludedCount: number;
  rev: number;
  selectedIds: Set<number>;
  allGreenSelected: boolean;
  selectionActive: boolean;
  toggleSelectAllGreen: () => void;
  toggleGreenRequest: (requestId: number) => void;
  toggleGreenRequests: (requestIds: number[]) => void;
  clearSelection: () => void;
}

export function useStreamBatchState(
  isLive: boolean,
  entities: StreamEntity[],
  snapshotOverride?: StateSnapshot,
): StreamBatchState {
  const stateQuery = useGetState(undefined, { query: { enabled: false } });
  const snapshot = snapshotOverride ?? (isLive ? stateQuery.data : undefined);

  const compatibleMergeBatch = React.useMemo(
    () => selectCompatibleMergeBatch(snapshot, 2),
    [snapshot],
  );
  const greenSelection = React.useMemo(
    () => selectGreenBatchCandidates(snapshot, entities),
    [snapshot, entities],
  );
  const greenByTaskCode = React.useMemo(() => {
    const map = new Map<string, GreenBatchCandidate[]>();
    for (const c of greenSelection.candidates) {
      const list = map.get(c.taskCode);
      if (list) list.push(c);
      else map.set(c.taskCode, [c]);
    }
    return map;
  }, [greenSelection.candidates]);

  const [selectedIds, setSelectedIds] = React.useState<Set<number>>(() => new Set());

  React.useEffect(() => {
    const valid = new Set(greenSelection.candidates.map((c) => c.requestId));
    setSelectedIds((prev) => {
      if (prev.size === 0) return prev;
      let changed = false;
      const next = new Set<number>();
      for (const id of prev) {
        if (valid.has(id)) next.add(id);
        else changed = true;
      }
      return changed ? next : prev;
    });
  }, [greenSelection.candidates]);

  const allGreenSelected =
    greenSelection.candidates.length > 0 &&
    greenSelection.candidates.every((c) => selectedIds.has(c.requestId));

  const toggleSelectAllGreen = React.useCallback(() => {
    setSelectedIds((prev) => {
      const ids = greenSelection.candidates.map((c) => c.requestId);
      if (ids.length === 0) return new Set();
      const allSelected = ids.every((id) => prev.has(id));
      return allSelected ? new Set() : new Set(ids);
    });
  }, [greenSelection.candidates]);

  const toggleGreenRequest = React.useCallback((requestId: number) => {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (next.has(requestId)) next.delete(requestId);
      else next.add(requestId);
      return next;
    });
  }, []);

  const toggleGreenRequests = React.useCallback((requestIds: number[]) => {
    if (requestIds.length === 0) return;
    setSelectedIds((prev) => {
      const next = new Set(prev);
      const allSelected = requestIds.every((id) => prev.has(id));
      for (const id of requestIds) {
        if (allSelected) next.delete(id);
        else next.add(id);
      }
      return next;
    });
  }, []);

  const clearSelection = React.useCallback(() => setSelectedIds(new Set()), []);

  return {
    compatibleMergeBatch,
    greenCandidates: greenSelection.candidates,
    greenByTaskCode,
    excludedCount: greenSelection.excludedCount,
    rev: greenSelection.rev,
    selectedIds,
    allGreenSelected,
    selectionActive: selectedIds.size > 0,
    toggleSelectAllGreen,
    toggleGreenRequest,
    toggleGreenRequests,
    clearSelection,
  };
}

export type StreamBatchPlacement = "inline" | "subbar";

export function countStreamBatchActions(batchState: StreamBatchState): number {
  const hasMerge = (batchState.compatibleMergeBatch?.items.length ?? 0) >= 2 ? 1 : 0;
  const hasGreen = batchState.greenCandidates.length > 0 ? 1 : 0;
  return hasMerge + hasGreen;
}

const INLINE_BATCH_BTN_CLASS =
  "h-6 gap-1 rounded-md px-2 py-0 text-[11px] font-medium whitespace-nowrap";
const SUBBAR_BATCH_BTN_CLASS =
  "h-7 gap-1.5 rounded-lg px-2.5 py-0 text-xs font-medium whitespace-nowrap";

function BatchMergeActionButton({
  mergeCount,
  dryRunVerified,
  tooltip,
  placement,
  fullWidth,
  onClick,
}: {
  mergeCount: number;
  dryRunVerified: boolean;
  tooltip: string;
  placement: StreamBatchPlacement;
  fullWidth?: boolean;
  onClick: () => void;
}) {
  const tr = useT();
  return (
    <Tooltip content={tooltip}>
      <Button
        variant="outline"
        size="xs"
        title={tooltip}
        aria-label={tooltip}
        data-batch-merge-trigger="true"
        data-batch-dryrun-verified={dryRunVerified ? "true" : undefined}
        onClick={onClick}
        className={cn(
          placement === "inline" ? INLINE_BATCH_BTN_CLASS : SUBBAR_BATCH_BTN_CLASS,
          fullWidth && "w-full justify-between",
          "border-l4-border/75 bg-l4-bg/45 text-l4-fg hover:bg-l4-bg/80",
        )}
      >
        <span className="inline-flex items-center gap-1.5">
          <GitMerge className="size-3 shrink-0" />
          <span>
            {placement === "inline"
              ? `${tr("footer.merge")} (${mergeCount})`
              : tr("stream.mergeReadyBtn", { count: mergeCount })}
          </span>
          {dryRunVerified && <Check className="size-2.5 shrink-0 opacity-85" aria-hidden="true" />}
        </span>
        <ChevronDown className="size-3 shrink-0 opacity-75" aria-hidden="true" />
      </Button>
    </Tooltip>
  );
}

function SelectGreenActionButton({
  greenCount,
  allGreenSelected,
  tooltip,
  placement,
  onClick,
}: {
  greenCount: number;
  allGreenSelected: boolean;
  tooltip: string;
  placement: StreamBatchPlacement;
  onClick: () => void;
}) {
  return (
    <Tooltip content={tooltip}>
      <Button
        variant={allGreenSelected ? "secondary" : "outline"}
        size="xs"
        title={tooltip}
        aria-label={tooltip}
        data-select-green-trigger="true"
        aria-pressed={allGreenSelected}
        onClick={onClick}
        className={cn(
          placement === "inline" ? INLINE_BATCH_BTN_CLASS : SUBBAR_BATCH_BTN_CLASS,
          allGreenSelected
            ? "border-success-border bg-success-bg/70 text-success-fg"
            : "border-success-border/65 bg-surface text-foreground hover:border-success-border hover:bg-success-bg/35",
        )}
      >
        <ShieldCheck className="size-3 shrink-0 text-success-fg" />
        <span>Зелёные ({greenCount})</span>
      </Button>
    </Tooltip>
  );
}

export function StreamBatchControls({
  batchState,
  placement = "subbar",
  onOpenMergeDialog,
  onRefresh,
  submitMergeBatch,
}: {
  batchState: StreamBatchState;
  placement?: StreamBatchPlacement;
  onOpenMergeDialog?: () => void;
  onRefresh?: () => void;
  submitMergeBatch?: (payload: MergeBatchRequest) => Promise<MergeBatchResponse>;
}) {
  const [localOpen, setLocalOpen] = React.useState(false);
  const mergeBatch = batchState.compatibleMergeBatch;
  const mergeCount = mergeBatch?.items.length ?? 0;
  const excludedMergeCount = mergeBatch?.excluded.length ?? 0;
  const greenCount = batchState.greenCandidates.length;

  if (mergeCount < 2 && greenCount === 0) return null;

  const mergeTooltip = mergeBatch?.dryRunVerified
    ? excludedMergeCount > 0
      ? `Проверено merge-tree (dry-run): совместимо ${mergeCount}, исключено из-за конфликта: ${excludedMergeCount} (${mergeBatch.excluded.map((e) => e.plan.source).filter(Boolean).join(", ")}).`
      : "Проверено merge-tree (dry-run) без изменения рабочей копии."
    : "Слить совместимые ветки единой атомарной проверкой.";

  const greenTooltip =
    batchState.excludedCount > 0
      ? `Выбрать только безопасные задачи (${greenCount}). Высокий риск, critical A3, Jira-публикация и внешние сигналы (${batchState.excludedCount}) исключены.`
      : "Выбрать только безопасные задачи (низкий/средний риск, без critical A3, Jira-публикации и внешних источников).";

  const onlyMerge = mergeCount >= 2 && greenCount === 0;
  const mergeButton =
    mergeCount >= 2 ? (
      <BatchMergeActionButton
        mergeCount={mergeCount}
        dryRunVerified={Boolean(mergeBatch?.dryRunVerified)}
        tooltip={mergeTooltip}
        placement={placement}
        fullWidth={placement === "subbar" && onlyMerge}
        onClick={onOpenMergeDialog ?? (() => setLocalOpen(true))}
      />
    ) : null;

  const greenButton =
    greenCount > 0 ? (
      <SelectGreenActionButton
        greenCount={greenCount}
        allGreenSelected={batchState.allGreenSelected}
        tooltip={greenTooltip}
        placement={placement}
        onClick={batchState.toggleSelectAllGreen}
      />
    ) : null;

  return (
    <>
      {placement === "inline" ? (
        <span data-stream-batch-inline="true" className="inline-flex shrink-0 items-center gap-1">
          {mergeButton}
          {greenButton}
        </span>
      ) : (
        <div
          data-stream-batch-bar="true"
          className="flex items-center justify-between gap-1.5 border-b border-border-subtle/60 bg-surface-subtle/25 px-3 py-1.5"
        >
          {mergeButton}
          {greenButton}
        </div>
      )}

      {onOpenMergeDialog === undefined && (localOpen || isBunSsr) && (
        <React.Suspense fallback={null}>
          <LazyBatchMergeDialog
            open={localOpen}
            onOpenChange={setLocalOpen}
            batch={batchState.compatibleMergeBatch}
            rev={batchState.rev}
            onRefresh={onRefresh}
            submitMergeBatch={submitMergeBatch}
          />
        </React.Suspense>
      )}
    </>
  );
}

export function StreamBatchApproveBar({
  batchState,
  onRefresh,
  submitDecisionsBatch,
}: {
  batchState: StreamBatchState;
  onRefresh?: () => void;
  submitDecisionsBatch?: (payload: DecideBatchRequest) => Promise<DecideBatchResponse>;
}) {
  const [submitting, setSubmitting] = React.useState(false);
  const [errorMsg, setErrorMsg] = React.useState<string | null>(null);
  const decideBatchMutation = usePostDecisionsBatch();

  const selectedCandidates = React.useMemo(
    () => batchState.greenCandidates.filter((c) => batchState.selectedIds.has(c.requestId)),
    [batchState.greenCandidates, batchState.selectedIds],
  );

  React.useEffect(() => {
    if (selectedCandidates.length === 0) {
      setErrorMsg(null);
    }
  }, [selectedCandidates.length]);

  if (selectedCandidates.length === 0) return null;

  const handleApproveSelected = async () => {
    if (submitting || selectedCandidates.length === 0) return;
    setSubmitting(true);
    setErrorMsg(null);
    try {
      const payload = buildDecideBatchPayload(selectedCandidates, batchState.rev);
      const res = submitDecisionsBatch
        ? await submitDecisionsBatch(payload)
        : await decideBatchMutation.mutateAsync({ data: payload });
      const tasksLabel =
        Array.isArray(res.tasks) && res.tasks.length > 0 ? ` (${res.tasks.join(", ")})` : "";
      toast.success(`Утверждено: ${res.approved}${tasksLabel}`);
      batchState.clearSelection();
      onRefresh?.();
    } catch (err) {
      const msg =
        err instanceof Error ? err.message : "Не удалось утвердить выбранные задачи.";
      setErrorMsg(msg);
      toast.error(msg);
      if (isConflictError(err)) {
        onRefresh?.();
      }
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div
      data-batch-approve-dock="true"
      className="shrink-0 border-t border-border-subtle bg-surface/95 px-3 py-2 space-y-1.5"
    >
      {errorMsg && (
        <div
          role="alert"
          data-batch-approve-error="true"
          className="flex items-start gap-1.5 rounded-lg border border-danger-border bg-danger-bg/60 px-2.5 py-1.5 text-[11px] text-danger-fg"
        >
          <AlertTriangle className="mt-0.5 size-3 shrink-0" />
          <span className="min-w-0 flex-1">{errorMsg}</span>
        </div>
      )}

      <div className="flex justify-center">
        <ActionBar
          open
          aria-label="Массовая приёмка зелёных задач"
          className="w-full justify-between gap-1.5 px-2 py-1"
        >
          <ActionBarSelection className="px-2 py-0.5 text-[11px]">
            <span>Выбрано: {selectedCandidates.length}</span>
          </ActionBarSelection>
          <ActionBarGroup className="gap-1">
            <Button
              variant="outline"
              size="xs"
              data-batch-approve-submit="true"
              disabled={submitting}
              onClick={() => void handleApproveSelected()}
              className="border-success-border bg-success-bg/70 px-2 text-[11px] font-medium text-success-fg hover:bg-success-bg"
            >
              {submitting ? (
                <Loader2 className="size-3 animate-spin" />
              ) : (
                <CheckCheck className="size-3" />
              )}
              <span>{submitting ? "Утверждение…" : "Утвердить выбранные"}</span>
            </Button>
            <ActionBarClose
              onClick={batchState.clearSelection}
              label="Снять выбор"
              disabled={submitting}
              className="size-6"
            />
          </ActionBarGroup>
        </ActionBar>
      </div>
    </div>
  );
}
