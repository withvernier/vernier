import { FileDiff, X } from "lucide-react";
import * as React from "react";
import { getDeskApiError } from "@/api/desk/http-helpers";
import { getLiveDiff, type LiveDiffSnapshot } from "@/api/desk/live-diff";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { type Locale, useLocale, useT } from "@/lib/i18n";

export const LIVE_DIFF_POLL_MS = 3_000;

export type LiveDiffTarget = {
  dispatchId: number;
  label: string;
};

export function LiveDiffButton({
  onClick,
  compact = false,
}: {
  onClick: React.MouseEventHandler<HTMLButtonElement>;
  compact?: boolean;
}) {
  return (
    <Button
      type="button" variant="ghost" size={compact ? "icon-sm" : "xs"}
      aria-haspopup="dialog" aria-label="Live diff" title="Live diff"
      data-live-diff-trigger
      onClick={onClick}
    >
      <FileDiff className="size-3.5" aria-hidden="true" />
      {!compact && "Live diff"}
    </Button>
  );
}

function useLiveDiff(dispatchId: number) {
  const [snapshot, setSnapshot] = React.useState<LiveDiffSnapshot>();
  const [error, setError] = React.useState("");
  const [attempt, retry] = React.useReducer((count: number) => count + 1, 0);

  React.useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    let timer: ReturnType<typeof setTimeout>;
    let previous: LiveDiffSnapshot | undefined;

    async function refresh() {
      try {
        previous = await getLiveDiff(dispatchId, { previous, signal });
        if (signal.aborted) return;
        setSnapshot(previous);
        setError("");
      } catch (failure) {
        if (signal.aborted) return;
        const status = getDeskApiError(failure)?.status;
        if (status === 401 || status === 403) {
          setSnapshot(undefined);
          setError("Operator access is required to view this worktree.");
          return;
        }
        if (status === 404) {
          setError("The worktree is no longer available.");
          return;
        }
        setError("Could not refresh the live diff.");
      }
      if (previous?.running) timer = setTimeout(refresh, LIVE_DIFF_POLL_MS);
    }

    setError("");
    void refresh();
    return () => {
      clearTimeout(timer);
      controller.abort();
    };
  }, [dispatchId, attempt]);

  return { snapshot, error, retry };
}

function LiveDiffChanges({ snapshot, locale }: { snapshot: LiveDiffSnapshot; locale: Locale }) {
  const time = new Intl.DateTimeFormat(locale, { hour: "numeric", minute: "numeric", second: "numeric" })
    .format(new Date(snapshot.updated_at));
  return (
    <>
      <p className="text-xs text-muted-foreground">
        <span className={snapshot.running ? "font-medium text-success-fg" : undefined}>
          {snapshot.running ? "Running" : "Run ended"}
        </span>
        {" · Checked at "}
        <time dateTime={snapshot.updated_at}>{time}</time>
      </p>
      {snapshot.truncated && (
        <p role="status" className="rounded-lg bg-surface-subtle p-2 text-sm text-warning-fg">
          This snapshot is incomplete. Some worktree changes are omitted.
        </p>
      )}
      {!snapshot.files.length && !snapshot.truncated && (
        <p role="status" className="text-sm text-muted-foreground">No worktree changes.</p>
      )}
      {!!snapshot.files.length && (
        <ul aria-label="Changed files" className="divide-y divide-border-subtle rounded-lg border border-border-subtle">
          {snapshot.files.map((file, index) => (
            <li
              key={`${index}:${file.path}`}
              className="flex flex-wrap items-baseline gap-x-3 gap-y-1 px-3 py-1.5 text-xs"
            >
              <code className="min-w-0 flex-1 wrap-anywhere">{file.path}</code>
              <span className="capitalize text-muted-foreground">{file.status}</span>
              {file.binary ? (
                <span className="text-muted-foreground">Binary</span>
              ) : (
                <span className="shrink-0 font-mono tabular-nums">
                  <span className="text-success-fg">+{file.added}</span>
                  {" "}
                  <span className="text-danger-fg">−{file.deleted}</span>
                </span>
              )}
            </li>
          ))}
        </ul>
      )}
      {snapshot.patch && (
        <pre className="whitespace-pre-wrap wrap-anywhere rounded-lg border border-border-subtle bg-canvas p-3 font-mono text-xs leading-relaxed">
          <code>{snapshot.patch}</code>
        </pre>
      )}
    </>
  );
}

export function LiveDiffBody({ dispatchId }: { dispatchId: number }) {
  const [locale] = useLocale();
  const t = useT();
  const { snapshot, error, retry } = useLiveDiff(dispatchId);
  return (
    <div className="min-h-0 flex-1 space-y-3 overflow-y-auto overscroll-contain px-5 py-4">
      {!snapshot && !error && <p role="status" className="text-sm text-muted-foreground">{t("common.loading")}</p>}
      {error && (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-surface-subtle p-2">
          <p role="alert" className="text-sm text-danger-fg">{error}</p>
          <Button type="button" variant="outline" size="xs" onClick={retry}>{t("common.retry")}</Button>
        </div>
      )}
      {snapshot && <LiveDiffChanges snapshot={snapshot} locale={locale} />}
    </div>
  );
}

export function LiveDiffDrawer({
  target,
  onClose,
  finalFocus,
}: {
  target: LiveDiffTarget | null;
  onClose: () => void;
  finalFocus?: React.RefObject<HTMLButtonElement | null>;
}) {
  return (
    <Dialog open={target !== null} onOpenChange={(open) => { if (!open) onClose(); }}>
      <DialogContent
        hideClose
        finalFocus={finalFocus}
        data-live-diff-drawer={target?.dispatchId}
        className="inset-y-0 right-0 left-auto flex h-dvh w-[min(100vw,48rem)] flex-col rounded-none border-y-0 border-r-0
          translate-x-0 translate-y-0 data-[starting-style]:translate-x-full data-[ending-style]:translate-x-full
          data-[starting-style]:translate-y-0 data-[ending-style]:translate-y-0
          data-[starting-style]:scale-100 data-[ending-style]:scale-100"
      >
        <DialogHeader className="flex shrink-0 items-center justify-between gap-3 border-b border-border-subtle pr-5">
          <div className="min-w-0">
            <DialogTitle>Live diff</DialogTitle>
            <p className="mt-1 truncate font-mono text-xs text-muted-foreground" title={target?.label}>{target?.label}</p>
          </div>
          <Button type="button" variant="ghost" size="icon-sm" aria-label="Close live diff" onClick={onClose}>
            <X className="size-4" aria-hidden="true" />
          </Button>
        </DialogHeader>
        {target && <LiveDiffBody key={target.dispatchId} dispatchId={target.dispatchId} />}
      </DialogContent>
    </Dialog>
  );
}
