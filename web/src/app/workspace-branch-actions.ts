import { getProjectBranch, postProjectBranch } from "@/api/generated/desk";
import type {
  ProjectBranchActiveRun,
  ProjectBranchGetResponse,
  ProjectBranchItem,
  ProjectBranchSwitchRequest,
  ProjectBranchSwitchResponse,
} from "@/api/generated/model";
import { t } from "@/lib/i18n";

export type {
  ProjectBranchActiveRun,
  ProjectBranchGetResponse,
  ProjectBranchItem,
  ProjectBranchSwitchRequest,
  ProjectBranchSwitchResponse,
};

export interface EffectiveBranchState {
  activeBranch: string;
  baseBranch: string;
  checkoutBranch: string;
  checkoutDirty: boolean;
}

export interface BranchSwitchNotice {
  tone: "info" | "success";
  message: string;
}

export interface CheckoutMismatchInfo {
  hasMismatch: boolean;
  tooltip: string;
}

export type BranchSwitchOutcome =
  | {
      ok: true;
      notice: BranchSwitchNotice;
      response: ProjectBranchSwitchResponse;
    }
  | {
      ok: false;
      message: string;
    };

export function fetchProjectBranchState(): Promise<ProjectBranchGetResponse> {
  return getProjectBranch();
}

export function switchProjectBranch(
  payload: ProjectBranchSwitchRequest,
): Promise<ProjectBranchSwitchResponse> {
  return postProjectBranch({
    branch: payload.branch,
    create_from_base: Boolean(payload.create_from_base),
    sync_checkout: Boolean(payload.sync_checkout),
  });
}

export function buildCheckoutMismatchTooltip(
  checkoutBranch: string,
  activeBranch: string,
  checkoutDirty: boolean,
): string {
  return checkoutDirty
    ? t("branch.mismatchDirty", { checkoutBranch })
    : t("branch.mismatchClean", { checkoutBranch, activeBranch });
}

export function resolveCheckoutMismatch(
  state: EffectiveBranchState,
): CheckoutMismatchInfo {
  const hasMismatch = Boolean(
    state.checkoutBranch &&
      state.activeBranch &&
      state.checkoutBranch !== state.activeBranch,
  );
  return {
    hasMismatch,
    tooltip: hasMismatch
      ? buildCheckoutMismatchTooltip(
          state.checkoutBranch,
          state.activeBranch,
          state.checkoutDirty,
        )
      : "",
  };
}

export function formatCheckoutSkipNotice(
  res: ProjectBranchSwitchResponse,
  fallbackCheckoutBranch?: string,
): string | null {
  const reason = res.checkout_skip_reason?.trim();
  if (!reason) return null;
  const dirBranch =
    res.checkout_branch?.trim() || fallbackCheckoutBranch?.trim();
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

export function resolveBranchSwitchNotice(
  res: ProjectBranchSwitchResponse,
  fallbackCheckoutBranch?: string,
): BranchSwitchNotice {
  const skipNotice = formatCheckoutSkipNotice(res, fallbackCheckoutBranch);
  if (skipNotice) {
    return { tone: "info", message: skipNotice };
  }
  if (res.created) {
    return {
      tone: "success",
      message: `Создана и выбрана ветка: ${res.active_branch}`,
    };
  }
  return { tone: "success", message: `Активная ветка: ${res.active_branch}` };
}

export async function executeBranchSwitch(params: {
  request: ProjectBranchSwitchRequest;
  switchBranch: (
    payload: ProjectBranchSwitchRequest,
  ) => Promise<ProjectBranchSwitchResponse>;
  fallbackCheckoutBranch?: string;
}): Promise<BranchSwitchOutcome> {
  try {
    const response = await params.switchBranch(params.request);
    const notice = resolveBranchSwitchNotice(
      response,
      params.fallbackCheckoutBranch,
    );
    return { ok: true, notice, response };
  } catch (err) {
    const message =
      err instanceof Error && err.message
        ? err.message
        : "Не удалось переключить ветку";
    return { ok: false, message };
  }
}

export function resolveTaskCount(item: ProjectBranchItem): number {
  const count = item.task_count ?? 0;
  return Number.isFinite(count) && count > 0 ? count : 0;
}

export function resolveBranchOptionMeta(
  item: ProjectBranchItem,
  activeBranch: string,
  baseBranch: string,
): { isActive: boolean; isBase: boolean; count: number } {
  return {
    isActive: item.name === activeBranch || Boolean(item.is_active),
    isBase: item.is_base || (Boolean(baseBranch) && item.name === baseBranch),
    count: resolveTaskCount(item),
  };
}

export function resolveBranchMenuFlags(input: {
  activeBranch: string;
  baseBranch: string;
  checkoutBranch: string;
  loadFailed: boolean;
  prVisible?: boolean;
  hasPRHandler: boolean;
}): { hasMismatch: boolean; canCreate: boolean; showPR: boolean } {
  const hasMismatch = Boolean(
    input.checkoutBranch &&
      input.activeBranch &&
      input.checkoutBranch !== input.activeBranch,
  );
  const canCreate = Boolean(input.baseBranch) && !input.loadFailed;
  const showPR =
    (input.prVisible ?? input.hasPRHandler) &&
    Boolean(
      input.activeBranch &&
        input.baseBranch &&
        input.activeBranch !== input.baseBranch,
    );
  return { hasMismatch, canCreate, showPR };
}

export function formatActiveRunTarget(run: ProjectBranchActiveRun): string {
  const workBranch = run.run_branch || "";
  if (workBranch && workBranch !== run.target_branch) {
    return `${run.target_branch} (${workBranch})`;
  }
  return run.target_branch;
}

export function buildFallbackBranches(
  activeBranch: string,
  baseBranch: string,
): ProjectBranchItem[] {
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

export function resolveEffectiveBranches(
  branchInfo: ProjectBranchGetResponse | null,
  activeBranch: string,
  baseBranch: string,
): ProjectBranchItem[] {
  return branchInfo?.branches?.length
    ? branchInfo.branches
    : buildFallbackBranches(activeBranch, baseBranch);
}

export function resolveEffectiveBranchState(
  input: {
    activeBranch: string;
    baseBranch?: string;
    checkoutBranch?: string;
    checkoutDirty?: boolean;
  },
  branchInfo: ProjectBranchGetResponse | null,
): EffectiveBranchState {
  const activeBranch =
    input.activeBranch.trim() || branchInfo?.active_branch?.trim() || "";
  const baseBranch =
    input.baseBranch?.trim() || branchInfo?.base_branch?.trim() || activeBranch;
  const checkoutBranch =
    input.checkoutBranch?.trim() || branchInfo?.checkout_branch?.trim() || "";
  const checkoutDirty = input.checkoutBranch?.trim()
    ? Boolean(input.checkoutDirty)
    : Boolean(branchInfo?.checkout_dirty ?? input.checkoutDirty);
  return { activeBranch, baseBranch, checkoutBranch, checkoutDirty };
}

export function applyBranchSwitchResult(
  prev: ProjectBranchGetResponse | null,
  res: ProjectBranchSwitchResponse,
  effectiveBase: string,
): ProjectBranchGetResponse {
  return {
    base_branch: res.base_branch || prev?.base_branch || effectiveBase,
    active_branch: res.active_branch,
    checkout_branch: res.checkout_branch ?? prev?.checkout_branch,
    checkout_dirty:
      res.checkout_skip_reason === "dirty_checkout"
        ? true
        : res.checkout_synced
          ? false
          : prev?.checkout_dirty,
    branches: prev?.branches ?? [],
    active_runs_other_branches: prev?.active_runs_other_branches ?? [],
  };
}
