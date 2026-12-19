import * as React from "react";
import { AlertTriangle, Check, ChevronDown, GitBranch, Plus, RefreshCw } from "lucide-react";
import { toast } from "sonner";
import { getProjectBranch, postProjectBranch } from "@/api/generated/desk";
import type {
  ProjectBranchActiveRun,
  ProjectBranchGetResponse,
  ProjectBranchItem,
  ProjectBranchSwitchRequest,
  ProjectBranchSwitchResponse,
} from "@/api/generated/model";
import type { DataMode } from "@/api/use-desk-data";
import { Menu, MenuContent, MenuItem, MenuSeparator, MenuTrigger } from "@/components/ui/menu";
import { Tooltip } from "@/components/ui/tooltip";
import type { PRPreviewResponse } from "@/features/desk/sheets/pr-publish-panel";
import { cn } from "@/lib/cn";
import { t, useT } from "@/lib/i18n";
import { ScrollFade } from "@/lib/use-scroll-fade";
import { BranchPRDialog, BranchPRMenuAction, useBranchPRController } from "./branch-pr-dialog";

export type {
  ProjectBranchActiveRun,
  ProjectBranchGetResponse,
  ProjectBranchItem,
  ProjectBranchSwitchRequest,
  ProjectBranchSwitchResponse,
};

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
  initialBranchState?: ProjectBranchGetResponse | null;
  initialPRPreview?: PRPreviewResponse | null;
  fetchBranchState?: () => Promise<ProjectBranchGetResponse>;
  switchBranch?: (payload: ProjectBranchSwitchRequest) => Promise<ProjectBranchSwitchResponse>;
}

export function fetchProjectBranchState(): Promise<ProjectBranchGetResponse> {
  return getProjectBranch();
}

export function switchProjectBranch(payload: ProjectBranchSwitchRequest): Promise<ProjectBranchSwitchResponse> {
  return postProjectBranch({
    branch: payload.branch,
    create_from_base: Boolean(payload.create_from_base),
    sync_checkout: Boolean(payload.sync_checkout),
  });
}

export function buildCheckoutMismatchTooltip(checkoutBranch: string, activeBranch: string, checkoutDirty: boolean): string {
  return checkoutDirty
    ? t("branch.mismatchDirty", { checkoutBranch })
    : t("branch.mismatchClean", { checkoutBranch, activeBranch });
}

export function formatCheckoutSkipNotice(res: ProjectBranchSwitchResponse, fallbackCheckoutBranch?: string): string | null {
  const reason = res.checkout_skip_reason?.trim();
  if (!reason) return null;
  const dirBranch = res.checkout_branch?.trim() || fallbackCheckoutBranch?.trim();
  const activeBranch = res.active_branch;
  if (reason === "dirty_checkout") {
    return dirBranch
      ? t("branch.skipDirtyWithBranch", { activeBranch, dirBranch })
      : t("branch.skipDirtyNoBranch", { activeBranch });
  }
  if (reason === "branch_in_worktree") {
    return t("branch.skipWorktree", { activeBranch });
  }
  return dirBranch
    ? t("branch.skipGenericWithBranch", { activeBranch, dirBranch })
    : t("branch.skipGenericNoBranch", { activeBranch });
}

function resolveTaskCount(item: ProjectBranchItem): number {
  const count = item.task_count ?? 0;
  return Number.isFinite(count) && count > 0 ? count : 0;
}

function buildFallbackBranches(activeBranch: string, baseBranch: string): ProjectBranchItem[] {
  const list: ProjectBranchItem[] = [];
  const seen = new Set<string>();
  for (const name of [baseBranch, activeBranch]) {
    const trimmed = name.trim();
    if (!trimmed || seen.has(trimmed)) continue;
    seen.add(trimmed);
    list.push({
      name: trimmed,
      is_base: trimmed === baseBranch.trim(),
      is_active: trimmed === activeBranch.trim(),
      task_count: 0,
    });
  }
  return list;
}

function BranchMismatchMenuBanner({
  checkoutBranch, activeBranch, checkoutDirty, busy, onRetrySync,
}: {
  checkoutBranch: string;
  activeBranch: string;
  checkoutDirty: boolean;
  busy: boolean;
  onRetrySync: () => void;
}) {
  const tr = useT();
  const detail = buildCheckoutMismatchTooltip(checkoutBranch, activeBranch, checkoutDirty);
  return (
    <div
      data-branch-mismatch-panel="true"
      className="mx-1 mb-1 rounded-lg border border-warning-border/75 bg-warning-bg/45 px-2.5 py-2 space-y-1.5"
    >
      <div className="flex items-start gap-1.5 text-[11px] leading-4 text-warning-fg">
        <AlertTriangle className="mt-0.5 size-3 shrink-0" />
        <span>{detail}</span>
      </div>
      <button
        type="button"
        disabled={busy}
        data-branch-retry-sync="true"
        onClick={(e) => { e.stopPropagation(); onRetrySync(); }}
        className="inline-flex w-full items-center justify-center gap-1.5 rounded-md border border-warning-border/80 bg-surface/90 px-2 py-1 text-[11px] font-medium text-foreground transition-colors hover:bg-surface disabled:opacity-50 cursor-pointer"
      >
        <RefreshCw className={cn("size-3 shrink-0", busy && "animate-spin")} />
        <span className="truncate">{tr("branch.retrySync", { activeBranch })}</span>
      </button>
    </div>
  );
}

function ActiveRunsOtherBranchesNotice({ runs }: { runs: ProjectBranchActiveRun[] }) {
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
        {runs.slice(0, 4).map((run, idx) => {
          const workBranch = run.run_branch || "";
          return (
            <li
              key={`${run.task}-${run.target_branch}-${idx}`}
              className="flex items-center justify-between gap-2 text-[10.5px] text-foreground-secondary"
            >
              <span className="font-mono font-medium shrink-0">{run.task || tr("branch.runFallback")}</span>
              <span className="truncate font-mono text-muted-foreground">
                {run.target_branch}
                {workBranch && workBranch !== run.target_branch ? ` (${workBranch})` : ""}
              </span>
            </li>
          );
        })}
      </ul>
    </div>
  );
}

function CreateBranchInlineForm({
  baseBranch, busy, errorText, onSubmit, onCancel,
}: {
  baseBranch: string;
  busy: boolean;
  errorText: string | null;
  onSubmit: (branchName: string) => void;
  onCancel: () => void;
}) {
  const tr = useT();
  const [name, setName] = React.useState("");
  const inputRef = React.useRef<HTMLInputElement>(null);
  React.useEffect(() => { inputRef.current?.focus(); }, []);

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    e.stopPropagation();
    const trimmed = name.trim();
    if (trimmed && !busy) onSubmit(trimmed);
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
        {tr("branch.createFrom", { baseBranch })}
      </div>
      <input
        ref={inputRef}
        type="text"
        value={name}
        disabled={busy}
        onChange={(e) => setName(e.target.value)}
        placeholder="feat/new-branch"
        aria-label={tr("branch.newBranchAriaLabel")}
        className="h-7 w-full rounded-md border border-border bg-surface px-2 font-mono text-[11.5px] text-foreground outline-none focus:border-border-strong"
      />
      {errorText && <p className="text-[10.5px] text-danger-fg leading-snug">{errorText}</p>}
      <div className="flex items-center justify-end gap-1.5">
        <button
          type="button"
          disabled={busy}
          onClick={onCancel}
          className="h-6 rounded-md px-2 text-[11px] text-muted-foreground hover:bg-surface-hover/70 hover:text-foreground cursor-pointer"
        >
          {tr("common.cancel")}
        </button>
        <button
          type="submit"
          disabled={busy || !name.trim()}
          data-branch-create-submit="true"
          className="h-6 rounded-md border border-border-strong bg-surface px-2.5 text-[11px] font-medium text-foreground hover:bg-surface-hover disabled:opacity-45 cursor-pointer"
        >
          {tr("branch.create")}
        </button>
      </div>
    </form>
  );
}

export interface WorkspaceBranchMenuBodyProps {
  activeBranch: string;
  baseBranch: string;
  checkoutBranch: string;
  checkoutDirty: boolean;
  branches: ProjectBranchItem[];
  otherRuns: ProjectBranchActiveRun[];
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
  const {
    activeBranch, baseBranch, checkoutBranch, checkoutDirty, branches, otherRuns,
    loading, loadFailed, busy, createOpen, createError,
    onSelectBranch, onRetrySync, onOpenCreate, onCancelCreate, onCreateBranch,
    prVisible, prPreview, onOpenPRDialog,
  } = props;
  const hasMismatch = Boolean(checkoutBranch && activeBranch && checkoutBranch !== activeBranch);
  const canCreate = Boolean(baseBranch) && !loadFailed;
  const showPR = (prVisible ?? Boolean(onOpenPRDialog)) && Boolean(activeBranch && baseBranch && activeBranch !== baseBranch);

  return (
    <>
      {hasMismatch && (
        <BranchMismatchMenuBanner
          checkoutBranch={checkoutBranch}
          activeBranch={activeBranch}
          checkoutDirty={checkoutDirty}
          busy={busy}
          onRetrySync={onRetrySync}
        />
      )}

      {loading && branches.length === 0 ? (
        <div className="px-2.5 py-2 text-[11.5px] text-muted-foreground">{tr("branch.loading")}</div>
      ) : (
        <ScrollFade fadeSize={16} className="max-h-[240px] overflow-y-auto">
          {branches.map((item) => {
            const isActive = item.name === activeBranch || Boolean(item.is_active);
            const isBase = item.is_base || (Boolean(baseBranch) && item.name === baseBranch);
            const count = resolveTaskCount(item);
            return (
              <MenuItem
                key={item.name}
                disabled={busy}
                data-branch-option={item.name}
                onClick={() => onSelectBranch(item.name)}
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
          })}
        </ScrollFade>
      )}

      {loadFailed && (
        <div className="px-2.5 py-1.5 text-[10.5px] text-muted-foreground">
          {tr("branch.loadError")}
        </div>
      )}

      <ActiveRunsOtherBranchesNotice runs={otherRuns} />

      {showPR && (
        <>
          <MenuSeparator />
          <BranchPRMenuAction
            source={activeBranch}
            target={baseBranch}
            preview={prPreview ?? null}
            disabled={busy}
            onOpenDialog={() => onOpenPRDialog?.()}
          />
        </>
      )}

      {canCreate && (
        <>
          <MenuSeparator />
          {createOpen ? (
            <CreateBranchInlineForm
              baseBranch={baseBranch}
              busy={busy}
              errorText={createError}
              onSubmit={onCreateBranch}
              onCancel={onCancelCreate}
            />
          ) : (
            <button
              type="button"
              disabled={busy}
              data-branch-create-trigger="true"
              onClick={(e) => {
                e.stopPropagation();
                onOpenCreate();
              }}
              className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-[12px] font-medium text-foreground-secondary hover:bg-surface-hover hover:text-foreground transition-colors cursor-pointer"
            >
              <Plus className="size-3.5 shrink-0 text-muted-foreground" />
              <span className="truncate">{tr("branch.createBranchFromAction", { baseBranch })}</span>
            </button>
          )}
        </>
      )}
    </>
  );
}

function useWorkspaceBranchController(props: WorkspaceBranchControlProps) {
  const {
    dataMode, activeBranch, baseBranch = "", checkoutBranch = "", checkoutDirty = false,
    onBranchChanged, defaultOpen = false, initialBranchState = null,
    fetchBranchState = fetchProjectBranchState, switchBranch = switchProjectBranch,
  } = props;
  const [open, setOpen] = React.useState(defaultOpen);
  const [branchInfo, setBranchInfo] = React.useState<ProjectBranchGetResponse | null>(initialBranchState);
  const [loading, setLoading] = React.useState(false);
  const [loadFailed, setLoadFailed] = React.useState(false);
  const [busy, setBusy] = React.useState(false);
  const [createOpen, setCreateOpen] = React.useState(false);
  const [createError, setCreateError] = React.useState<string | null>(null);

  const effectiveActive = activeBranch.trim() || branchInfo?.active_branch?.trim() || "";
  const effectiveBase = baseBranch.trim() || branchInfo?.base_branch?.trim() || effectiveActive;
  const effectiveCheckout = checkoutBranch.trim() || branchInfo?.checkout_branch?.trim() || "";
  const effectiveDirty = checkoutBranch.trim()
    ? checkoutDirty
    : Boolean(branchInfo?.checkout_dirty ?? checkoutDirty);

  const loadBranches = React.useCallback(async () => {
    if (dataMode !== "live") return;
    setLoading(true);
    setLoadFailed(false);
    try { setBranchInfo(await fetchBranchState()); } catch { setLoadFailed(true); } finally { setLoading(false); }
  }, [dataMode, fetchBranchState]);

  const handleOpenChange = React.useCallback((nextOpen: boolean) => {
    setOpen(nextOpen);
    if (nextOpen) { setCreateOpen(false); setCreateError(null); void loadBranches(); }
  }, [loadBranches]);

  const runBranchSwitch = React.useCallback(async (req: ProjectBranchSwitchRequest) => {
    setBusy(true);
    setCreateError(null);
    try {
      const res = await switchBranch(req);
      const skipNotice = formatCheckoutSkipNotice(res, effectiveCheckout);
      if (skipNotice) toast.info(skipNotice);
      else if (res.created) toast.success(`Создана и выбрана ветка: ${res.active_branch}`);
      else toast.success(`Активная ветка: ${res.active_branch}`);
      setBranchInfo((prev) => ({
        base_branch: res.base_branch || prev?.base_branch || effectiveBase,
        active_branch: res.active_branch,
        checkout_branch: res.checkout_branch ?? prev?.checkout_branch,
        checkout_dirty: res.checkout_skip_reason === "dirty_checkout" ? true : res.checkout_synced ? false : prev?.checkout_dirty,
        branches: prev?.branches ?? [],
        active_runs_other_branches: prev?.active_runs_other_branches ?? [],
      }));
      setCreateOpen(false);
      setOpen(false);
      onBranchChanged?.();
    } catch (err) {
      const msg = err instanceof Error && err.message ? err.message : "Не удалось переключить ветку";
      if (req.create_from_base) setCreateError(msg);
      else toast.error(msg);
    } finally {
      setBusy(false);
    }
  }, [effectiveBase, effectiveCheckout, onBranchChanged, switchBranch]);

  return {
    open, branchInfo, loading, loadFailed, busy, createOpen, createError,
    effectiveActive, effectiveBase, effectiveCheckout, effectiveDirty,
    handleOpenChange, runBranchSwitch,
    openCreate: () => { setCreateError(null); setCreateOpen(true); },
    cancelCreate: () => { setCreateError(null); setCreateOpen(false); },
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
        <span className="max-w-[120px] truncate font-mono text-[11px] text-foreground/85">{branch}</span>
      </div>
    </Tooltip>
  );
}

export function WorkspaceBranchControl(props: WorkspaceBranchControlProps) {
  const ctrl = useWorkspaceBranchController(props);
  const prCtrl = useBranchPRController({
    liveReady: props.liveReady ?? props.dataMode === "live",
    activeBranch: ctrl.effectiveActive,
    baseBranch: ctrl.effectiveBase,
    rev: props.rev,
    active: ctrl.open,
    onBranchChanged: props.onBranchChanged,
    initialPreview: props.initialPRPreview,
    switchBranch: props.switchBranch,
  });
  if (!ctrl.effectiveActive) return null;
  if (props.dataMode !== "live") return <DemoBranchChip branch={ctrl.effectiveActive} />;

  const hasMismatch = Boolean(ctrl.effectiveCheckout && ctrl.effectiveCheckout !== ctrl.effectiveActive);
  const mismatchTooltip = hasMismatch
    ? buildCheckoutMismatchTooltip(ctrl.effectiveCheckout, ctrl.effectiveActive, ctrl.effectiveDirty)
    : "";
  const branches = ctrl.branchInfo?.branches?.length
    ? ctrl.branchInfo.branches
    : buildFallbackBranches(ctrl.effectiveActive, ctrl.effectiveBase);

  return (
    <>
      <Menu open={ctrl.open} onOpenChange={ctrl.handleOpenChange}>
        <MenuTrigger
          render={
            <button
              type="button"
              data-branch-control="live"
              aria-label={`Активная ветка: ${ctrl.effectiveActive}`}
              title={hasMismatch ? mismatchTooltip : ctrl.effectiveActive}
              className={cn(
                "inline-flex h-6 shrink-0 items-center gap-1.5 rounded-lg border px-2 text-left transition-all active:scale-[0.98] cursor-pointer",
                hasMismatch
                  ? "border-warning-border/80 bg-warning-bg/35 hover:bg-warning-bg/55"
                  : "border-border-subtle bg-surface-subtle/50 hover:border-border hover:bg-surface-hover/70",
              )}
            >
              <GitBranch className="size-3 shrink-0 text-muted-foreground" />
              <span className="max-w-[132px] truncate font-mono text-[11px] font-medium text-foreground/90">
                {ctrl.effectiveActive}
              </span>
              {hasMismatch && (
                <Tooltip content={mismatchTooltip}>
                  <span
                    data-branch-checkout-mismatch="true"
                    data-checkout-dirty={ctrl.effectiveDirty ? "true" : "false"}
                    title={mismatchTooltip}
                    aria-label={mismatchTooltip}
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
            activeBranch={ctrl.effectiveActive}
            baseBranch={ctrl.effectiveBase}
            checkoutBranch={ctrl.effectiveCheckout}
            checkoutDirty={ctrl.effectiveDirty}
            branches={branches}
            otherRuns={ctrl.branchInfo?.active_runs_other_branches ?? []}
            loading={ctrl.loading}
            loadFailed={ctrl.loadFailed}
            busy={ctrl.busy}
            createOpen={ctrl.createOpen}
            createError={ctrl.createError}
            onSelectBranch={(branch) => void ctrl.runBranchSwitch({ branch, create_from_base: false, sync_checkout: true })}
            onRetrySync={() => void ctrl.runBranchSwitch({ branch: ctrl.effectiveActive, create_from_base: false, sync_checkout: true })}
            onOpenCreate={ctrl.openCreate}
            onCancelCreate={ctrl.cancelCreate}
            onCreateBranch={(branch) => void ctrl.runBranchSwitch({ branch, create_from_base: true, sync_checkout: true })}
            prVisible={prCtrl.visible}
            prPreview={prCtrl.preview}
            onOpenPRDialog={() => { ctrl.handleOpenChange(false); prCtrl.setOpen(true); }}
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
