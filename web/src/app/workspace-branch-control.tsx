import {
  AlertTriangle,
  Check,
  ChevronDown,
  GitBranch,
  Plus,
  RefreshCw,
} from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import type { DataMode } from "@/api/use-desk-data";
import {
  Menu,
  MenuContent,
  MenuItem,
  MenuSeparator,
  MenuTrigger,
} from "@/components/ui/menu";
import { Tooltip } from "@/components/ui/tooltip";
import type { PRPreviewResponse } from "@/features/desk/sheets/pr-publish-panel";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import { ScrollFade } from "@/lib/use-scroll-fade";
import {
  BranchPRDialog,
  BranchPRMenuAction,
  useBranchPRController,
} from "./branch-pr-dialog";
import * as branchActions from "./workspace-branch-actions";

export {
  buildCheckoutMismatchTooltip,
  fetchProjectBranchState,
  formatCheckoutSkipNotice,
  type ProjectBranchActiveRun,
  type ProjectBranchGetResponse,
  type ProjectBranchItem,
  type ProjectBranchSwitchRequest,
  type ProjectBranchSwitchResponse,
  switchProjectBranch,
} from "./workspace-branch-actions";

export interface WorkspaceBranchControlProps {
  dataMode: DataMode;
  liveReady?: boolean;
  activeBranch: string;
  baseBranch?: string;
  checkoutBranch?: string;
  checkoutDirty?: boolean;
  rev?: number;
  onBranchChanged?: () => void;
  defaultOpen?: boolean;
  initialBranchState?: branchActions.ProjectBranchGetResponse | null;
  initialPRPreview?: PRPreviewResponse | null;
  fetchBranchState?: () => Promise<branchActions.ProjectBranchGetResponse>;
  switchBranch?: (
    payload: branchActions.ProjectBranchSwitchRequest,
  ) => Promise<branchActions.ProjectBranchSwitchResponse>;
}

function BranchMismatchMenuBanner(props: {
  detail: string;
  activeBranch: string;
  busy: boolean;
  onRetrySync: () => void;
}) {
  const tr = useT();
  return (
    <div
      data-branch-mismatch-panel="true"
      className="mx-1 mb-1 rounded-lg border border-warning-border/75 bg-warning-bg/45 px-2.5 py-2 space-y-1.5"
    >
      <div className="flex items-start gap-1.5 text-[11px] leading-4 text-warning-fg">
        <AlertTriangle className="mt-0.5 size-3 shrink-0" />
        <span>{props.detail}</span>
      </div>
      <button
        type="button"
        disabled={props.busy}
        data-branch-retry-sync="true"
        onClick={(e) => {
          e.stopPropagation();
          props.onRetrySync();
        }}
        className="inline-flex w-full items-center justify-center gap-1.5 rounded-md border border-warning-border/80 bg-surface/90 px-2 py-1 text-[11px] font-medium text-foreground transition-colors hover:bg-surface disabled:opacity-50 cursor-pointer"
      >
        <RefreshCw
          className={cn("size-3 shrink-0", props.busy && "animate-spin")}
        />
        <span className="truncate">
          {tr("branch.retrySync", { activeBranch: props.activeBranch })}
        </span>
      </button>
    </div>
  );
}

function ActiveRunsOtherBranchesNotice({
  runs,
}: {
  runs: branchActions.ProjectBranchActiveRun[];
}) {
  const tr = useT();
  if (runs.length === 0) return null;
  return (
    <div
      data-branch-other-runs="true"
      className="mx-1 mt-1 rounded-lg border border-border-subtle bg-surface-subtle/60 px-2.5 py-1.5 space-y-1"
    >
      <div className="text-[10.5px] font-medium text-muted-foreground">
        {tr("branch.otherRunsTitle")}
      </div>
      <ul className="space-y-0.5">
        {runs.slice(0, 4).map((run, idx) => (
          <li
            key={`${run.task}-${run.target_branch}-${idx}`}
            className="flex items-center justify-between gap-2 text-[10.5px] text-foreground-secondary"
          >
            <span className="font-mono font-medium shrink-0">
              {run.task || tr("branch.runFallback")}
            </span>
            <span className="truncate font-mono text-muted-foreground">
              {branchActions.formatActiveRunTarget(run)}
            </span>
          </li>
        ))}
      </ul>
    </div>
  );
}

function CreateBranchInlineForm(props: {
  baseBranch: string;
  busy: boolean;
  errorText: string | null;
  onSubmit: (branchName: string) => void;
  onCancel: () => void;
}) {
  const tr = useT();
  const [name, setName] = React.useState("");
  const inputRef = React.useRef<HTMLInputElement>(null);
  React.useEffect(() => {
    inputRef.current?.focus();
  }, []);

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    e.stopPropagation();
    const trimmed = name.trim();
    if (trimmed && !props.busy) props.onSubmit(trimmed);
  };

  return (
    <form
      data-branch-create-form="true"
      onSubmit={handleSubmit}
      onClick={(e) => e.stopPropagation()}
      onKeyDown={(e) => e.stopPropagation()}
      className="mx-1 mt-1 rounded-lg border border-border-subtle bg-surface-subtle/50 p-2 space-y-1.5"
    >
      <div className="text-[10.5px] text-muted-foreground">
        {tr("branch.createFrom", { baseBranch: props.baseBranch })}
      </div>
      <input
        ref={inputRef}
        type="text"
        value={name}
        disabled={props.busy}
        onChange={(e) => setName(e.target.value)}
        placeholder="feat/new-branch"
        aria-label={tr("branch.newBranchAriaLabel")}
        className="h-7 w-full rounded-md border border-border bg-surface px-2 font-mono text-[11.5px] text-foreground outline-none focus:border-border-strong"
      />
      {props.errorText && (
        <p className="text-[10.5px] text-danger-fg leading-snug">
          {props.errorText}
        </p>
      )}
      <div className="flex items-center justify-end gap-1.5">
        <button
          type="button"
          disabled={props.busy}
          onClick={props.onCancel}
          className="h-6 rounded-md px-2 text-[11px] text-muted-foreground hover:bg-surface-hover/70 hover:text-foreground cursor-pointer"
        >
          {tr("common.cancel")}
        </button>
        <button
          type="submit"
          disabled={props.busy || !name.trim()}
          data-branch-create-submit="true"
          className="h-6 rounded-md border border-border-strong bg-surface px-2.5 text-[11px] font-medium text-foreground hover:bg-surface-hover disabled:opacity-45 cursor-pointer"
        >
          {tr("branch.create")}
        </button>
      </div>
    </form>
  );
}

function BranchOptionRow(props: {
  item: branchActions.ProjectBranchItem;
  activeBranch: string;
  baseBranch: string;
  busy: boolean;
  onSelectBranch: (branch: string) => void;
}) {
  const tr = useT();
  const { item } = props;
  const { isActive, isBase, count } = branchActions.resolveBranchOptionMeta(
    item,
    props.activeBranch,
    props.baseBranch,
  );
  return (
    <MenuItem
      disabled={props.busy}
      data-branch-option={item.name}
      onClick={() => props.onSelectBranch(item.name)}
    >
      <span className="flex size-3.5 shrink-0 items-center justify-center">
        {isActive && <Check className="size-3.5 text-foreground" />}
      </span>
      <span title={item.name} className="flex-1 truncate font-mono text-[12px]">
        {item.name}
      </span>
      {isBase && (
        <span className="shrink-0 rounded-md border border-border-subtle bg-surface-subtle px-1.5 py-0 text-[10px] font-normal text-muted-foreground">
          {tr("branch.baseBadge")}
        </span>
      )}
      {count > 0 && (
        <span
          title={tr("branch.openTasksTitle", { count })}
          className="shrink-0 rounded-full border border-border-subtle bg-surface-subtle px-1.5 py-0 font-mono text-[10px] text-muted-foreground tabular-nums"
        >
          {count}
        </span>
      )}
    </MenuItem>
  );
}

export interface WorkspaceBranchMenuBodyProps {
  activeBranch: string;
  baseBranch: string;
  checkoutBranch: string;
  checkoutDirty: boolean;
  branches: branchActions.ProjectBranchItem[];
  otherRuns: branchActions.ProjectBranchActiveRun[];
  loading: boolean;
  loadFailed: boolean;
  busy: boolean;
  createOpen: boolean;
  createError: string | null;
  onSelectBranch: (branch: string) => void;
  onRetrySync: () => void;
  onOpenCreate: () => void;
  onCancelCreate: () => void;
  onCreateBranch: (branch: string) => void;
  prVisible?: boolean;
  prPreview?: PRPreviewResponse | null;
  onOpenPRDialog?: () => void;
}

export function WorkspaceBranchMenuBody(props: WorkspaceBranchMenuBodyProps) {
  const tr = useT();
  const { hasMismatch, canCreate, showPR } =
    branchActions.resolveBranchMenuFlags({
      activeBranch: props.activeBranch,
      baseBranch: props.baseBranch,
      checkoutBranch: props.checkoutBranch,
      loadFailed: props.loadFailed,
      prVisible: props.prVisible,
      hasPRHandler: Boolean(props.onOpenPRDialog),
    });

  return (
    <>
      {hasMismatch && (
        <BranchMismatchMenuBanner
          detail={branchActions.buildCheckoutMismatchTooltip(
            props.checkoutBranch,
            props.activeBranch,
            props.checkoutDirty,
          )}
          activeBranch={props.activeBranch}
          busy={props.busy}
          onRetrySync={props.onRetrySync}
        />
      )}

      {props.loading && props.branches.length === 0 ? (
        <div className="px-2.5 py-2 text-[11.5px] text-muted-foreground">
          {tr("branch.loading")}
        </div>
      ) : (
        <ScrollFade fadeSize={16} className="max-h-[240px] overflow-y-auto">
          {props.branches.map((item) => (
            <BranchOptionRow
              key={item.name}
              item={item}
              activeBranch={props.activeBranch}
              baseBranch={props.baseBranch}
              busy={props.busy}
              onSelectBranch={props.onSelectBranch}
            />
          ))}
        </ScrollFade>
      )}

      {props.loadFailed && (
        <div className="px-2.5 py-1.5 text-[10.5px] text-muted-foreground">
          {tr("branch.loadError")}
        </div>
      )}

      <ActiveRunsOtherBranchesNotice runs={props.otherRuns} />

      {showPR && (
        <>
          <MenuSeparator />
          <BranchPRMenuAction
            source={props.activeBranch}
            target={props.baseBranch}
            preview={props.prPreview ?? null}
            disabled={props.busy}
            onOpenDialog={() => props.onOpenPRDialog?.()}
          />
        </>
      )}

      {canCreate && (
        <>
          <MenuSeparator />
          {props.createOpen ? (
            <CreateBranchInlineForm
              baseBranch={props.baseBranch}
              busy={props.busy}
              errorText={props.createError}
              onSubmit={props.onCreateBranch}
              onCancel={props.onCancelCreate}
            />
          ) : (
            <button
              type="button"
              disabled={props.busy}
              data-branch-create-trigger="true"
              onClick={(e) => {
                e.stopPropagation();
                props.onOpenCreate();
              }}
              className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-[12px] font-medium text-foreground-secondary hover:bg-surface-hover hover:text-foreground transition-colors cursor-pointer"
            >
              <Plus className="size-3.5 shrink-0 text-muted-foreground" />
              <span className="truncate">
                {tr("branch.createBranchFromAction", {
                  baseBranch: props.baseBranch,
                })}
              </span>
            </button>
          )}
        </>
      )}
    </>
  );
}

function useWorkspaceBranchController(props: WorkspaceBranchControlProps) {
  const fetchBranchState =
    props.fetchBranchState ?? branchActions.fetchProjectBranchState;
  const switchBranch = props.switchBranch ?? branchActions.switchProjectBranch;
  const [open, setOpen] = React.useState(props.defaultOpen ?? false);
  const [branchInfo, setBranchInfo] =
    React.useState<branchActions.ProjectBranchGetResponse | null>(
      props.initialBranchState ?? null,
    );
  const [loading, setLoading] = React.useState(false);
  const [loadFailed, setLoadFailed] = React.useState(false);
  const [busy, setBusy] = React.useState(false);
  const [createOpen, setCreateOpen] = React.useState(false);
  const [createError, setCreateError] = React.useState<string | null>(null);

  const effective = branchActions.resolveEffectiveBranchState(
    props,
    branchInfo,
  );
  const setCreateMode = React.useCallback((nextOpen: boolean) => {
    setCreateError(null);
    setCreateOpen(nextOpen);
  }, []);

  const loadBranches = React.useCallback(async () => {
    if (props.dataMode !== "live") return;
    setLoading(true);
    setLoadFailed(false);
    try {
      setBranchInfo(await fetchBranchState());
    } catch {
      setLoadFailed(true);
    } finally {
      setLoading(false);
    }
  }, [props.dataMode, fetchBranchState]);

  const handleOpenChange = React.useCallback(
    (nextOpen: boolean) => {
      setOpen(nextOpen);
      if (nextOpen) {
        setCreateMode(false);
        void loadBranches();
      }
    },
    [loadBranches, setCreateMode],
  );

  const switchTo = React.useCallback(
    async (branch: string, createFromBase = false) => {
      setBusy(true);
      setCreateError(null);
      const outcome = await branchActions.executeBranchSwitch({
        request: {
          branch,
          create_from_base: createFromBase,
          sync_checkout: true,
        },
        switchBranch,
        fallbackCheckoutBranch: effective.checkoutBranch,
      });
      if (outcome.ok) {
        if (outcome.notice.tone === "info") toast.info(outcome.notice.message);
        else toast.success(outcome.notice.message);
        setBranchInfo((prev) =>
          branchActions.applyBranchSwitchResult(
            prev,
            outcome.response,
            effective.baseBranch,
          ),
        );
        setCreateOpen(false);
        setOpen(false);
        props.onBranchChanged?.();
      } else if (createFromBase) {
        setCreateError(outcome.message);
      } else {
        toast.error(outcome.message);
      }
      setBusy(false);
    },
    [
      effective.baseBranch,
      effective.checkoutBranch,
      props.onBranchChanged,
      switchBranch,
    ],
  );

  return {
    open,
    branchInfo,
    loading,
    loadFailed,
    busy,
    createOpen,
    createError,
    effective,
    handleOpenChange,
    switchTo,
    setCreateMode,
  };
}

function DemoBranchChip({ branch }: { branch: string }) {
  return (
    <Tooltip content={`Ветка: ${branch}`}>
      <div
        data-branch-control="demo"
        title={branch}
        className="inline-flex h-6 shrink-0 items-center gap-1 rounded-lg border border-border-subtle bg-surface-subtle/50 px-2 text-muted-foreground select-none"
      >
        <GitBranch className="size-3 shrink-0" />
        <span className="max-w-[120px] truncate font-mono text-[11px] text-foreground/85">
          {branch}
        </span>
      </div>
    </Tooltip>
  );
}

export function WorkspaceBranchControl(props: WorkspaceBranchControlProps) {
  const ctrl = useWorkspaceBranchController(props);
  const { activeBranch, baseBranch, checkoutBranch, checkoutDirty } =
    ctrl.effective;
  const prCtrl = useBranchPRController({
    liveReady: props.liveReady ?? props.dataMode === "live",
    activeBranch,
    baseBranch,
    rev: props.rev,
    active: ctrl.open,
    onBranchChanged: props.onBranchChanged,
    initialPreview: props.initialPRPreview,
    switchBranch: props.switchBranch,
  });
  if (!activeBranch) return null;
  if (props.dataMode !== "live")
    return <DemoBranchChip branch={activeBranch} />;

  const mismatch = branchActions.resolveCheckoutMismatch(ctrl.effective);
  const branches = branchActions.resolveEffectiveBranches(
    ctrl.branchInfo,
    activeBranch,
    baseBranch,
  );

  return (
    <>
      <Menu open={ctrl.open} onOpenChange={ctrl.handleOpenChange}>
        <MenuTrigger
          render={
            <button
              type="button"
              data-branch-control="live"
              aria-label={`Активная ветка: ${activeBranch}`}
              title={mismatch.hasMismatch ? mismatch.tooltip : activeBranch}
              className={cn(
                "inline-flex h-6 shrink-0 items-center gap-1.5 rounded-lg border px-2 text-left transition-all active:scale-[0.98] cursor-pointer",
                mismatch.hasMismatch
                  ? "border-warning-border/80 bg-warning-bg/35 hover:bg-warning-bg/55"
                  : "border-border-subtle bg-surface-subtle/50 hover:border-border hover:bg-surface-hover/70",
              )}
            >
              <GitBranch className="size-3 shrink-0 text-muted-foreground" />
              <span className="max-w-[132px] truncate font-mono text-[11px] font-medium text-foreground/90">
                {activeBranch}
              </span>
              {mismatch.hasMismatch && (
                <Tooltip content={mismatch.tooltip}>
                  <span
                    data-branch-checkout-mismatch="true"
                    data-checkout-dirty={checkoutDirty ? "true" : "false"}
                    title={mismatch.tooltip}
                    aria-label={mismatch.tooltip}
                    className="inline-flex items-center text-warning-fg shrink-0"
                  >
                    <AlertTriangle className="size-3 shrink-0" />
                  </span>
                </Tooltip>
              )}
              <ChevronDown className="size-3 shrink-0 text-muted-foreground" />
            </button>
          }
        />
        <MenuContent align="start" className="min-w-[260px] max-w-[320px]">
          <WorkspaceBranchMenuBody
            activeBranch={activeBranch}
            baseBranch={baseBranch}
            checkoutBranch={checkoutBranch}
            checkoutDirty={checkoutDirty}
            branches={branches}
            otherRuns={ctrl.branchInfo?.active_runs_other_branches ?? []}
            loading={ctrl.loading}
            loadFailed={ctrl.loadFailed}
            busy={ctrl.busy}
            createOpen={ctrl.createOpen}
            createError={ctrl.createError}
            onSelectBranch={(branch) => void ctrl.switchTo(branch)}
            onRetrySync={() => void ctrl.switchTo(activeBranch)}
            onOpenCreate={() => ctrl.setCreateMode(true)}
            onCancelCreate={() => ctrl.setCreateMode(false)}
            onCreateBranch={(branch) => void ctrl.switchTo(branch, true)}
            prVisible={prCtrl.visible}
            prPreview={prCtrl.preview}
            onOpenPRDialog={() => {
              ctrl.handleOpenChange(false);
              prCtrl.setOpen(true);
            }}
          />
        </MenuContent>
      </Menu>
      {prCtrl.visible && (
        <BranchPRDialog
          open={prCtrl.open}
          onOpenChange={prCtrl.setOpen}
          source={prCtrl.source}
          target={prCtrl.target}
          rev={props.rev}
          preview={prCtrl.preview}
          onPreviewChange={prCtrl.setPreview}
          onSwitchToBaseBranch={() => void prCtrl.handleSwitchToBaseBranch()}
          switchingToBaseBranch={prCtrl.switchingBase}
        />
      )}
    </>
  );
}
