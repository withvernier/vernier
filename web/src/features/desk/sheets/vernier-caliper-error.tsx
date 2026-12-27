import { AlertTriangle, RefreshCw, RotateCcw, X } from "lucide-react";
import { useT } from "@/lib/i18n";

const TRANSIENT_MERGE_QUEUE_ERROR_PATTERNS = [
  "состав пакетного слияния",
  "очередь изменилась",
  "база данных временно перегружена",
  "sqlstate 57014",
  "statement timeout",
  "l4_interrupted",
  "проверка слияния прервана",
  "batch queue changed",
  "database temporarily overloaded",
] as const;

const EXTERNAL_MERGE_DEPENDENCY_BLOCK_PATTERNS = [
  "проверка задачи ещё не завершена",
  "проверка задачи еще не завершена",
  "результат вернули на доработку",
  "incomplete",
] as const;

export function isTransientMergeQueueError(errorText: string): boolean {
  const normalized = errorText.trim().toLowerCase();
  if (!normalized) return false;
  return TRANSIENT_MERGE_QUEUE_ERROR_PATTERNS.some((pattern) =>
    normalized.includes(pattern),
  );
}

export function isExternalMergeDependencyBlock(errorText: string): boolean {
  const normalized = errorText.trim().toLowerCase();
  if (!normalized) return false;
  return EXTERNAL_MERGE_DEPENDENCY_BLOCK_PATTERNS.some((pattern) =>
    normalized.includes(pattern),
  );
}

interface CaliperMergeErrorBannerProps {
  mergeError: string;
  isMutating?: boolean;
  onRetryMerge?: () => void;
  onReturnWithError?: (errorText: string) => void;
  onDismissMergeError?: () => void;
}

export function CaliperMergeErrorBanner({
  mergeError,
  isMutating,
  onRetryMerge,
  onReturnWithError,
  onDismissMergeError,
}: CaliperMergeErrorBannerProps) {
  const tr = useT();
  const transient = isTransientMergeQueueError(mergeError);
  const externalBlock = isExternalMergeDependencyBlock(mergeError);
  const hideReturnWithError = transient || externalBlock;
  const showReturnWithError = Boolean(onReturnWithError) && !hideReturnWithError;
  return (
    <div
      data-merge-error-banner="true"
      data-merge-error-transient={transient ? "true" : "false"}
      data-merge-error-external-block={externalBlock ? "true" : "false"}
      className="bg-danger-bg/20 px-3.5 py-2.5 space-y-2"
    >
      <div className="flex items-start justify-between gap-2">
        <div className="min-w-0 space-y-0.5">
          <div className="inline-flex items-center gap-1.5 text-[11px] font-semibold uppercase tracking-[0.05em] text-danger-fg">
            <AlertTriangle className="size-3.5 shrink-0" />
            <span>{tr("sheet.caliperMergeFailed")}</span>
          </div>
          <p className="text-[12px] leading-snug text-foreground [overflow-wrap:anywhere]">
            {mergeError}
          </p>
        </div>
        {onDismissMergeError && (
          <button
            type="button"
            onClick={onDismissMergeError}
            aria-label={tr("sheet.caliperDismissMergeError")}
            className="rounded-md p-1 text-muted-foreground hover:bg-surface/60 hover:text-foreground cursor-pointer shrink-0"
          >
            <X className="size-3.5" />
          </button>
        )}
      </div>
      <div className="flex flex-wrap items-center gap-1.5">
        {showReturnWithError && onReturnWithError && (
          <button
            type="button"
            disabled={isMutating}
            onClick={() =>
              onReturnWithError(
                tr("sheet.caliperReturnMergeErrorPayload", {
                  error: mergeError,
                }),
              )
            }
            className="inline-flex items-center gap-1 rounded-md border border-danger-border bg-surface px-2 py-1 text-[11.5px] font-medium text-danger-fg transition-colors hover:bg-danger-bg/40 cursor-pointer disabled:opacity-50"
          >
            <RotateCcw className="size-3" />
            {tr("sheet.caliperReturnWithError")}
          </button>
        )}
        {onRetryMerge && (
          <button
            type="button"
            disabled={isMutating}
            onClick={onRetryMerge}
            className={
              hideReturnWithError
                ? "inline-flex items-center gap-1 rounded-md border border-l4-border bg-l4-bg/65 px-2.5 py-1 text-[11.5px] font-medium text-l4-fg transition-colors hover:bg-l4-bg cursor-pointer disabled:opacity-50"
                : "inline-flex items-center gap-1 rounded-md border border-border bg-surface px-2 py-1 text-[11.5px] font-medium text-foreground transition-colors hover:bg-surface-subtle cursor-pointer disabled:opacity-50"
            }
          >
            <RefreshCw className="size-3" />
            {tr("sheet.caliperRetryMerge")}
          </button>
        )}
      </div>
    </div>
  );
}
