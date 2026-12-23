import { GitPullRequest } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  extractPRNumberFromUrl,
  fetchPRPreview,
  type PRDeliveryStatus,
  type PRImportedComment,
  type PRPreviewResponse,
  type PRPreviewResult,
  type PRRemoteStatusResponse,
} from "@/features/desk/sheets/pr-publish-api";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import { ScrollFade } from "@/lib/use-scroll-fade";
import {
  formatCheckoutSkipNotice,
  type ProjectBranchSwitchRequest,
  type ProjectBranchSwitchResponse,
  switchProjectBranch,
} from "./workspace-branch-actions";

const LazyPRPublishPanel = React.lazy(() =>
  import("@/features/desk/sheets/pr-publish-panel").then((m) => ({ default: m.PRPublishPanel })),
);

export interface BranchPRChipState {
  status: PRDeliveryStatus | null;
  statusLabel: "Влит" | "PR открыт" | null;
  statusTone: "success" | "info" | null;
  aheadCount: number;
}

export function deriveBranchPRChipState(
  preview: PRPreviewResponse | null,
): BranchPRChipState {
  const status = preview?.delivery?.status ?? null;
  const aheadCount =
    typeof preview?.ahead === "number" && preview.ahead > 0 ? preview.ahead : 0;
  if (status === "merged") {
    return { status, statusLabel: "Влит", statusTone: "success", aheadCount };
  }
  if (status === "published") {
    return { status, statusLabel: "PR открыт", statusTone: "info", aheadCount };
  }
  return { status, statusLabel: null, statusTone: null, aheadCount };
}

export interface BranchPRDialogBodyProps {
  source: string;
  target: string;
  rev?: number;
  initialPreview?: PRPreviewResponse | null;
  initialUnavailable?: boolean;
  initialRemoteStatus?: PRRemoteStatusResponse | null;
  initialImportedComments?: PRImportedComment[] | null;
  initialSyncCheckedUnmerged?: boolean;
  onPreviewChange?: (preview: PRPreviewResponse | null) => void;
  onSwitchToBaseBranch?: () => void;
  switchingToBaseBranch?: boolean;
}

export function BranchPRDialogBody({
  source,
  target,
  rev,
  initialPreview,
  initialUnavailable,
  initialRemoteStatus,
  initialImportedComments,
  initialSyncCheckedUnmerged,
  onPreviewChange,
  onSwitchToBaseBranch,
  switchingToBaseBranch,
}: BranchPRDialogBodyProps) {
  const tr = useT();
  return (
    <ScrollFade
      fadeSize={20}
      data-branch-pr-dialog-body="true"
      className="max-h-[82vh] overflow-y-auto"
    >
      <div className="px-5 pt-5 pb-3 pr-11">
        <div
          data-branch-pr-dialog-title="true"
          className="font-heading text-[15px] font-semibold leading-snug tracking-[-0.02em] text-foreground font-mono"
        >
          PR: {source} -&gt; {target}
        </div>
        <p className="mt-1 text-[12px] leading-relaxed text-muted-foreground">
          Доставка ветки и всех влитых задач в {target} с явным
          A4-подтверждением.
        </p>
      </div>
      <React.Suspense fallback={<p role="status" className="px-5 pb-5 text-xs text-muted-foreground">{tr("common.loading")}</p>}>
        <LazyPRPublishPanel
          mode="branch"
          source={source}
          target={target}
          rev={rev}
          hideHeader
          defaultExpanded
          initialPreview={initialPreview}
          initialUnavailable={initialUnavailable}
          initialRemoteStatus={initialRemoteStatus}
          initialImportedComments={initialImportedComments}
          initialSyncCheckedUnmerged={initialSyncCheckedUnmerged}
          onPreviewChange={onPreviewChange}
          onSwitchToBaseBranch={onSwitchToBaseBranch}
          switchingToBaseBranch={switchingToBaseBranch}
        />
      </React.Suspense>
    </ScrollFade>
  );
}

export async function switchBackToBaseBranch(params: {
  baseBranch: string;
  switchBranch?: (
    payload: ProjectBranchSwitchRequest,
  ) => Promise<ProjectBranchSwitchResponse>;
  onBranchChanged?: () => void;
}): Promise<ProjectBranchSwitchResponse> {
  const execSwitch = params.switchBranch ?? switchProjectBranch;
  const res = await execSwitch({
    branch: params.baseBranch,
    create_from_base: false,
    sync_checkout: true,
  });
  const skipNotice = formatCheckoutSkipNotice(res);
  if (skipNotice) toast.info(skipNotice);
  else toast.success(`Активная ветка: ${res.active_branch}`);
  params.onBranchChanged?.();
  return res;
}

export interface UseBranchPRControllerOptions {
  liveReady: boolean;
  activeBranch: string;
  baseBranch?: string;
  rev?: number;
  active?: boolean;
  onBranchChanged?: () => void;
  defaultOpen?: boolean;
  initialPreview?: PRPreviewResponse | null;
  initialUnavailable?: boolean;
  fetchPreview?: (params: {
    source: string;
    target: string;
    mode: "branch";
  }) => Promise<PRPreviewResult>;
  switchBranch?: (
    payload: ProjectBranchSwitchRequest,
  ) => Promise<ProjectBranchSwitchResponse>;
}

export interface BranchPRController {
  source: string;
  target: string;
  visible: boolean;
  open: boolean;
  setOpen: React.Dispatch<React.SetStateAction<boolean>>;
  preview: PRPreviewResponse | null;
  setPreview: React.Dispatch<React.SetStateAction<PRPreviewResponse | null>>;
  chipState: BranchPRChipState;
  switchingBase: boolean;
  handleSwitchToBaseBranch: () => Promise<void>;
}

export function useBranchPRController({
  liveReady,
  activeBranch,
  baseBranch = "",
  rev,
  active = false,
  onBranchChanged,
  defaultOpen = false,
  initialPreview,
  initialUnavailable = false,
  fetchPreview = fetchPRPreview,
  switchBranch = switchProjectBranch,
}: UseBranchPRControllerOptions): BranchPRController {
  const source = activeBranch.trim();
  const target = baseBranch.trim();
  const visible = Boolean(liveReady && source && target && source !== target);

  const [open, setOpen] = React.useState(defaultOpen);
  const [preview, setPreview] = React.useState<PRPreviewResponse | null>(
    initialPreview ?? null,
  );
  const [switchingBase, setSwitchingBase] = React.useState(false);

  const branchPairRef = React.useRef(`${source}\0${target}`);
  const fetchedKeyRef = React.useRef<string | null>(null);
  const shouldLoad = Boolean(active || open);
  const fetchKey = `${source}\0${target}\0${rev ?? ""}`;

  React.useEffect(() => {
    const nextPair = `${source}\0${target}`;
    if (branchPairRef.current !== nextPair) {
      branchPairRef.current = nextPair;
      fetchedKeyRef.current = null;
      if (initialPreview === undefined) {
        setPreview(null);
      }
    }
    if (initialPreview !== undefined) {
      setPreview(initialPreview);
      fetchedKeyRef.current = fetchKey;
      return;
    }
    if (!visible || initialUnavailable) {
      setPreview(null);
      fetchedKeyRef.current = null;
      return;
    }
    if (!shouldLoad || fetchedKeyRef.current === fetchKey) {
      return;
    }
    let cancelled = false;
    void fetchPreview({ source, target, mode: "branch" }).then((res) => {
      if (cancelled) return;
      if (res.preview) {
        fetchedKeyRef.current = fetchKey;
        setPreview(res.preview);
      } else if (res.unavailable) {
        fetchedKeyRef.current = fetchKey;
        setPreview(null);
      }
    });
    return () => {
      cancelled = true;
    };
  }, [
    fetchKey,
    fetchPreview,
    initialPreview,
    initialUnavailable,
    shouldLoad,
    source,
    target,
    visible,
  ]);

  const handleSwitchToBaseBranch = React.useCallback(async () => {
    if (!target || switchingBase) return;
    setSwitchingBase(true);
    try {
      await switchBackToBaseBranch({
        baseBranch: target,
        switchBranch,
        onBranchChanged,
      });
      setOpen(false);
    } catch (err) {
      const msg =
        err instanceof Error && err.message
          ? err.message
          : "Не удалось переключить ветку";
      toast.error(msg);
    } finally {
      setSwitchingBase(false);
    }
  }, [onBranchChanged, switchBranch, switchingBase, target]);

  return {
    source,
    target,
    visible,
    open,
    setOpen,
    preview,
    setPreview,
    chipState: deriveBranchPRChipState(preview),
    switchingBase,
    handleSwitchToBaseBranch,
  };
}

export interface BranchPRMenuActionProps {
  source: string;
  target: string;
  preview?: PRPreviewResponse | null;
  chipState?: BranchPRChipState;
  disabled?: boolean;
  onOpenDialog: () => void;
}

function resolveBranchPRMenuDisplay(
  target: string,
  preview: PRPreviewResponse | null | undefined,
  chipState: BranchPRChipState,
) {
  const rawStatus = (preview?.delivery?.status ?? chipState.status ?? null) as
    | string
    | null;
  const prNumber = extractPRNumberFromUrl(
    preview?.delivery?.create_pr_url || preview?.create_pr_url,
  );
  if (rawStatus === "merged") {
    return {
      statusAttr: "merged",
      label: prNumber ? `PR #${prNumber} влит` : "PR влит",
      pillStatus: "merged",
      pillLabel: "Влит",
      pillTone: "success" as const,
      aheadCount: chipState.aheadCount,
    };
  }
  if (rawStatus === "published") {
    return {
      statusAttr: "published",
      label: prNumber ? `PR #${prNumber} -> ${target}` : `PR -> ${target}`,
      pillStatus: "published",
      pillLabel: prNumber ? `PR #${prNumber}` : "PR открыт",
      pillTone: "info" as const,
      aheadCount: chipState.aheadCount,
    };
  }
  if (rawStatus === "closed") {
    return {
      statusAttr: "closed",
      label: prNumber ? `PR #${prNumber} закрыт` : `Отправить PR в ${target}`,
      pillStatus: "closed",
      pillLabel: "Закрыт",
      pillTone: "neutral" as const,
      aheadCount: chipState.aheadCount,
    };
  }
  return {
    statusAttr: rawStatus ?? "none",
    label: `Отправить PR в ${target}`,
    pillStatus: null,
    pillLabel: null,
    pillTone: null,
    aheadCount: chipState.aheadCount,
  };
}

export function BranchPRMenuAction({
  source,
  target,
  preview,
  chipState,
  disabled = false,
  onOpenDialog,
}: BranchPRMenuActionProps) {
  const resolvedChip = chipState ?? deriveBranchPRChipState(preview ?? null);
  const display = resolveBranchPRMenuDisplay(target, preview, resolvedChip);
  const iconClass =
    display.pillTone === "success"
      ? "text-success-fg"
      : display.pillTone === "info"
        ? "text-info-fg"
        : "text-muted-foreground";

  return (
    <button
      type="button"
      disabled={disabled}
      data-branch-pr-menu-action="true"
      data-branch-pr-status={display.statusAttr}
      aria-label={display.label}
      title={`PR: ${source} -> ${target}`}
      onClick={(e) => {
        e.stopPropagation();
        onOpenDialog();
      }}
      className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-[12px] font-medium text-foreground-secondary hover:bg-surface-hover hover:text-foreground disabled:opacity-45 transition-colors cursor-pointer"
    >
      <GitPullRequest className={cn("size-3.5 shrink-0", iconClass)} />
      <span className="flex-1 truncate text-foreground">{display.label}</span>
      {display.pillLabel && display.pillStatus ? (
        <span
          data-branch-pr-pill={display.pillStatus}
          className={cn(
            "shrink-0 rounded-md px-1.5 py-0.5 text-[10px] font-medium",
            display.pillTone === "success"
              ? "bg-success-bg/60 text-success-fg"
              : display.pillTone === "info"
                ? "bg-info-bg/60 text-info-fg"
                : "bg-surface-subtle text-muted-foreground",
          )}
        >
          {display.pillLabel}
        </span>
      ) : display.aheadCount > 0 ? (
        <span
          data-branch-pr-ahead={display.aheadCount}
          className="shrink-0 rounded-full border border-border-subtle bg-surface-subtle px-1.5 py-0 font-mono text-[10px] tabular-nums text-muted-foreground"
        >
          +{display.aheadCount}
        </span>
      ) : null}
    </button>
  );
}

export interface BranchPRDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  source: string;
  target: string;
  rev?: number;
  preview: PRPreviewResponse | null;
  initialUnavailable?: boolean;
  initialRemoteStatus?: PRRemoteStatusResponse | null;
  initialImportedComments?: PRImportedComment[] | null;
  initialSyncCheckedUnmerged?: boolean;
  onPreviewChange: (preview: PRPreviewResponse | null) => void;
  onSwitchToBaseBranch: () => void;
  switchingToBaseBranch: boolean;
}

export function BranchPRDialog({
  open,
  onOpenChange,
  source,
  target,
  rev,
  preview,
  initialUnavailable,
  initialRemoteStatus,
  initialImportedComments,
  initialSyncCheckedUnmerged,
  onPreviewChange,
  onSwitchToBaseBranch,
  switchingToBaseBranch,
}: BranchPRDialogProps) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="w-[min(94vw,640px)] p-0 overflow-hidden">
        <DialogHeader className="sr-only">
          <DialogTitle>
            PR: {source} -&gt; {target}
          </DialogTitle>
          <DialogDescription>
            Доставка ветки {source} в {target}
          </DialogDescription>
        </DialogHeader>
        {open && (
          <BranchPRDialogBody
            source={source}
            target={target}
            rev={rev}
            initialPreview={preview ?? undefined}
            initialUnavailable={initialUnavailable}
            initialRemoteStatus={initialRemoteStatus}
            initialImportedComments={initialImportedComments}
            initialSyncCheckedUnmerged={initialSyncCheckedUnmerged}
            onPreviewChange={onPreviewChange}
            onSwitchToBaseBranch={onSwitchToBaseBranch}
            switchingToBaseBranch={switchingToBaseBranch}
          />
        )}
      </DialogContent>
    </Dialog>
  );
}
