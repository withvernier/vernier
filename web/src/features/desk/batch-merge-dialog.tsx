import * as React from "react";
import {
  AlertTriangle,
  CheckCircle2,
  GitBranch,
  GitMerge,
  Loader2,
  RefreshCw,
  ShieldCheck,
} from "lucide-react";
import { toast } from "sonner";
import { usePostGitMergeBatch } from "@/api/generated/desk";
import type { MergeBatchRequest, MergeBatchResponse } from "@/api/generated/model";
import { isConflictError } from "@/api/use-desk-data";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { QueueChanges, QueueDependencies, queueKey } from "./batch-queue";
import { ScrollFade } from "@/lib/use-scroll-fade";
import {
  buildMergeBatchPayload,
  type CompatibleMergeBatch,
  type ExcludedBatchBranch,
} from "./batch-selection";

export interface BatchMergeDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  batch: CompatibleMergeBatch | null;
  rev: number;
  onRefresh?: () => void;
  submitMergeBatch?: (payload: MergeBatchRequest) => Promise<MergeBatchResponse>;
}

export function BatchMergeCandidateList({ batch }: { batch: CompatibleMergeBatch }) {
  return (
    <div className="space-y-2.5">
      {batch.dryRunVerified && (
        <div
          data-batch-dryrun-verified="true"
          className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-success-border/75 bg-success-bg/50 px-3 py-1.5 text-[11.5px] text-success-fg"
        >
          <span className="inline-flex items-center gap-1.5 font-medium">
            <ShieldCheck className="size-3.5 shrink-0" />
            <span>Проверено merge-tree (dry-run)</span>
          </span>
          <span className="text-[10.5px] opacity-85">
            Без изменения рабочей копии
          </span>
        </div>
      )}

      <p className="font-mono text-[11.5px] text-muted-foreground">{batch.target} @ {batch.targetHead.slice(0, 7)}</p>
      <div
        data-batch-merge-candidates="true"
        className="divide-y divide-border-subtle rounded-xl border border-border-subtle bg-surface-subtle/35"
      >
        {batch.items.map((plan) => (
          <div
            key={`${plan.source}:${plan.sha}`}
            data-batch-merge-branch={plan.source ?? plan.sha}
            className="flex items-center justify-between gap-2 px-3 py-2 text-[12px]"
          >
            <div className="min-w-0 space-y-0.5">
              <div className="flex items-center gap-1.5 min-w-0">
                <GitBranch className="size-3 shrink-0 text-l4-fg" />
                <span className="min-w-0 font-mono text-[11.5px] font-medium text-foreground">
                  {plan.source}
                </span>
              </div>
              {Array.isArray(plan.tasks) && plan.tasks.length > 0 && (
                <div className="flex flex-wrap items-center gap-1 pl-4.5">
                  {plan.tasks.map((task) => (
                    <Badge key={task} variant="outline" mono className="px-1.5 py-0 text-[10px]">
                      {task}
                    </Badge>
                  ))}
                </div>
              )}
            </div>
            <span className="shrink-0 font-mono text-[10.5px] text-muted-foreground tabular-nums">
              {plan.sha.slice(0, 7)}
            </span>
          </div>
        ))}
      </div>

      <QueueDependencies waiting={batch.waiting} />
      {batch.excluded.length > 0 && <BatchMergeExcludedList excluded={batch.excluded} />}
    </div>
  );
}

function BatchMergeExcludedList({ excluded }: { excluded: ExcludedBatchBranch[] }) {
  return (
    <div
      data-batch-merge-excluded="true"
      className="space-y-1.5 rounded-xl border border-warning-border/80 bg-warning-bg/45 px-3 py-2 text-[11.5px]"
    >
      <div className="flex items-center gap-1.5 font-medium text-warning-fg">
        <AlertTriangle className="size-3.5 shrink-0" />
        <span>Исключены из пакета ({excluded.length}) — можно слить отдельно</span>
      </div>
      <div className="divide-y divide-warning-border/40">
        {excluded.map(({ plan, conflicts, reason }) => (
          <div
            key={`${plan.source}:${plan.sha}`}
            data-batch-excluded-branch={plan.source ?? plan.sha}
            className="space-y-1 py-1.5 first:pt-0.5 last:pb-0"
          >
            <div className="flex items-center justify-between gap-2">
              <span className="truncate font-mono text-[11px] font-medium text-foreground">
                {plan.source}
              </span>
              <span className="shrink-0 font-mono text-[10px] text-muted-foreground tabular-nums">
                {plan.sha.slice(0, 7)}
              </span>
            </div>
            <p className="text-[11px] text-warning-fg">{reason}</p>
            {conflicts.length > 0 && (
              <div className="flex flex-wrap items-center gap-1">
                {conflicts.map((file) => (
                  <Badge
                    key={file}
                    variant="warning"
                    mono
                    className="px-1.5 py-0 text-[10px]"
                  >
                    {file}
                  </Badge>
                ))}
              </div>
            )}
          </div>
        ))}
      </div>
    </div>
  );
}

export function BatchMergeResultList({ result }: { result: MergeBatchResponse }) {
  const items = Array.isArray(result.mergedItems) ? result.mergedItems : [];
  const isVerified = Boolean(result.verified);
  return (
    <div
      data-batch-merge-result="true"
      data-batch-merge-verified={isVerified ? "true" : "false"}
      className="space-y-2.5"
    >
      <div
        className={
          isVerified
            ? "flex flex-wrap items-center justify-between gap-2 rounded-xl border border-success-border/80 bg-success-bg/60 px-3 py-2 text-[12px] text-success-fg"
            : "flex flex-wrap items-center justify-between gap-2 rounded-xl border border-warning-border/80 bg-warning-bg/60 px-3 py-2 text-[12px] text-warning-fg"
        }
      >
        <span className="inline-flex items-center gap-1.5 font-medium">
          {isVerified ? (
            <CheckCircle2 className="size-3.5 shrink-0" />
          ) : (
            <AlertTriangle className="size-3.5 shrink-0" />
          )}
          {isVerified
            ? `Слито веток: ${result.mergedCount} → ${result.target}`
            : `Слияние не подтверждено в Git: ${result.mergedCount} → ${result.target}`}
        </span>
        <div className="flex items-center gap-1.5 font-mono text-[10.5px]">
          {result.targetHead && <span>{result.targetHead.slice(0, 7)}</span>}
          <Badge variant={isVerified ? "success" : "warning"} className="px-1.5 py-0 text-[10px]">
            {isVerified ? "Подтверждено в Git" : "Не подтверждено в Git"}
          </Badge>
        </div>
      </div>

      <ScrollFade
        fadeSize={18}
        className="max-h-[260px] divide-y divide-border-subtle overflow-y-auto rounded-xl border border-border-subtle bg-surface"
      >
        {items.map((item) => (
          <div
            key={`${item.source}:${item.sha}`}
            data-batch-merge-item-status={isVerified ? "merged" : "unverified"}
            className="space-y-1 px-3 py-2 text-[12px]"
          >
            <div className="flex items-center justify-between gap-2">
              <span className="inline-flex min-w-0 items-center gap-1.5 font-mono text-[11.5px] font-medium text-foreground">
                {isVerified ? (
                  <CheckCircle2 className="size-3.5 shrink-0 text-success-fg" />
                ) : (
                  <AlertTriangle className="size-3.5 shrink-0 text-warning-fg" />
                )}
                <span className="truncate">{item.source}</span>
              </span>
              <span className="shrink-0 font-mono text-[10.5px] text-muted-foreground tabular-nums">
                {item.sha.slice(0, 7)}
              </span>
            </div>
            <div className="flex flex-wrap items-center gap-1.5 pl-5 text-[10.5px] text-muted-foreground">
              {(item.tasks ?? []).map((t) => (
                <Badge key={t} variant="outline" mono className="px-1.5 py-0 text-[9.5px]">
                  {t}
                </Badge>
              ))}
              {item.cleaned_branch && (
                <span className="text-success-fg">ветка и worktree очищены</span>
              )}
              {!item.cleaned_branch && item.cleaned_worktree && (
                <span className="text-success-fg">worktree очищен</span>
              )}
            </div>
            {item.cleanup_warning && (
              <div className="pl-5 text-[11px] text-warning-fg">
                {item.cleanup_warning}
              </div>
            )}
          </div>
        ))}
      </ScrollFade>
    </div>
  );
}

function BatchMergeDialogFooter({
  result,
  submitting,
  canConfirm,
  count,
  onClose,
  onConfirm,
}: {
  result: MergeBatchResponse | null;
  submitting: boolean;
  canConfirm: boolean;
  count: number;
  onClose: () => void;
  onConfirm: () => void;
}) {
  return (
    <DialogFooter className="flex-wrap">
      {result ? (
        <Button variant="secondary" size="sm" onClick={onClose}>
          Готово
        </Button>
      ) : (
        <>
          <Button variant="outline" size="sm" onClick={onClose} disabled={submitting}>
            Отмена
          </Button>
          <Button
            variant="outline"
            size="sm"
            data-batch-merge-confirm="true"
            onClick={onConfirm}
            disabled={submitting || !canConfirm}
            className="border-l4-border bg-l4-bg/65 font-medium text-l4-fg hover:bg-l4-bg"
          >
            {submitting ? (
              <Loader2 className="size-3.5 animate-spin" />
            ) : (
              <GitMerge className="size-3.5" />
            )}
            <span>{submitting ? "Слияние…" : `Слить все совместимые (${count})`}</span>
          </Button>
        </>
      )}
    </DialogFooter>
  );
}

function useBatchMergeSession(open: boolean, batch: CompatibleMergeBatch | null) {
  const [reviewed, setReviewed] = React.useState(open ? batch : undefined);
  const changed = reviewed !== undefined && queueKey(reviewed) !== queueKey(batch);
  const [cleanupWorktree, setCleanupWorktree] = React.useState(false);
  const [result, setResult] = React.useState<MergeBatchResponse | null>(null);
  const [errorMsg, setErrorMsg] = React.useState<string | null>(null);
  const [submitting, setSubmitting] = React.useState(false);

  React.useEffect(() => {
    if (!open) {
      setReviewed(undefined);
      setCleanupWorktree(false);
      setResult(null);
      setErrorMsg(null);
    } else {
      setReviewed((previous) => previous === undefined ? batch : previous);
      if (changed) setCleanupWorktree(false);
    }
  }, [open, batch, changed]);

  function reviewCurrent() {
    setCleanupWorktree(false);
    setErrorMsg(null);
    setReviewed(batch);
  }

  return { changed, reviewed, reviewCurrent, cleanupWorktree, setCleanupWorktree, result, setResult,
    errorMsg, setErrorMsg, submitting, setSubmitting };
}

export function BatchMergeDialog({
  open,
  onOpenChange,
  batch,
  rev,
  onRefresh,
  submitMergeBatch,
}: BatchMergeDialogProps) {
  const { changed, reviewed, reviewCurrent, cleanupWorktree, setCleanupWorktree, result, setResult,
    errorMsg, setErrorMsg, submitting, setSubmitting } = useBatchMergeSession(open, batch);
  const mergeBatchMutation = usePostGitMergeBatch();
  const count = batch?.items.length ?? 0;
  const targetBranch = result?.target ?? batch?.target ?? reviewed?.target;

  const handleConfirm = async () => {
    if (!batch || changed || count === 0 || submitting) return;
    setSubmitting(true);
    setErrorMsg(null);
    try {
      const payload = buildMergeBatchPayload(batch, rev, { cleanupWorktree });
      const res = submitMergeBatch
        ? await submitMergeBatch(payload)
        : await mergeBatchMutation.mutateAsync({ data: payload });
      setResult(res);
      if (res.verified) toast.success(`Слито веток: ${res.mergedCount} → ${res.target}`);
      else toast.warning(`Слияние не подтверждено в Git (${res.mergedCount} → ${res.target})`);
      onRefresh?.();
    } catch (err) {
      const msg = err instanceof Error ? err.message : "Не удалось выполнить пакетное слияние.";
      setErrorMsg(msg);
      toast.error(msg);
      if (isConflictError(err)) onRefresh?.();
    } finally {
      setSubmitting(false);
    }
  };

  const dialogDescription = !result
    ? "Все совместимые ветки будут проверены единой сборкой и слиты атомарно без частичных изменений при конфликте."
    : result.verified
      ? "Атомарное слияние завершено и подтверждено в Git. Ниже — итоговый статус каждой ветки."
      : "Слияние завершилось без подтверждения в Git. Проверьте состояние целевой ветки.";

  return (
    <Dialog open={open} onOpenChange={(value) => { if (!submitting) onOpenChange(value); }}>
      <DialogContent data-batch-merge-dialog="true" className="flex max-h-[92dvh] flex-col [overflow-wrap:anywhere]" hideClose={submitting}>
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <GitMerge className="size-4 text-l4-fg" />
            <span className="min-w-0">Пакетное слияние A4{targetBranch && ` → ${targetBranch}`}</span>
          </DialogTitle>
          <DialogDescription>{dialogDescription}</DialogDescription>
        </DialogHeader>

        <ScrollFade
          fadeSize={18}
          key={changed ? "review" : "queue"}
          className="min-h-0 space-y-3 overflow-y-auto px-5 pb-4"
        >
          {!result && changed && (
            <QueueChanges before={reviewed ?? null} after={batch} onReview={reviewCurrent} submitting={submitting} />
          )}
          {result ? (
            <BatchMergeResultList result={result} />
          ) : batch ? (
            <>
              <BatchMergeCandidateList batch={batch} />
              <label className="flex items-center gap-2 text-[12px] text-foreground-secondary cursor-pointer select-none">
                <input
                  type="checkbox"
                  checked={cleanupWorktree}
                  onChange={(e) => setCleanupWorktree(e.target.checked)}
                  disabled={submitting || changed}
                  className="size-3.5 rounded border-border accent-primary cursor-pointer"
                />
                <span>Удалить worktree и локальные ветки после успешного слияния</span>
              </label>
            </>
          ) : (
            <p className="text-[12.5px] text-muted-foreground">
              Нет совместимых веток для пакетного слияния.
            </p>
          )}

          {errorMsg && (
            <div
              role="alert"
              data-batch-merge-error="true"
              className="flex items-start justify-between gap-2 rounded-xl border border-danger-border bg-danger-bg/60 px-3 py-2 text-[12px] text-danger-fg"
            >
              <span className="inline-flex items-start gap-1.5">
                <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
                <span>{errorMsg}</span>
              </span>
              {onRefresh && (
                <Button variant="outline" size="xs" onClick={onRefresh} className="shrink-0">
                  <RefreshCw className="size-3" />
                  Обновить
                </Button>
              )}
            </div>
          )}
        </ScrollFade>

        <BatchMergeDialogFooter
          result={result}
          submitting={submitting}
          canConfirm={Boolean(batch) && !changed && count > 0}
          count={count}
          onClose={() => onOpenChange(false)}
          onConfirm={() => void handleConfirm()}
        />
      </DialogContent>
    </Dialog>
  );
}
