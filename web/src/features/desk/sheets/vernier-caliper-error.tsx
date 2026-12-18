import { RefreshCw, RotateCcw, X } from "lucide-react";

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
  return (
    <div
      data-merge-error-banner="true"
      className="bg-danger-bg/35 px-3 py-2.5 space-y-2"
    >
      <div className="flex items-start justify-between gap-2">
        <div className="min-w-0 space-y-0.5">
          <div className="text-[11px] font-semibold uppercase tracking-[0.05em] text-danger-fg">
            ≠ Слияние не прошло
          </div>
          <p className="text-[12px] leading-snug text-foreground [overflow-wrap:anywhere]">
            {mergeError}
          </p>
        </div>
        {onDismissMergeError && (
          <button
            type="button"
            onClick={onDismissMergeError}
            aria-label="Скрыть ошибку слияния"
            className="rounded-md p-1 text-muted-foreground hover:bg-surface/60 hover:text-foreground cursor-pointer shrink-0"
          >
            <X className="size-3.5" />
          </button>
        )}
      </div>
      <div className="flex flex-wrap items-center gap-1.5">
        {onReturnWithError && (
          <button
            type="button"
            disabled={isMutating}
            onClick={() => onReturnWithError(`Слияние L4 не прошло: ${mergeError}`)}
            className="inline-flex items-center gap-1 rounded-md border border-danger-border bg-surface px-2 py-1 text-[11.5px] font-medium text-danger-fg transition-colors hover:bg-danger-bg/50 cursor-pointer disabled:opacity-50"
          >
            <RotateCcw className="size-3" />
            Вернуть с этой ошибкой
          </button>
        )}
        {onRetryMerge && (
          <button
            type="button"
            disabled={isMutating}
            onClick={onRetryMerge}
            className="inline-flex items-center gap-1 rounded-md border border-border bg-surface px-2 py-1 text-[11.5px] font-medium text-foreground transition-colors hover:bg-surface-subtle cursor-pointer disabled:opacity-50"
          >
            <RefreshCw className="size-3" />
            Повторить слияние
          </button>
        )}
      </div>
    </div>
  );
}
