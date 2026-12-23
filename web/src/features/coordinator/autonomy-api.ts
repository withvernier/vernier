import { type QueryClient, useQuery, useQueryClient } from "@tanstack/react-query";
import * as React from "react";
import { toast } from "sonner";
import {
  getCoordinatorAutonomy,
  getGetCoordinatorAutonomyQueryKey,
  getGetCoordinatorCardsQueryKey,
  getGetCoordinatorChiefStatusQueryKey,
  getGetCoordinatorStatusQueryKey,
  postCoordinatorAutonomyOverride,
  postCoordinatorAutonomyUndo,
  postCoordinatorAutonomyVeto,
  putCoordinatorAutonomy,
} from "@/api/generated/desk";
import type {
  AutonomyAuditLog,
  AutonomyCalibrationStats,
  CoordinatorAutonomyOverrideRequest,
  CoordinatorAutonomyStatusResponse,
  CoordinatorAutonomyUpdateRequest,
} from "@/api/generated/model";
import { DeskApiError } from "@/api/mutator";
import { t } from "@/lib/i18n";
import {
  type AutonomyAxesState,
  type AutonomyPresetId,
  type AutoStage,
  autoStageRank,
  axesToControlLevel,
  controlLevelToAxes,
  getAutonomyAxesCopy,
  type HedwigPolicy,
  type LeaseDurationKey,
  type MaxAutoRisk,
  maxAutoRiskRank,
  type MergeTargetMode,
  normalizeAutoStage,
  normalizeHedwigPolicy,
  normalizeMaxAutoRisk,
  normalizeMergeTargetMode,
  parseLeaseTimestampMs,
} from "./autonomy-axes-copy";
import { subscribeSharedChiefSSE } from "./chief-sse";
import type { CoordinatorActionCardView, DiceStatusVariant } from "./types";

export type ControlLevel = "a0" | "a1" | "a2" | "a3" | "a4";
export type AutonomyMode = "strict" | "semi_auto" | "green_autopilot";

export function parseLimitInt(raw: string | number): number | null {
  if (typeof raw === "number") return Number.isInteger(raw) ? raw : null;
  const trimmed = raw.trim();
  if (!/^-?\d+$/.test(trimmed)) return null;
  const parsed = Number.parseInt(trimmed, 10);
  return Number.isSafeInteger(parsed) ? parsed : null;
}

export const CONTROL_LEVEL_ORDER: readonly ControlLevel[] = ["a0", "a1", "a2", "a3", "a4"];

export type {
  AutonomyAxesState,
  AutonomyCalibrationStats,
  AutonomyPresetId,
  AutoStage,
  CoordinatorAutonomyOverrideRequest,
  CoordinatorAutonomyUpdateRequest,
  HedwigPolicy,
  LeaseDurationKey,
  MaxAutoRisk,
  MergeTargetMode,
};
export { axesToControlLevel, controlLevelToAxes };

export type AutonomyAuditEntry = AutonomyAuditLog;

export type CoordinatorAutonomyStatus = Omit<
  CoordinatorAutonomyStatusResponse,
  | "control_level"
  | "autonomy_mode"
  | "auto_stage"
  | "max_auto_risk"
  | "merge_target_mode"
  | "hedwig_policy"
  | "lease_until"
  | "calibration"
  | "pending_merges"
  | "recent_merges"
  | "audit_log"
> & {
  control_level?: ControlLevel | string;
  autonomy_mode: AutonomyMode;
  auto_stage?: AutoStage | string;
  max_auto_risk?: MaxAutoRisk | string;
  merge_target_mode?: MergeTargetMode | string;
  hedwig_policy?: HedwigPolicy | string;
  lease_until?: string;
  calibration?: AutonomyCalibrationStats;
  pending_merges: AutonomyAuditEntry[];
  recent_merges: AutonomyAuditEntry[];
  audit_log: AutonomyAuditEntry[];
};

export interface ControlLevelMeta {
  level: ControlLevel;
  code: "A0" | "A1" | "A2" | "A3" | "A4";
  label: string;
  shortLabel: string;
  autoLine: string;
  humanLine: string;
  description: string;
  variant: DiceStatusVariant;
  dotClass: string;
}

export const CONTROL_LEVELS: Record<ControlLevel, ControlLevelMeta> = {
  a0: {
    level: "a0",
    code: "A0",
    get label() { return t("coordinator.controlLevelA0"); },
    get shortLabel() { return t("coordinator.controlLevelA0Short"); },
    get autoLine() { return t("coordinator.controlLevelA0Auto"); },
    get humanLine() { return t("coordinator.controlLevelA0Human"); },
    get description() { return `${this.autoLine} ${this.humanLine}`; },
    variant: "neutral",
    dotClass: "bg-muted-foreground",
  },
  a1: {
    level: "a1",
    code: "A1",
    get label() { return t("coordinator.controlLevelA1"); },
    get shortLabel() { return t("coordinator.controlLevelA1Short"); },
    get autoLine() { return t("coordinator.controlLevelA1Auto"); },
    get humanLine() { return t("coordinator.controlLevelA1Human"); },
    get description() { return `${this.autoLine} ${this.humanLine}`; },
    variant: "info",
    dotClass: "bg-l1-bar",
  },
  a2: {
    level: "a2",
    code: "A2",
    get label() { return t("coordinator.controlLevelA2"); },
    get shortLabel() { return t("coordinator.controlLevelA2Short"); },
    get autoLine() { return t("coordinator.controlLevelA2Auto"); },
    get humanLine() { return t("coordinator.controlLevelA2Human"); },
    get description() { return `${this.autoLine} ${this.humanLine}`; },
    variant: "info",
    dotClass: "bg-l2-bar",
  },
  a3: {
    level: "a3",
    code: "A3",
    get label() { return t("coordinator.controlLevelA3"); },
    get shortLabel() { return t("coordinator.controlLevelA3Short"); },
    get autoLine() { return t("coordinator.controlLevelA3Auto"); },
    get humanLine() { return t("coordinator.controlLevelA3Human"); },
    get description() { return `${this.autoLine} ${this.humanLine}`; },
    variant: "warning",
    dotClass: "bg-l3-bar",
  },
  a4: {
    level: "a4",
    code: "A4",
    get label() { return t("coordinator.controlLevelA4"); },
    get shortLabel() { return t("coordinator.controlLevelA4Short"); },
    get autoLine() { return t("coordinator.controlLevelA4Auto"); },
    get humanLine() { return t("coordinator.controlLevelA4Human"); },
    get description() { return `${this.autoLine} ${this.humanLine}`; },
    variant: "success",
    dotClass: "bg-l4-bar",
  },
};

/**
 * Normalizes canonical A0/A1/A2/A3/A4 and legacy autonomy_mode values.
 */
export function normalizeControlLevel(raw?: string | null): ControlLevel {
  const val = (raw || "").trim().toLowerCase();
  if (val === "a1") return "a1";
  if (val === "a2" || val === "semi_auto") return "a2";
  if (val === "a3") return "a3";
  if (val === "a4" || val === "green_autopilot") return "a4";
  return "a0";
}

export function controlLevelRank(level: ControlLevel): number {
  if (level === "a1") return 1;
  if (level === "a2") return 2;
  if (level === "a3") return 3;
  if (level === "a4") return 4;
  return 0;
}

export function controlLevelToLegacyMode(level: ControlLevel): AutonomyMode {
  if (level === "a2" || level === "a3") return "semi_auto";
  if (level === "a4") return "green_autopilot";
  return "strict";
}

export function normalizeAutonomyMode(raw?: string | null): AutonomyMode {
  const val = (raw || "").trim().toLowerCase();
  if (val === "semi_auto" || val === "a2" || val === "a3") return "semi_auto";
  if (val === "green_autopilot" || val === "a4") return "green_autopilot";
  return "strict";
}

export function resolveEffectiveAutonomyAxes(
  status?: Partial<CoordinatorAutonomyStatus> | null,
  nowMs: number = Date.now(),
): AutonomyAxesState {
  const baseLevel =
    status?.control_level && status.control_level.trim()
      ? normalizeControlLevel(status.control_level)
      : normalizeControlLevel(status?.autonomy_mode);
  const baseAxes = controlLevelToAxes(baseLevel);
  let autoStage: AutoStage = normalizeAutoStage(status?.auto_stage) ?? baseAxes.autoStage;
  let maxAutoRisk: MaxAutoRisk =
    normalizeMaxAutoRisk(status?.max_auto_risk) ?? baseAxes.maxAutoRisk;
  const mergeTargetMode: MergeTargetMode =
    normalizeMergeTargetMode(status?.merge_target_mode) ?? "main";
  const hedwigPolicy: HedwigPolicy =
    normalizeHedwigPolicy(status?.hedwig_policy) ?? "pause";
  const leaseUntil = status?.lease_until?.trim() || null;
  const leaseEndMs = parseLeaseTimestampMs(leaseUntil);
  let leaseExpired = false;

  if (leaseEndMs !== null && nowMs > leaseEndMs) {
    leaseExpired = true;
    if (autoStageRank(autoStage) > autoStageRank("review")) {
      autoStage = "review";
    }
    if (maxAutoRiskRank(maxAutoRisk) > maxAutoRiskRank("standard")) {
      maxAutoRisk = "standard";
    }
  }

  return {
    autoStage,
    maxAutoRisk,
    mergeTargetMode,
    hedwigPolicy,
    leaseUntil,
    leaseExpired,
  };
}

export function resolveEffectiveControlLevel(
  status?: Partial<CoordinatorAutonomyStatus> | null,
): ControlLevel {
  if (!status) return "a0";
  const rawStage = normalizeAutoStage(status.auto_stage);
  const rawRisk = normalizeMaxAutoRisk(status.max_auto_risk);
  if (rawStage || rawRisk) {
    const axes = resolveEffectiveAutonomyAxes(status);
    return axesToControlLevel(axes.autoStage, axes.maxAutoRisk);
  }
  if (status.control_level && status.control_level.trim()) {
    return normalizeControlLevel(status.control_level);
  }
  return normalizeControlLevel(status.autonomy_mode);
}

export function countRecentAutoGateDecisions(
  cards: CoordinatorActionCardView[],
  autonomy?: CoordinatorAutonomyStatus | null,
): number {
  const cardCount = cards.filter(
    (c) => c.kind === "gate_decision" && (c.status === "auto_executed" || c.status === "veto_pending"),
  ).length;
  if (cardCount > 0) return cardCount;
  if (!autonomy?.audit_log?.length) return 0;
  return autonomy.audit_log.filter(
    (e) =>
      e.actor_id === "coordinator:chief" &&
      !e.overridden_at &&
      e.status !== "overridden" &&
      e.status !== "vetoed" &&
      e.status !== "reverted" &&
      e.stage !== "config",
  ).length;
}

function normalizeCalibration(raw: unknown): AutonomyCalibrationStats | undefined {
  if (!raw || typeof raw !== "object") return undefined;
  const r = raw as Partial<AutonomyCalibrationStats>;
  return {
    delegated_count: typeof r.delegated_count === "number" ? r.delegated_count : 0,
    override_count: typeof r.override_count === "number" ? r.override_count : 0,
    override_rate: typeof r.override_rate === "number" ? r.override_rate : 0,
    a1_followed_count: typeof r.a1_followed_count === "number" ? r.a1_followed_count : 0,
    a1_total_count: typeof r.a1_total_count === "number" ? r.a1_total_count : 0,
    suggested_level: typeof r.suggested_level === "string" ? r.suggested_level : undefined,
    suggestion_reason: typeof r.suggestion_reason === "string" ? r.suggestion_reason : undefined,
  };
}

function normalizeAutonomyStatus(
  raw: CoordinatorAutonomyStatusResponse | Partial<CoordinatorAutonomyStatus> | null | undefined,
): CoordinatorAutonomyStatus | null {
  if (!raw || typeof raw !== "object") return null;
  const partial = raw as Partial<CoordinatorAutonomyStatus>;
  const axes = resolveEffectiveAutonomyAxes(partial);
  const controlLevel = resolveEffectiveControlLevel(partial);
  return {
    control_level: controlLevel,
    autonomy_mode: normalizeAutonomyMode(raw.autonomy_mode || controlLevelToLegacyMode(controlLevel)),
    auto_stage: axes.autoStage,
    max_auto_risk: axes.maxAutoRisk,
    merge_target_mode: axes.mergeTargetMode,
    hedwig_policy: axes.hedwigPolicy,
    lease_until: axes.leaseUntil ?? undefined,
    hedwig: raw.hedwig,
    audit_sample_pct: typeof raw.audit_sample_pct === "number" ? raw.audit_sample_pct : 10,
    merge_veto_seconds: typeof raw.merge_veto_seconds === "number" ? raw.merge_veto_seconds : 15,
    updated_at: raw.updated_at,
    calibration: normalizeCalibration(raw.calibration),
    pending_merges: Array.isArray(raw.pending_merges) ? raw.pending_merges : [],
    recent_merges: Array.isArray(raw.recent_merges) ? raw.recent_merges : [],
    audit_log: Array.isArray(raw.audit_log) ? raw.audit_log : [],
    rev: typeof raw.rev === "number" ? raw.rev : 0,
  };
}

export async function fetchCoordinatorAutonomy(): Promise<CoordinatorAutonomyStatus | null> {
  try {
    const raw = await getCoordinatorAutonomy();
    return normalizeAutonomyStatus(raw);
  } catch (err) {
    if (
      err instanceof DeskApiError &&
      (err.status === 404 || err.status === 405 || err.status === 501 || err.status === 503)
    ) {
      return null;
    }
    return null;
  }
}

export async function updateCoordinatorAutonomy(
  req: CoordinatorAutonomyUpdateRequest,
): Promise<CoordinatorAutonomyStatus> {
  const raw = await putCoordinatorAutonomy(req);
  return normalizeAutonomyStatus(raw)!;
}

export async function vetoCoordinatorAutoMerge(
  id: number,
  reason?: string,
): Promise<AutonomyAuditEntry> {
  return postCoordinatorAutonomyVeto(reason ? { id, reason } : { id });
}

export async function undoCoordinatorAutoMerge(
  id: number,
  reason?: string,
): Promise<AutonomyAuditEntry> {
  return postCoordinatorAutonomyUndo(reason ? { id, reason } : { id });
}

export async function overrideCoordinatorAutonomy(
  req: CoordinatorAutonomyOverrideRequest,
): Promise<AutonomyAuditEntry> {
  return postCoordinatorAutonomyOverride(req);
}

function invalidateAutonomyRelatedQueries(queryClient: QueryClient) {
  void queryClient.invalidateQueries({ queryKey: getGetCoordinatorAutonomyQueryKey() });
  void queryClient.invalidateQueries({ queryKey: getGetCoordinatorCardsQueryKey() });
  void queryClient.invalidateQueries({ queryKey: getGetCoordinatorChiefStatusQueryKey() });
  void queryClient.invalidateQueries({ queryKey: getGetCoordinatorStatusQueryKey() });
}

function autonomyUpdateSuccessMessage(req: CoordinatorAutonomyUpdateRequest): string | undefined {
  if (
    req.auto_stage || req.max_auto_risk || req.merge_target_mode ||
    req.hedwig_policy || req.lease_until || req.clear_lease
  ) {
    return getAutonomyAxesCopy().updatedToast;
  }
  if (req.control_level) {
    const level = normalizeControlLevel(req.control_level);
    return t("coordinator.controlLevelUpdated", { level: CONTROL_LEVELS[level].code });
  }
}

function useAutonomyMutations(
  enabled: boolean,
  queryClient: QueryClient,
  refreshAutonomy: () => Promise<CoordinatorAutonomyStatus | null>,
  setBusyAction: (v: string | null) => void,
) {
  const runMutation = React.useCallback(
    async <T>(action: {
      busyKey: string;
      mutate: () => Promise<T>;
      syncAutonomy: (result: T) => void | Promise<unknown>;
      successMessage: () => string | undefined;
      errorMessage: () => string;
    }): Promise<T | null> => {
      if (!enabled) return null;
      setBusyAction(action.busyKey);
      try {
        const result = await action.mutate();
        const refresh = action.syncAutonomy(result);
        if (refresh) await refresh;
        invalidateAutonomyRelatedQueries(queryClient);
        const message = action.successMessage();
        if (message !== undefined) toast.success(message);
        return result;
      } catch (err) {
        toast.error(err instanceof Error ? err.message : action.errorMessage());
        return null;
      } finally {
        setBusyAction(null);
      }
    },
    [enabled, queryClient, setBusyAction],
  );

  const updateAutonomy = React.useCallback(
    (req: CoordinatorAutonomyUpdateRequest) =>
      runMutation({
        busyKey: "autonomy",
        mutate: () => updateCoordinatorAutonomy(req),
        syncAutonomy: (next) => {
          queryClient.setQueryData(getGetCoordinatorAutonomyQueryKey(), next);
        },
        successMessage: () => autonomyUpdateSuccessMessage(req),
        errorMessage: () => t("coordinator.autonomyUpdateError"),
      }),
    [queryClient, runMutation],
  );

  const setControlLevel = React.useCallback(
    (level: ControlLevel) => updateAutonomy({ control_level: level }),
    [updateAutonomy],
  );

  const runEntryAction = React.useCallback(
    (
      busyKey: string,
      fn: () => Promise<AutonomyAuditEntry>,
      okMsg: string,
      errMsg: string,
    ) =>
      runMutation({
        busyKey,
        mutate: fn,
        syncAutonomy: refreshAutonomy,
        successMessage: () => okMsg,
        errorMessage: () => errMsg,
      }),
    [refreshAutonomy, runMutation],
  );

  const vetoMerge = React.useCallback(
    (id: number, reason?: string) =>
      runEntryAction(
        `veto:${id}`,
        () => vetoCoordinatorAutoMerge(id, reason),
        t("coordinator.vetoSuccess"),
        t("coordinator.vetoError"),
      ),
    [runEntryAction],
  );

  const undoMerge = React.useCallback(
    (id: number, reason?: string) =>
      runEntryAction(
        `undo:${id}`,
        () => undoCoordinatorAutoMerge(id, reason),
        t("coordinator.undoSuccess"),
        t("coordinator.undoError"),
      ),
    [runEntryAction],
  );

  const overrideDecision = React.useCallback(
    (req: CoordinatorAutonomyOverrideRequest) => {
      const key = req.card_id ? `override:card:${req.card_id}` : `override:${req.id ?? 0}`;
      return runEntryAction(
        key,
        () => overrideCoordinatorAutonomy(req),
        t("coordinator.overrideSuccess"),
        t("coordinator.overrideError"),
      );
    },
    [runEntryAction],
  );

  return { updateAutonomy, setControlLevel, vetoMerge, undoMerge, overrideDecision };
}

export function useCoordinatorAutonomy(enabled: boolean) {
  const queryClient = useQueryClient();
  const [busyAction, setBusyAction] = React.useState<string | null>(null);
  const query = useQuery<CoordinatorAutonomyStatus | null>({
    queryKey: getGetCoordinatorAutonomyQueryKey(),
    queryFn: fetchCoordinatorAutonomy,
    enabled,
    refetchInterval: (q) =>
      (q.state.data?.pending_merges.length ?? 0) > 0 ? 3000 : 12000,
    refetchOnWindowFocus: false,
  });

  const autonomy = enabled ? (query.data ?? null) : null;

  const refreshAutonomy = React.useCallback(async () => {
    if (!enabled) return null;
    const next = await fetchCoordinatorAutonomy();
    queryClient.setQueryData(getGetCoordinatorAutonomyQueryKey(), next);
    return next;
  }, [enabled, queryClient]);

  React.useEffect(() => {
    if (!enabled) return;
    return subscribeSharedChiefSSE((ev) => {
      if (ev.kind === "autonomy" || ev.kind === "coordinator_card") {
        void queryClient.invalidateQueries({
          queryKey: getGetCoordinatorAutonomyQueryKey(),
        });
      }
    });
  }, [enabled, queryClient]);

  const actions = useAutonomyMutations(enabled, queryClient, refreshAutonomy, setBusyAction);
  return { autonomy, busyAction, refreshAutonomy, ...actions };
}
