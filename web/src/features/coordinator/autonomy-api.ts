import { useQueryClient, type QueryClient } from "@tanstack/react-query";
import * as React from "react";
import { toast } from "sonner";
import {
  getGetCoordinatorAutonomyQueryKey,
  getGetCoordinatorCardsQueryKey,
  getGetCoordinatorChiefStatusQueryKey,
  getGetCoordinatorStatusQueryKey,
} from "@/api/generated/desk";
import deskFetch, { DeskApiError } from "@/api/mutator";
import { t } from "@/lib/i18n";
import { subscribeSharedChiefSSE } from "./chief-sse";
import type { CoordinatorActionCardView, DiceStatusVariant } from "./types";

export type ControlLevel = "a0" | "a1" | "a2" | "a4";
export type AutonomyMode = "strict" | "semi_auto" | "green_autopilot";

export const CONTROL_LEVEL_ORDER: readonly ControlLevel[] = ["a0", "a1", "a2", "a4"];
export const AUTONOMY_MODE_ORDER: AutonomyMode[] = ["strict", "semi_auto", "green_autopilot"];

export interface AutonomyCalibrationStats {
  delegated_count: number;
  override_count: number;
  override_rate: number;
  a1_followed_count: number;
  a1_total_count: number;
  suggested_level?: string;
  suggestion_reason?: string;
}

export interface AutonomyAuditEntry {
  id: number;
  task_id?: string | null;
  task_key: string;
  part_key: string;
  plan_version: number;
  request_id: number;
  stage: string;
  action: string;
  actor_id: string;
  autonomy_mode: AutonomyMode | string;
  risk_tier: string;
  audit_sampled: boolean;
  commit_sha: string;
  source_branch: string;
  target_branch: string;
  pre_merge_sha: string;
  merged_sha: string;
  reverted_sha: string;
  status: string;
  veto_until?: string | null;
  reason: string;
  created_at: string;
  updated_at: string;
  card_id?: number;
  followed_recommendation?: boolean | null;
  override_reason?: string;
  override_actor?: string;
  overridden_at?: string | null;
}

export interface CoordinatorAutonomyStatus {
  control_level?: ControlLevel | string;
  autonomy_mode: AutonomyMode;
  audit_sample_pct: number;
  merge_veto_seconds: number;
  updated_at?: string;
  calibration?: AutonomyCalibrationStats;
  pending_merges: AutonomyAuditEntry[];
  recent_merges: AutonomyAuditEntry[];
  audit_log: AutonomyAuditEntry[];
  rev: number;
}

export interface CoordinatorAutonomyUpdateRequest {
  control_level?: ControlLevel;
  autonomy_mode?: AutonomyMode;
  audit_sample_pct?: number;
  merge_veto_seconds?: number;
}

export interface CoordinatorAutonomyOverrideRequest {
  id?: number;
  card_id?: number;
  answer?: string;
  reason?: string;
}

export interface ControlLevelMeta {
  level: ControlLevel;
  code: "A0" | "A1" | "A2" | "A4";
  label: string;
  shortLabel: string;
  description: string;
  variant: DiceStatusVariant;
  dotClass: string;
}

export interface AutonomyModeMeta {
  mode: AutonomyMode;
  label: string;
  shortLabel: string;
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
    get description() { return t("coordinator.controlLevelA0Desc"); },
    variant: "neutral",
    dotClass: "bg-muted-foreground",
  },
  a1: {
    level: "a1",
    code: "A1",
    get label() { return t("coordinator.controlLevelA1"); },
    get shortLabel() { return t("coordinator.controlLevelA1Short"); },
    get description() { return t("coordinator.controlLevelA1Desc"); },
    variant: "info",
    dotClass: "bg-l1-bar",
  },
  a2: {
    level: "a2",
    code: "A2",
    get label() { return t("coordinator.controlLevelA2"); },
    get shortLabel() { return t("coordinator.controlLevelA2Short"); },
    get description() { return t("coordinator.controlLevelA2Desc"); },
    variant: "info",
    dotClass: "bg-l2-bar",
  },
  a4: {
    level: "a4",
    code: "A4",
    get label() { return t("coordinator.controlLevelA4"); },
    get shortLabel() { return t("coordinator.controlLevelA4Short"); },
    get description() { return t("coordinator.controlLevelA4Desc"); },
    variant: "success",
    dotClass: "bg-l4-bar",
  },
};

export const AUTONOMY_MODES: Record<AutonomyMode, AutonomyModeMeta> = {
  strict: {
    mode: "strict",
    get label() { return t("coordinator.autonomyStrict"); },
    get shortLabel() { return t("coordinator.autonomyStrict"); },
    get description() { return t("coordinator.autonomyStrictDesc"); },
    variant: "neutral",
    dotClass: "bg-muted-foreground",
  },
  semi_auto: {
    mode: "semi_auto",
    get label() { return t("coordinator.autonomySemiAuto"); },
    get shortLabel() { return t("coordinator.autonomySemiAutoShort"); },
    get description() { return t("coordinator.autonomySemiAutoDesc"); },
    variant: "info",
    dotClass: "bg-info-fg",
  },
  green_autopilot: {
    mode: "green_autopilot",
    get label() { return t("coordinator.autonomyGreen"); },
    get shortLabel() { return t("coordinator.autonomyGreenShort"); },
    get description() { return t("coordinator.autonomyGreenDesc"); },
    variant: "success",
    dotClass: "bg-success-fg",
  },
};

/**
 * Normalizes canonical A0/A1/A2/A4 and legacy autonomy_mode values.
 * A3 is intentionally rejected and falls back to A0 (operator-only invariant).
 */
export function normalizeControlLevel(raw?: string | null): ControlLevel {
  const val = (raw || "").trim().toLowerCase();
  if (val === "a1") return "a1";
  if (val === "a2" || val === "semi_auto") return "a2";
  if (val === "a4" || val === "green_autopilot") return "a4";
  return "a0";
}

export function controlLevelRank(level: ControlLevel): number {
  if (level === "a1") return 1;
  if (level === "a2") return 2;
  if (level === "a4") return 4;
  return 0;
}

export function controlLevelToLegacyMode(level: ControlLevel): AutonomyMode {
  if (level === "a2") return "semi_auto";
  if (level === "a4") return "green_autopilot";
  return "strict";
}

export function normalizeAutonomyMode(raw?: string | null): AutonomyMode {
  const val = (raw || "").trim().toLowerCase();
  if (val === "semi_auto" || val === "a2") return "semi_auto";
  if (val === "green_autopilot" || val === "a4") return "green_autopilot";
  return "strict";
}

export function resolveEffectiveControlLevel(
  status?: Partial<CoordinatorAutonomyStatus> | null,
): ControlLevel {
  if (!status) return "a0";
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
  raw: CoordinatorAutonomyStatus | null | undefined,
): CoordinatorAutonomyStatus | null {
  if (!raw || typeof raw !== "object") return null;
  const controlLevel = resolveEffectiveControlLevel(raw);
  return {
    control_level: controlLevel,
    autonomy_mode: normalizeAutonomyMode(raw.autonomy_mode || controlLevelToLegacyMode(controlLevel)),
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
    const raw = await deskFetch<CoordinatorAutonomyStatus>("/api/coordinator/autonomy");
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
  const raw = await deskFetch<CoordinatorAutonomyStatus>("/api/coordinator/autonomy", {
    method: "PUT",
    body: JSON.stringify(req),
  });
  return normalizeAutonomyStatus(raw)!;
}

export async function vetoCoordinatorAutoMerge(
  id: number,
  reason?: string,
): Promise<AutonomyAuditEntry> {
  return deskFetch<AutonomyAuditEntry>("/api/coordinator/autonomy/veto", {
    method: "POST",
    body: JSON.stringify(reason ? { id, reason } : { id }),
  });
}

export async function undoCoordinatorAutoMerge(
  id: number,
  reason?: string,
): Promise<AutonomyAuditEntry> {
  return deskFetch<AutonomyAuditEntry>("/api/coordinator/autonomy/undo", {
    method: "POST",
    body: JSON.stringify(reason ? { id, reason } : { id }),
  });
}

export async function overrideCoordinatorAutonomy(
  req: CoordinatorAutonomyOverrideRequest,
): Promise<AutonomyAuditEntry> {
  return deskFetch<AutonomyAuditEntry>("/api/coordinator/autonomy/override", {
    method: "POST",
    body: JSON.stringify(req),
  });
}

let cachedAutonomy: CoordinatorAutonomyStatus | null = null;
const autonomySubscribers = new Set<() => void>();

export function publishAutonomy(next: CoordinatorAutonomyStatus | null): void {
  cachedAutonomy = next;
  autonomySubscribers.forEach((fn) => fn());
}

function invalidateAutonomyRelatedQueries(queryClient: QueryClient | null) {
  if (!queryClient) return;
  void queryClient.invalidateQueries({ queryKey: getGetCoordinatorAutonomyQueryKey() });
  void queryClient.invalidateQueries({ queryKey: getGetCoordinatorCardsQueryKey() });
  void queryClient.invalidateQueries({ queryKey: getGetCoordinatorChiefStatusQueryKey() });
  void queryClient.invalidateQueries({ queryKey: getGetCoordinatorStatusQueryKey() });
}

function useOptionalQueryClient(): QueryClient | null {
  try {
    return useQueryClient();
  } catch {
    return null;
  }
}

function useAutonomyMutations(
  enabled: boolean,
  queryClient: QueryClient | null,
  refreshAutonomy: () => Promise<CoordinatorAutonomyStatus | null>,
  setBusyAction: (v: string | null) => void,
) {
  const updateAutonomy = React.useCallback(
    async (req: CoordinatorAutonomyUpdateRequest) => {
      if (!enabled) return null;
      setBusyAction("autonomy");
      try {
        const next = await updateCoordinatorAutonomy(req);
        publishAutonomy(next);
        invalidateAutonomyRelatedQueries(queryClient);
        if (req.control_level) {
          toast.success(
            t("coordinator.controlLevelUpdated", {
              level: CONTROL_LEVELS[req.control_level].code,
            }),
          );
        }
        return next;
      } catch (err) {
        toast.error(err instanceof Error ? err.message : t("coordinator.autonomyUpdateError"));
        return null;
      } finally {
        setBusyAction(null);
      }
    },
    [enabled, queryClient, setBusyAction],
  );

  const setControlLevel = React.useCallback(
    (level: ControlLevel) => updateAutonomy({ control_level: level }),
    [updateAutonomy],
  );

  const runEntryAction = React.useCallback(
    async (
      busyKey: string,
      fn: () => Promise<AutonomyAuditEntry>,
      okMsg: string,
      errMsg: string,
    ) => {
      if (!enabled) return null;
      setBusyAction(busyKey);
      try {
        const entry = await fn();
        await refreshAutonomy();
        invalidateAutonomyRelatedQueries(queryClient);
        toast.success(okMsg);
        return entry;
      } catch (err) {
        toast.error(err instanceof Error ? err.message : errMsg);
        return null;
      } finally {
        setBusyAction(null);
      }
    },
    [enabled, queryClient, refreshAutonomy, setBusyAction],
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
  const queryClient = useOptionalQueryClient();
  const autonomy = React.useSyncExternalStore(
    (cb) => {
      autonomySubscribers.add(cb);
      return () => {
        autonomySubscribers.delete(cb);
      };
    },
    () => (enabled ? cachedAutonomy : null),
    () => null,
  );
  const [busyAction, setBusyAction] = React.useState<string | null>(null);

  const refreshAutonomy = React.useCallback(async () => {
    if (!enabled) return null;
    const next = await fetchCoordinatorAutonomy();
    publishAutonomy(next);
    return next;
  }, [enabled]);

  React.useEffect(() => {
    if (!enabled) return;
    let cancelled = false;
    const load = async () => {
      const next = await fetchCoordinatorAutonomy();
      if (!cancelled) publishAutonomy(next);
    };
    void load();
    const unsubSSE = subscribeSharedChiefSSE((ev) => {
      if (ev.kind === "autonomy" || ev.kind === "coordinator_card") {
        void load();
      }
    });
    const pollMs = (cachedAutonomy?.pending_merges.length ?? 0) > 0 ? 3000 : 12000;
    const timer = setInterval(() => {
      void load();
    }, pollMs);
    return () => {
      cancelled = true;
      unsubSSE();
      clearInterval(timer);
    };
  }, [enabled, autonomy?.pending_merges.length]);

  const actions = useAutonomyMutations(enabled, queryClient, refreshAutonomy, setBusyAction);
  return { autonomy, busyAction, refreshAutonomy, ...actions };
}
