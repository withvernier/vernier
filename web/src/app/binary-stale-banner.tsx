import { AlertTriangle, RefreshCw, Terminal, X } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { useServerCapabilitiesSnapshot } from "@/api/desk/capabilities";
import { useGetState } from "@/api/generated/desk";
import { CopyChip } from "@/components/ui/copy-chip";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";

export const DOGFOOD_COMMAND = "make dogfood";
export const BINARY_STALE_TOAST_ID = "binary-stale";

export interface BinaryStaleIndicatorProps {
  stale?: boolean;
  reason?: string;
  headSha?: string;
  buildVersion?: string;
  isRemote?: boolean;
  onRefresh?: () => void;
}

type WebkitRebuildWindow = {
  webkit?: {
    messageHandlers?: {
      vernierRebuildApp?: { postMessage: (msg: string) => void };
    };
  };
};

function hasMacosRebuildBridge(): boolean {
  if (typeof window === "undefined") return false;
  const wk = (window as unknown as WebkitRebuildWindow).webkit;
  return Boolean(wk?.messageHandlers?.vernierRebuildApp);
}

function triggerMacosRebuild() {
  if (typeof window === "undefined") return;
  const wk = (window as unknown as WebkitRebuildWindow).webkit;
  wk?.messageHandlers?.vernierRebuildApp?.postMessage("rebuild");
}

function reloadWindow() {
  if (typeof window !== "undefined") {
    window.location?.reload?.();
  }
}

const REBUILD_RESET_MS = 15_000;

export interface MacosRebuildButtonProps {
  rebuilding?: boolean;
  onRebuild?: () => void;
}

export function MacosRebuildButton({
  rebuilding: controlledRebuilding,
  onRebuild,
}: MacosRebuildButtonProps) {
  const t = useT();
  const [localRebuilding, setLocalRebuilding] = React.useState(false);
  const resetTimerRef = React.useRef<number | null>(null);
  const rebuilding = controlledRebuilding ?? localRebuilding;

  React.useEffect(() => {
    return () => {
      if (resetTimerRef.current !== null) {
        window.clearTimeout(resetTimerRef.current);
      }
    };
  }, []);

  if (!hasMacosRebuildBridge()) return null;

  const handleClick = () => {
    if (rebuilding) return;
    if (onRebuild) {
      onRebuild();
      return;
    }
    setLocalRebuilding(true);
    triggerMacosRebuild();
    if (resetTimerRef.current !== null) {
      window.clearTimeout(resetTimerRef.current);
    }
    resetTimerRef.current = window.setTimeout(() => {
      resetTimerRef.current = null;
      setLocalRebuilding(false);
    }, REBUILD_RESET_MS);
  };

  return (
    <button
      type="button"
      data-macos-rebuild-trigger="true"
      data-macos-rebuilding={rebuilding ? "true" : undefined}
      aria-busy={rebuilding || undefined}
      disabled={rebuilding}
      onClick={handleClick}
      className="inline-flex h-6 shrink-0 items-center gap-1 rounded-lg border border-warning-border bg-warning-bg px-2 text-[10.5px] font-medium text-warning-fg hover:border-warning-fg/50 hover:bg-surface-subtle transition-colors cursor-pointer disabled:opacity-60 disabled:cursor-not-allowed"
    >
      <RefreshCw className={cn("size-3", rebuilding && "animate-spin")} />
      <span>
        {rebuilding
          ? t("header.binaryStaleUpdating")
          : t("header.binaryStaleRefresh")}
      </span>
    </button>
  );
}

export function resolveBinaryStaleKey({
  headSha,
  buildVersion,
  reason,
}: Pick<
  BinaryStaleIndicatorProps,
  "headSha" | "buildVersion" | "reason"
>): string {
  return headSha?.trim() || buildVersion?.trim() || reason?.trim() || "stale";
}

export interface BinaryStaleToastCardProps {
  reason?: string;
  defaultExpanded?: boolean;
  isRemote?: boolean;
  onDismiss: () => void;
  onRefresh?: () => void;
}

/**
 * Compact, non-blocking corner chip shown when vrn-desk binary lags behind repository HEAD.
 * Clicking the chip expands the full reason and `make dogfood` / Refresh actions in an upward popover.
 */
export function BinaryStaleToastCard({
  reason,
  defaultExpanded = false,
  isRemote,
  onDismiss,
  onRefresh,
}: BinaryStaleToastCardProps) {
  const t = useT();
  const capabilities = useServerCapabilitiesSnapshot();
  const remoteMode = isRemote ?? capabilities.mode === "remote";
  const [expanded, setExpanded] = React.useState(defaultExpanded);
  const trimmedReason = reason?.trim() || "";
  const description = trimmedReason || t("header.binaryStaleDefaultReason");
  const useMacosBridge = !remoteMode && !onRefresh && hasMacosRebuildBridge();

  const handleRefresh = () => {
    if (onRefresh) {
      onRefresh();
      return;
    }
    reloadWindow();
  };

  return (
    <div
      role="status"
      aria-live="polite"
      data-binary-stale-toast="true"
      data-binary-stale-expanded={expanded ? "true" : "false"}
      data-binary-stale-reason={trimmedReason || undefined}
      className="relative inline-flex flex-col items-start"
    >
      {expanded && (
        <div
          data-binary-stale-popover="true"
          className="absolute left-0 bottom-full mb-1.5 w-[312px] max-w-[calc(100vw-24px)] rounded-xl border border-warning-border bg-surface p-3 text-foreground shadow-xl space-y-2"
        >
          <p className="text-[11.5px] leading-snug text-foreground-secondary">
            {description}
          </p>
          <div className="flex flex-wrap items-center gap-1.5 pt-0.5">
            {!remoteMode && (
              <CopyChip
                value={DOGFOOD_COMMAND}
                kind="cmd"
                icon={<Terminal />}
                className="h-6 border-warning-border bg-surface-subtle text-[10.5px] text-foreground"
              />
            )}
            {useMacosBridge ? (
              <MacosRebuildButton />
            ) : (
              <button
                type="button"
                data-binary-stale-refresh="true"
                onClick={handleRefresh}
                className="inline-flex h-6 shrink-0 items-center gap-1 rounded-lg border border-warning-border bg-warning-bg px-2 text-[10.5px] font-medium text-warning-fg hover:border-warning-fg/50 hover:bg-surface-subtle transition-colors cursor-pointer"
              >
                <RefreshCw className="size-3" aria-hidden="true" />
                <span>{t("header.binaryStaleRefresh")}</span>
              </button>
            )}
          </div>
        </div>
      )}

      <div className="inline-flex h-7 items-center gap-1 rounded-lg border border-warning-border/80 bg-surface/95 pl-2 pr-1 text-[11px] font-medium text-warning-fg shadow-md backdrop-blur-md">
        <button
          type="button"
          data-binary-stale-toggle="true"
          aria-expanded={expanded}
          title={description}
          onClick={() => setExpanded((v) => !v)}
          className="inline-flex items-center gap-1.5 whitespace-nowrap hover:text-foreground transition-colors cursor-pointer outline-none"
        >
          <AlertTriangle className="size-3 shrink-0 text-warning-fg" aria-hidden="true" />
          <span>{t("header.binaryStaleTitle")}</span>
        </button>
        <button
          type="button"
          aria-label={t("header.binaryStaleDismiss")}
          data-binary-stale-dismiss="true"
          onClick={onDismiss}
          className="inline-flex size-5 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-surface-hover hover:text-foreground transition-colors cursor-pointer"
        >
          <X className="size-3" aria-hidden="true" />
        </button>
      </div>
    </div>
  );
}

/**
 * Headless controller that syncs /api/state binary_stale into a persistent dismissible Sonner toast.
 * Always returns null so no floating pill is rendered over the workspace canvas.
 */
export function BinaryStaleIndicator({
  stale,
  reason,
  headSha,
  buildVersion,
  isRemote,
  onRefresh,
}: BinaryStaleIndicatorProps) {
  const capabilities = useServerCapabilitiesSnapshot();
  const remoteMode = isRemote ?? capabilities.mode === "remote";
  const trimmedReason = reason?.trim() || "";
  const staleKey = resolveBinaryStaleKey({ headSha, buildVersion, reason });

  const dismissedKeyRef = React.useRef<string | null>(null);
  const activeKeyRef = React.useRef<string | null>(null);
  const activeReasonRef = React.useRef<string | null>(null);
  const programmaticDismissRef = React.useRef(false);
  const onRefreshRef = React.useRef(onRefresh);
  onRefreshRef.current = onRefresh;

  React.useEffect(() => {
    if (!stale) {
      dismissedKeyRef.current = null;
      if (activeKeyRef.current !== null) {
        programmaticDismissRef.current = true;
        activeKeyRef.current = null;
        activeReasonRef.current = null;
        toast.dismiss(BINARY_STALE_TOAST_ID);
        programmaticDismissRef.current = false;
      }
      return;
    }

    if (dismissedKeyRef.current === staleKey) return;
    if (
      activeKeyRef.current === staleKey &&
      activeReasonRef.current === trimmedReason
    ) {
      return;
    }

    activeKeyRef.current = staleKey;
    activeReasonRef.current = trimmedReason;

    toast.custom(
      (toastId) => (
        <BinaryStaleToastCard
          reason={trimmedReason}
          isRemote={remoteMode}
          onRefresh={
            onRefreshRef.current ? () => onRefreshRef.current?.() : undefined
          }
          onDismiss={() => {
            dismissedKeyRef.current = staleKey;
            activeKeyRef.current = null;
            activeReasonRef.current = null;
            toast.dismiss(toastId);
          }}
        />
      ),
      {
        id: BINARY_STALE_TOAST_ID,
        position: "bottom-left",
        duration: Number.POSITIVE_INFINITY,
        className: "!border-0 !bg-transparent !p-0 !shadow-none",
        style: { right: "auto" },
        onDismiss: () => {
          if (
            !programmaticDismissRef.current &&
            activeKeyRef.current === staleKey
          ) {
            dismissedKeyRef.current = staleKey;
            activeKeyRef.current = null;
            activeReasonRef.current = null;
          }
        },
      },
    );
  }, [stale, staleKey, trimmedReason, remoteMode]);

  React.useEffect(() => {
    return () => {
      if (activeKeyRef.current !== null) {
        programmaticDismissRef.current = true;
        activeKeyRef.current = null;
        activeReasonRef.current = null;
        toast.dismiss(BINARY_STALE_TOAST_ID);
        programmaticDismissRef.current = false;
      }
    };
  }, []);

  return null;
}

type ExtendedBinaryStaleSnapshot = {
  binary_stale?: boolean;
  binary_stale_reason?: string;
  head_sha?: string;
  build_version?: string;
};

/**
 * Connected wrapper reading binary_stale / binary_stale_reason directly
 * from the TanStack Query cache populated by useDeskData without extra fetches.
 */
export function LiveBinaryStaleIndicator({ enabled }: { enabled: boolean }) {
  const stateQuery = useGetState(undefined, {
    query: {
      enabled: false,
    },
  });

  const data = stateQuery.data as ExtendedBinaryStaleSnapshot | undefined;

  return (
    <BinaryStaleIndicator
      stale={enabled && Boolean(data?.binary_stale)}
      reason={data?.binary_stale_reason}
      headSha={data?.head_sha}
      buildVersion={data?.build_version}
    />
  );
}
