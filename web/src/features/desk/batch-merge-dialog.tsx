import * as React from "react";
import { AlertTriangle, CheckCircle2, GitBranch, GitMerge, Layers, Loader2, RefreshCw, ShieldCheck } from "lucide-react";
import { toast } from "sonner";
import { postGitMergeBatchPlan, usePostGitMergeBatch } from "@/api/generated/desk";
import type { BatchRiskPlan, MergeBatchRequest, MergeBatchResponse, SafeSubBatch } from "@/api/generated/model";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { getLocale, type Locale, t, useT } from "@/lib/i18n";
import { ScrollFade } from "@/lib/use-scroll-fade";
import { QueueChanges, QueueDependencies, queueKey } from "./batch-queue";
import { buildMergeBatchPayload, type CompatibleMergeBatch, type ExcludedBatchBranch } from "./batch-selection";

export interface BatchMergeDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  batch: CompatibleMergeBatch | null;
  rev: number;
  onRefresh?: () => void;
  submitMergeBatch?: (payload: MergeBatchRequest) => Promise<MergeBatchResponse>;
  planMergeBatch?: (payload: MergeBatchRequest, signal?: AbortSignal) => Promise<BatchRiskPlan>;
  blrdPlan?: BatchRiskPlan | null;
}

function blrdRiskVariant(level: string): "success" | "warning" | "danger" {
  const norm = level.trim().toLowerCase();
  return norm === "high" ? "danger" : norm === "elevated" ? "warning" : "success";
}

function blrdRiskLabel(level: string): string {
  const norm = level.trim().toLowerCase();
  if (norm === "high") return t("batch.blrdRiskHigh");
  return norm === "elevated" ? t("batch.blrdRiskElevated") : t("batch.blrdRiskLow");
}

function formatBlrdSubBatchTargets(sub: SafeSubBatch): string[] {
  return (sub.plans ?? []).flatMap((item) => {
    const tasks = item.plan?.tasks?.filter(Boolean) ?? [];
    if (tasks.length > 0) return tasks;
    return item.plan?.source ? [item.plan.source] : [];
  });
}

const BATCH_COPY: Partial<Record<Locale, {
  title: string; loading: string; unavailable: string; dryRun: string; untouched: string; split: (n: number) => string;
}>> = {
  ru: { title: "Риск пакета слияния", loading: "Оценка риска пакета слияния…", unavailable: "Оценка риска недоступна для этого пакета.", dryRun: "Пробное слияние прошло чисто", untouched: "Без изменения рабочей копии", split: (n) => `Пакет слишком крупный: рекомендуется разбить на безопасные группы (${n}).` },
  en: { title: "Batch merge risk", loading: "Evaluating batch merge risk…", unavailable: "Batch merge risk preview is unavailable.", dryRun: "Dry-run merge clean", untouched: "Working tree untouched", split: (n) => `Batch is too large: recommended split into ${n} safe groups.` },
};
const batchCopy = () => BATCH_COPY[getLocale()] ?? BATCH_COPY.en!;

export function BatchBlrdPreview({ plan }: { plan: BatchRiskPlan }) {
  useT();
  const copy = batchCopy();
  const { assessment } = plan;
  const groups = Array.isArray(plan.safeBatches) ? plan.safeBatches : [];
  const hasOverlap = assessment.overlapFiles > 0;
  const needsSplit = groups.length > 1 || groups.some((g) => Boolean(g.exceedsLimit));
  const highRiskPaths = Array.isArray(assessment.highRiskPaths) ? assessment.highRiskPaths : [];

  return (
    <div
      data-batch-blrd-preview="true"
      data-batch-blrd-risk={assessment.riskLevel}
      data-batch-blrd-overlaps={assessment.overlapFiles}
      className="space-y-2 rounded-xl border border-border-subtle bg-surface-subtle/35 px-3 py-2 text-[11.5px]"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="inline-flex items-center gap-1.5 font-medium text-foreground" title={t("batch.blrdTitle")}>
          <Layers className="size-3.5 shrink-0 text-muted-foreground" />
          <span>{copy.title}</span>
        </span>
        <Badge variant={blrdRiskVariant(assessment.riskLevel)} title={`BLRD riskScore: ${assessment.riskScore.toFixed(2)}`} className="px-1.5 py-0 text-[10px]">
          {blrdRiskLabel(assessment.riskLevel)}
        </Badge>
      </div>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 font-mono text-[10.5px] text-muted-foreground tabular-nums">
        <span>{t("batch.blrdFiles", { count: assessment.totalFiles })}</span>
        <span>{t("batch.blrdPackages", { count: assessment.distinctPackages })}</span>
        <span className={hasOverlap ? "font-medium text-warning-fg" : undefined}>
          {t("batch.blrdOverlaps", { count: assessment.overlapFiles })}
        </span>
        {assessment.highRiskFiles > 0 && (
          <span className="font-medium text-danger-fg">{t("batch.blrdHighRiskFiles", { count: assessment.highRiskFiles })}</span>
        )}
      </div>
      {(hasOverlap || needsSplit) && (
        <div
          data-batch-blrd-warning="true"
          className="flex items-start gap-1.5 rounded-lg border border-warning-border/80 bg-warning-bg/45 px-2.5 py-1.5 text-[11px] text-warning-fg"
        >
          <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
          <span>
            {hasOverlap
              ? t("batch.blrdOverlapWarning", { count: assessment.overlapFiles, groups: Math.max(1, groups.length) })
              : copy.split(Math.max(1, groups.length))}
          </span>
        </div>
      )}
      {groups.length > 0 && (
        <div data-batch-blrd-groups="true" className="space-y-1">
          <p className="text-[10.5px] font-medium text-muted-foreground">
            {t("batch.blrdSafeGroups", { count: groups.length })}
          </p>
          {groups.map((sub) => (
            <div
              key={sub.index}
              data-batch-blrd-group={sub.index}
              className="flex flex-wrap items-center justify-between gap-1.5 rounded-lg border border-border-subtle bg-surface px-2 py-1 text-[10.5px]"
            >
              <div className="flex flex-wrap items-center gap-1 min-w-0">
                <span className="font-mono font-semibold text-foreground-secondary">
                  {t("batch.blrdGroupLabel", { index: sub.index + 1 })}
                </span>
                {formatBlrdSubBatchTargets(sub).map((label) => (
                  <Badge key={label} variant="outline" mono className="px-1.5 py-0 text-[9.5px]">{label}</Badge>
                ))}
              </div>
              <div className="flex items-center gap-1 shrink-0">
                {sub.exceedsLimit && (
                  <Badge variant="warning" className="px-1.5 py-0 text-[9.5px]">{t("batch.blrdExceedsLimit")}</Badge>
                )}
                <Badge variant={blrdRiskVariant(sub.risk.riskLevel)} title={`BLRD riskScore: ${sub.risk.riskScore.toFixed(2)}`} className="px-1.5 py-0 text-[9.5px]">
                  {blrdRiskLabel(sub.risk.riskLevel)}
                </Badge>
              </div>
            </div>
          ))}
        </div>
      )}
      {highRiskPaths.length > 0 && (
        <div className="flex flex-wrap items-center gap-1">
          {highRiskPaths.slice(0, 5).map((file) => (
            <Badge key={file} variant="danger" mono className="px-1.5 py-0 text-[9.5px]">{file}</Badge>
          ))}
          {highRiskPaths.length > 5 && (
            <span className="font-mono text-[10px] text-muted-foreground">+{highRiskPaths.length - 5}</span>
          )}
        </div>
      )}
    </div>
  );
}

function useBatchBlrdPlan(
  open: boolean,
  batch: CompatibleMergeBatch | null,
  rev: number,
  disabled: boolean,
  planMergeBatch?: (payload: MergeBatchRequest, signal?: AbortSignal) => Promise<BatchRiskPlan>,
  overridePlan?: BatchRiskPlan | null,
) {
  const [state, setState] = React.useState<{ plan: BatchRiskPlan | null; loading: boolean; unavailable: boolean }>({
    plan: overridePlan ?? null,
    loading: false,
    unavailable: false,
  });
  const seqRef = React.useRef(0);
  const batchKey = batch ? `${queueKey(batch)}::${rev}` : "";

  React.useEffect(() => {
    if (overridePlan !== undefined) {
      setState({ plan: overridePlan, loading: false, unavailable: false });
      return;
    }
    if (!open || !batch || batch.items.length === 0 || disabled) {
      seqRef.current += 1;
      setState({ plan: null, loading: false, unavailable: false });
      return;
    }
    const controller = new AbortController();
    const seq = ++seqRef.current;
    setState((prev) => ({ plan: prev.plan, loading: true, unavailable: false }));
    const payload: MergeBatchRequest = {
      rev,
      repo: batch.repo,
      target: batch.target,
      targetHead: batch.targetHead,
      updateCheckout: batch.updateCheckout,
      items: batch.items.map((m) => ({
        source: (m.source ?? "").trim(),
        sha: m.sha.trim(),
        ...(m.syncHead?.trim() ? { syncHead: m.syncHead.trim() } : {}),
      })),
    };
    const req = planMergeBatch
      ? planMergeBatch(payload, controller.signal)
      : postGitMergeBatchPlan(payload, { signal: controller.signal });
    void req.then(
      (res) => {
        if (!controller.signal.aborted && seqRef.current === seq) {
          setState({ plan: res, loading: false, unavailable: false });
        }
      },
      () => {
        if (!controller.signal.aborted && seqRef.current === seq) {
          setState({ plan: null, loading: false, unavailable: true });
        }
      },
    );
    return () => controller.abort();
  }, [open, batchKey, disabled, planMergeBatch, overridePlan, batch, rev]);

  return state;
}

export function BatchMergeCandidateList({ batch }: { batch: CompatibleMergeBatch }) {
  const copy = batchCopy();
  return (
    <div className="space-y-2.5">
      {batch.dryRunVerified && (
        <div
          data-batch-dryrun-verified="true"
          aria-label="Проверено merge-tree (dry-run)"
          className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-success-border/75 bg-success-bg/50 px-3 py-1.5 text-[11.5px] text-success-fg"
        >
          <span className="inline-flex items-center gap-1.5 font-medium">
            <ShieldCheck className="size-3.5 shrink-0" />
            <span>{copy.dryRun}</span>
          </span>
          <span className="text-[10.5px] opacity-85">{copy.untouched}</span>
        </div>
      )}

      <p className="font-mono text-[11.5px] text-muted-foreground">{batch.target} @ {batch.targetHead.slice(0, 7)}</p>
      <div data-batch-merge-candidates="true" className="divide-y divide-border-subtle rounded-xl border border-border-subtle bg-surface-subtle/35">
        {batch.items.map((plan) => (
          <div key={`${plan.source}:${plan.sha}`} data-batch-merge-branch={plan.source ?? plan.sha} className="flex items-center justify-between gap-2 px-3 py-2 text-[12px]">
            <div className="min-w-0 space-y-0.5">
              <div className="flex items-center gap-1.5 min-w-0">
                <GitBranch className="size-3 shrink-0 text-l4-fg" />
                <span className="min-w-0 font-mono text-[11.5px] font-medium text-foreground">{plan.source}</span>
              </div>
              {Array.isArray(plan.tasks) && plan.tasks.length > 0 && (
                <div className="flex flex-wrap items-center gap-1 pl-4.5">
                  {plan.tasks.map((task) => (
                    <Badge key={task} variant="outline" mono className="px-1.5 py-0 text-[10px]">{task}</Badge>
                  ))}
                </div>
              )}
            </div>
            <span className="shrink-0 font-mono text-[10.5px] text-muted-foreground tabular-nums">{plan.sha.slice(0, 7)}</span>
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
    <div data-batch-merge-excluded="true" className="space-y-1.5 rounded-xl border border-warning-border/80 bg-warning-bg/45 px-3 py-2 text-[11.5px]">
      <div className="flex items-center gap-1.5 font-medium text-warning-fg">
        <AlertTriangle className="size-3.5 shrink-0" />
        <span>Исключены из пакета ({excluded.length}) — можно слить отдельно</span>
      </div>
      <div className="divide-y divide-warning-border/40">
        {excluded.map(({ plan, conflicts, reason }) => (
          <div key={`${plan.source}:${plan.sha}`} data-batch-excluded-branch={plan.source ?? plan.sha} className="space-y-1 py-1.5 first:pt-0.5 last:pb-0">
            <div className="flex items-center justify-between gap-2">
              <span className="truncate font-mono text-[11px] font-medium text-foreground">{plan.source}</span>
              <span className="shrink-0 font-mono text-[10px] text-muted-foreground tabular-nums">{plan.sha.slice(0, 7)}</span>
            </div>
            <p className="text-[11px] text-warning-fg">{reason}</p>
            {conflicts.length > 0 && (
              <div className="flex flex-wrap items-center gap-1">
                {conflicts.map((file) => (
                  <Badge key={file} variant="warning" mono className="px-1.5 py-0 text-[10px]">{file}</Badge>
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
    <div data-batch-merge-result="true" data-batch-merge-verified={isVerified ? "true" : "false"} className="space-y-2.5">
      <div className={isVerified
        ? "flex flex-wrap items-center justify-between gap-2 rounded-xl border border-success-border/80 bg-success-bg/60 px-3 py-2 text-[12px] text-success-fg"
        : "flex flex-wrap items-center justify-between gap-2 rounded-xl border border-warning-border/80 bg-warning-bg/60 px-3 py-2 text-[12px] text-warning-fg"}
      >
        <span className="inline-flex items-center gap-1.5 font-medium">
          {isVerified ? <CheckCircle2 className="size-3.5 shrink-0" /> : <AlertTriangle className="size-3.5 shrink-0" />}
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

      <ScrollFade fadeSize={18} className="max-h-[260px] divide-y divide-border-subtle overflow-y-auto rounded-xl border border-border-subtle bg-surface">
        {items.map((item) => (
          <div key={`${item.source}:${item.sha}`} data-batch-merge-item-status={isVerified ? "merged" : "unverified"} className="space-y-1 px-3 py-2 text-[12px]">
            <div className="flex items-center justify-between gap-2">
              <span className="inline-flex min-w-0 items-center gap-1.5 font-mono text-[11.5px] font-medium text-foreground">
                {isVerified ? <CheckCircle2 className="size-3.5 shrink-0 text-success-fg" /> : <AlertTriangle className="size-3.5 shrink-0 text-warning-fg" />}
                <span className="truncate">{item.source}</span>
              </span>
              <span className="shrink-0 font-mono text-[10.5px] text-muted-foreground tabular-nums">{item.sha.slice(0, 7)}</span>
            </div>
            <div className="flex flex-wrap items-center gap-1.5 pl-5 text-[10.5px] text-muted-foreground">
              {(item.tasks ?? []).map((t) => <Badge key={t} variant="outline" mono className="px-1.5 py-0 text-[9.5px]">{t}</Badge>)}
              {item.cleaned_branch && <span className="text-success-fg">ветка и worktree очищены</span>}
              {!item.cleaned_branch && item.cleaned_worktree && <span className="text-success-fg">worktree очищен</span>}
            </div>
            {item.cleanup_warning && <div className="pl-5 text-[11px] text-warning-fg">{item.cleanup_warning}</div>}
          </div>
        ))}
      </ScrollFade>
    </div>
  );
}

function BatchMergeDialogFooter({
  result, submitting, canConfirm, count, confirmBtnRef, onClose, onConfirm,
}: {
  result: MergeBatchResponse | null; submitting: boolean; canConfirm: boolean; count: number;
  confirmBtnRef: React.RefObject<HTMLButtonElement | null>; onClose: () => void; onConfirm: () => void;
}) {
  return (
    <DialogFooter className="flex-wrap">
      {result ? (
        <Button variant="secondary" size="sm" onClick={onClose}>Готово</Button>
      ) : (
        <>
          <Button variant="outline" size="sm" onClick={onClose} disabled={submitting}>Отмена</Button>
          <Button
            ref={confirmBtnRef}
            variant="outline"
            size="sm"
            data-batch-merge-confirm="true"
            onClick={onConfirm}
            disabled={submitting || !canConfirm}
            className="border-l4-border bg-l4-bg/65 font-medium text-l4-fg hover:bg-l4-bg"
          >
            {submitting ? <Loader2 className="size-3.5 animate-spin" /> : <GitMerge className="size-3.5" />}
            <span>{submitting ? "Слияние…" : `Слить все совместимые (${count})`}</span>
          </Button>
        </>
      )}
    </DialogFooter>
  );
}

export function isPureQueueShrink(
  before: CompatibleMergeBatch | null,
  after: CompatibleMergeBatch | null,
): boolean {
  if (!before || !after) return false;
  if (before.repo !== after.repo || before.target !== after.target) return false;
  if (after.items.length === 0 || after.items.length >= before.items.length) return false;
  const priorSha = new Map(before.items.map((m) => [(m.source ?? "").trim(), m.sha.trim()]));
  const seen = new Set<string>();
  for (const item of after.items) {
    const src = (item.source ?? "").trim();
    if (!src || seen.has(src)) return false;
    seen.add(src);
    if (priorSha.get(src) !== item.sha.trim()) return false;
  }
  return true;
}

function shrinkRemovedSources(before: CompatibleMergeBatch, after: CompatibleMergeBatch): string[] {
  const next = new Set(after.items.map((m) => (m.source ?? "").trim()));
  return before.items.map((m) => (m.source ?? "").trim()).filter((src) => Boolean(src) && !next.has(src));
}

function useBatchMergeSession(open: boolean, batch: CompatibleMergeBatch | null) {
  const [reviewed, setReviewed] = React.useState(open ? batch : undefined);
  const [autoMergedSources, setAutoMergedSources] = React.useState<string[]>([]);
  const [cleanupWorktree, setCleanupWorktree] = React.useState(false);
  const [result, setResult] = React.useState<MergeBatchResponse | null>(null);
  const [errorMsg, setErrorMsg] = React.useState<string | null>(null);
  const [submitting, setSubmitting] = React.useState(false);
  const rawChanged = reviewed !== undefined && queueKey(reviewed) !== queueKey(batch);
  const pureShrink = !submitting && !result && rawChanged && isPureQueueShrink(reviewed ?? null, batch);
  const changed = rawChanged && !pureShrink;
  const shrunkSources = pureShrink && reviewed && batch
    ? [...new Set([...autoMergedSources, ...shrinkRemovedSources(reviewed, batch)])]
    : autoMergedSources;

  React.useEffect(() => {
    if (!open) {
      setReviewed(undefined);
      setAutoMergedSources([]);
      setCleanupWorktree(false);
      setResult(null);
      setErrorMsg(null);
    } else if (pureShrink && reviewed && batch) {
      const removed = shrinkRemovedSources(reviewed, batch);
      setAutoMergedSources((prev) => [...new Set([...prev, ...removed])]);
      setReviewed(batch);
    } else {
      setReviewed((previous) => previous === undefined ? batch : previous);
      if (changed) setCleanupWorktree(false);
    }
  }, [open, batch, changed, pureShrink, reviewed]);

  function reviewCurrent() {
    setAutoMergedSources([]);
    setCleanupWorktree(false);
    setErrorMsg(null);
    setReviewed(batch);
  }

  return { changed, reviewed, shrunkSources, reviewCurrent, cleanupWorktree, setCleanupWorktree,
    result, setResult, errorMsg, setErrorMsg, submitting, setSubmitting };
}

function BatchBlrdSection({ blrd }: { blrd: ReturnType<typeof useBatchBlrdPlan> }) {
  const copy = batchCopy();
  if (blrd.loading) {
    return (
      <div data-batch-blrd-loading="true" className="flex items-center gap-1.5 rounded-xl border border-border-subtle bg-surface-subtle/35 px-3 py-2 text-[11px] text-muted-foreground">
        <Loader2 className="size-3.5 animate-spin shrink-0" />
        <span>{copy.loading}</span>
      </div>
    );
  }
  if (blrd.plan) return <BatchBlrdPreview plan={blrd.plan} />;
  if (blrd.unavailable) return <p data-batch-blrd-fallback="true" className="text-[11px] text-muted-foreground">{copy.unavailable}</p>;
  return null;
}

export function BatchMergeDialog({
  open, onOpenChange, batch, rev, onRefresh, submitMergeBatch, planMergeBatch, blrdPlan,
}: BatchMergeDialogProps) {
  useT();
  const { changed, reviewed, shrunkSources, reviewCurrent, cleanupWorktree, setCleanupWorktree, result,
    setResult, errorMsg, setErrorMsg, submitting, setSubmitting } = useBatchMergeSession(open, batch);
  const blrd = useBatchBlrdPlan(open, batch, rev, Boolean(result), planMergeBatch, blrdPlan);
  const mergeBatchMutation = usePostGitMergeBatch();
  const confirmBtnRef = React.useRef<HTMLButtonElement>(null);
  const count = batch?.items.length ?? 0;
  const canConfirm = Boolean(batch) && !changed && count > 0;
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
      onRefresh?.();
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
      <DialogContent data-batch-merge-dialog="true" initialFocus={canConfirm && !result ? confirmBtnRef : undefined} className="flex max-h-[92dvh] flex-col [overflow-wrap:anywhere]" hideClose={submitting}>
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <GitMerge className="size-4 text-l4-fg" />
            <span className="min-w-0">Пакетное слияние{targetBranch && ` → ${targetBranch}`}</span>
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
          {!result && !changed && shrunkSources.length > 0 && targetBranch && (
            <div role="status" data-batch-queue-shrunk="true" className="flex items-start gap-1.5 rounded-xl border border-border-subtle bg-surface-subtle/45 px-3 py-1.5 text-[11.5px] text-muted-foreground">
              <CheckCircle2 className="mt-0.5 size-3.5 shrink-0 text-success-fg" />
              <span>Уже влиты в <span className="font-mono">{targetBranch}</span>: <span className="font-mono text-foreground">{shrunkSources.join(", ")}</span></span>
            </div>
          )}
          {result ? (
            <BatchMergeResultList result={result} />
          ) : batch ? (
            <>
              <BatchMergeCandidateList batch={batch} />
              <BatchBlrdSection blrd={blrd} />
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
            <div role="alert" data-batch-merge-error="true" className="flex items-start justify-between gap-2 rounded-xl border border-danger-border bg-danger-bg/60 px-3 py-2 text-[12px] text-danger-fg">
              <span className="inline-flex items-start gap-1.5">
                <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
                <span>{errorMsg}</span>
              </span>
              {onRefresh && (
                <Button variant="outline" size="xs" onClick={onRefresh} className="shrink-0">
                  <RefreshCw className="size-3" />Обновить
                </Button>
              )}
            </div>
          )}
        </ScrollFade>

        <BatchMergeDialogFooter
          result={result}
          submitting={submitting}
          canConfirm={canConfirm}
          count={count}
          confirmBtnRef={confirmBtnRef}
          onClose={() => onOpenChange(false)}
          onConfirm={() => void handleConfirm()}
        />
      </DialogContent>
    </Dialog>
  );
}
