import * as React from "react";
import {
  AlertTriangle, Check, ChevronDown, Cpu, ExternalLink, MessageSquare, OctagonX, RefreshCw, Settings2, ShieldCheck,
} from "lucide-react";
import { toast } from "sonner";
import deskFetch, { DeskApiError } from "@/api/mutator";
import { Status } from "@/components/dice/status";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Kbd } from "@/components/ui/kbd";
import { Menu, MenuContent, MenuItem, MenuSeparator, MenuTrigger } from "@/components/ui/menu";
import { Tooltip } from "@/components/ui/tooltip";
import { cn } from "@/lib/cn";
import { t, useT } from "@/lib/i18n";
import {
  COORDINATOR_MODES, getCoordinatorLiveMode, getCoordinatorModeMeta, normalizeCoordinatorMode,
  requestOpenAgentChat, requestOpenCoordinatorOverlay, setPendingCoordinatorWorkspaceTab, subscribeCoordinatorLiveMode,
  type CoordinatorMode, type CoordinatorOpenTab, type CoordinatorStatusResponse, type DiceStatusVariant, type ModeRequest,
} from "./types";
import { useCoordinator } from "./use-coordinator";
import { useChiefCoordinator } from "./use-chief-coordinator";

export type AutonomyMode = "strict" | "semi_auto" | "green_autopilot";

export interface AutonomyAuditEntry {
  id: number; task_id?: string | null; task_key: string; part_key: string; plan_version: number;
  request_id: number; stage: string; action: string; actor_id: string; autonomy_mode: AutonomyMode;
  risk_tier: string; audit_sampled: boolean; commit_sha: string; source_branch: string; target_branch: string;
  pre_merge_sha: string; merged_sha: string; reverted_sha: string; status: string;
  veto_until?: string | null; reason: string; created_at: string; updated_at: string;
}

export interface CoordinatorAutonomyStatus {
  autonomy_mode: AutonomyMode; audit_sample_pct: number; merge_veto_seconds: number; updated_at?: string;
  pending_merges: AutonomyAuditEntry[]; recent_merges: AutonomyAuditEntry[]; audit_log: AutonomyAuditEntry[]; rev: number;
}

export interface CoordinatorAutonomyUpdateRequest {
  autonomy_mode?: AutonomyMode; audit_sample_pct?: number; merge_veto_seconds?: number;
}

export interface AutonomyModeMeta {
  mode: AutonomyMode; label: string; shortLabel: string; description: string;
  variant: DiceStatusVariant; dotClass: string;
}

export const AUTONOMY_MODE_ORDER: AutonomyMode[] = ["strict", "semi_auto", "green_autopilot"];

export const AUTONOMY_MODES: Record<AutonomyMode, AutonomyModeMeta> = {
  strict: {
    mode: "strict",
    get label() { return t("coordinator.autonomyStrict"); },
    get shortLabel() { return t("coordinator.autonomyStrict"); },
    get description() { return t("coordinator.autonomyStrictDesc"); },
    variant: "neutral", dotClass: "bg-muted-foreground",
  },
  semi_auto: {
    mode: "semi_auto",
    get label() { return t("coordinator.autonomySemiAuto"); },
    get shortLabel() { return t("coordinator.autonomySemiAutoShort"); },
    get description() { return t("coordinator.autonomySemiAutoDesc"); },
    variant: "info", dotClass: "bg-info-fg",
  },
  green_autopilot: {
    mode: "green_autopilot",
    get label() { return t("coordinator.autonomyGreen"); },
    get shortLabel() { return t("coordinator.autonomyGreenShort"); },
    get description() { return t("coordinator.autonomyGreenDesc"); },
    variant: "success", dotClass: "bg-success-fg",
  },
};

export function normalizeAutonomyMode(raw?: string | null): AutonomyMode {
  const val = (raw || "").trim().toLowerCase();
  if (val === "semi_auto" || val === "green_autopilot") return val;
  return "strict";
}

function normalizeAutonomyStatus(raw: CoordinatorAutonomyStatus | null | undefined): CoordinatorAutonomyStatus | null {
  if (!raw || typeof raw !== "object") return null;
  return {
    autonomy_mode: normalizeAutonomyMode(raw.autonomy_mode),
    audit_sample_pct: typeof raw.audit_sample_pct === "number" ? raw.audit_sample_pct : 10,
    merge_veto_seconds: typeof raw.merge_veto_seconds === "number" ? raw.merge_veto_seconds : 15,
    updated_at: raw.updated_at,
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
    if (err instanceof DeskApiError && (err.status === 404 || err.status === 405 || err.status === 501 || err.status === 503)) {
      return null;
    }
    return null;
  }
}

export async function updateCoordinatorAutonomy(req: CoordinatorAutonomyUpdateRequest): Promise<CoordinatorAutonomyStatus> {
  const raw = await deskFetch<CoordinatorAutonomyStatus>("/api/coordinator/autonomy", {
    method: "PUT",
    body: JSON.stringify(req),
  });
  return normalizeAutonomyStatus(raw)!;
}

export async function vetoCoordinatorAutoMerge(id: number, reason?: string): Promise<AutonomyAuditEntry> {
  return deskFetch<AutonomyAuditEntry>("/api/coordinator/autonomy/veto", {
    method: "POST",
    body: JSON.stringify(reason ? { id, reason } : { id }),
  });
}

export async function undoCoordinatorAutoMerge(id: number, reason?: string): Promise<AutonomyAuditEntry> {
  return deskFetch<AutonomyAuditEntry>("/api/coordinator/autonomy/undo", {
    method: "POST",
    body: JSON.stringify(reason ? { id, reason } : { id }),
  });
}

let cachedAutonomy: CoordinatorAutonomyStatus | null = null;
const autonomySubscribers = new Set<() => void>();
function publishAutonomy(next: CoordinatorAutonomyStatus | null) {
  cachedAutonomy = next;
  autonomySubscribers.forEach((fn) => fn());
}

export function useCoordinatorAutonomy(enabled: boolean) {
  const autonomy = React.useSyncExternalStore(
    (cb) => { autonomySubscribers.add(cb); return () => { autonomySubscribers.delete(cb); }; },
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
    const pollMs = (cachedAutonomy?.pending_merges.length ?? 0) > 0 ? 3000 : 12000;
    const timer = setInterval(() => { void load(); }, pollMs);
    return () => { cancelled = true; clearInterval(timer); };
  }, [enabled, autonomy?.pending_merges.length]);

  const updateAutonomy = React.useCallback(async (req: CoordinatorAutonomyUpdateRequest) => {
    if (!enabled) return null;
    setBusyAction("autonomy");
    try {
      const next = await updateCoordinatorAutonomy(req);
      publishAutonomy(next);
      return next;
    } catch (err) {
      toast.error(err instanceof Error ? err.message : t("coordinator.autonomyUpdateError"));
      return null;
    } finally { setBusyAction(null); }
  }, [enabled]);

  const vetoMerge = React.useCallback(async (id: number, reason?: string) => {
    if (!enabled) return null;
    setBusyAction(`veto:${id}`);
    try {
      const entry = await vetoCoordinatorAutoMerge(id, reason);
      await refreshAutonomy();
      toast.success(t("coordinator.vetoSuccess"));
      return entry;
    } catch (err) {
      toast.error(err instanceof Error ? err.message : t("coordinator.vetoError"));
      return null;
    } finally { setBusyAction(null); }
  }, [enabled, refreshAutonomy]);

  const undoMerge = React.useCallback(async (id: number, reason?: string) => {
    if (!enabled) return null;
    setBusyAction(`undo:${id}`);
    try {
      const entry = await undoCoordinatorAutoMerge(id, reason);
      await refreshAutonomy();
      toast.success(t("coordinator.undoSuccess"));
      return entry;
    } catch (err) {
      toast.error(err instanceof Error ? err.message : t("coordinator.undoError"));
      return null;
    } finally { setBusyAction(null); }
  }, [enabled, refreshAutonomy]);

  return { autonomy, busyAction, refreshAutonomy, updateAutonomy, vetoMerge, undoMerge };
}

const SWITCHABLE_MODES: CoordinatorMode[] = ["suggest", "armed", "paused"];

function isWaveBudgetLimitReached(
  status: CoordinatorStatusResponse | null,
  currentMode: ReturnType<typeof normalizeCoordinatorMode>,
): boolean {
  return (
    currentMode === "armed" &&
    Boolean(status) &&
    !status!.paused_by_breaker &&
    status!.wave_budget > 0 &&
    status!.wave_used >= status!.wave_budget
  );
}

function formatWaveMenuSummary(status: CoordinatorStatusResponse | null): string {
  if (!status) return t("coordinator.waveSummaryOff");
  return status.wave_budget === 0
    ? t("coordinator.waveSummaryUnlimited", { used: status.wave_used, parallel: status.max_parallel })
    : t("coordinator.waveSummaryLimited", { used: status.wave_used, budget: status.wave_budget, parallel: status.max_parallel });
}

export interface CoordinatorHeaderPillViewProps {
  status: CoordinatorStatusResponse | null;
  enabled: boolean;
  isError?: boolean;
  active?: boolean;
  unreadChiefCount?: number;
  autonomy?: CoordinatorAutonomyStatus | null;
  busyAction: string | null;
  onSelectMode: (req: ModeRequest) => void | Promise<unknown>;
  onRefreshPlan: () => void | Promise<unknown>;
  onStopAll: () => void | Promise<unknown>;
  onToggleOverlay?: () => void;
  onOpenCoordinator: (tab?: CoordinatorOpenTab) => void;
  onOpenChat?: () => void;
}

function HeaderCountBadge({
  hasError, isBreakerPaused, stalledCount, unreadChiefCount, readyCount, activeCount,
}: {
  hasError: boolean; isBreakerPaused: boolean; stalledCount: number;
  unreadChiefCount: number; readyCount: number; activeCount: number;
}) {
  const spec = hasError
    ? { variant: "danger" as const, kind: "error", text: "!" }
    : isBreakerPaused
      ? { variant: "warning" as const, kind: "breaker", text: "!" }
      : stalledCount > 0
        ? { variant: "warning" as const, kind: "stalled", text: `!${stalledCount}` }
        : unreadChiefCount > 0
          ? { variant: "info" as const, kind: "unread-chief", text: String(unreadChiefCount) }
          : readyCount > 0
            ? { variant: "info" as const, kind: "suggested", text: String(readyCount) }
            : activeCount > 0
              ? { variant: "success" as const, kind: "active", text: String(activeCount) }
              : null;
  if (!spec) return null;
  return (
    <Badge variant={spec.variant} mono data-coordinator-badge={spec.kind} className="h-4 px-1 py-0 text-[10px] leading-none">
      {spec.text}
    </Badge>
  );
}

function CoordinatorMenuItems({
  status, enabled, isError = false, autonomy, busyAction, currentMode, onSelectMode, onRefreshPlan, onStopAll, onOpenCoordinator, onOpenChat,
}: CoordinatorHeaderPillViewProps & { currentMode: ReturnType<typeof normalizeCoordinatorMode> }) {
  const modeMeta = getCoordinatorModeMeta(currentMode);
  const activeCount = status?.active_count ?? 0;
  const stalledCount = status?.stalled_count ?? 0;
  const hasFetchError = Boolean(enabled && isError);
  const hasConfigError = Boolean(enabled && status?.config_error?.trim());
  const hasError = hasFetchError || hasConfigError;
  const isBreakerPaused = Boolean(enabled && status?.paused_by_breaker);
  const waveLimitReached = isWaveBudgetLimitReached(status, currentMode);
  const isBusy = Boolean(busyAction);
  const autonomyMode = enabled && autonomy ? normalizeAutonomyMode(autonomy.autonomy_mode) : "strict";
  const statusLabel = hasFetchError ? t("coordinator.statusConnectionError") : hasConfigError ? t("coordinator.statusConfigError")
    : isBreakerPaused ? t("coordinator.statusBreakerPaused") : waveLimitReached && status ? t("coordinator.statusWaveLimit", { used: status.wave_used, budget: status.wave_budget }) : modeMeta.label;

  return (
    <>
      <div className="flex items-center justify-between gap-2 px-2.5 py-1.5">
        <Status variant={hasError ? "danger" : isBreakerPaused || stalledCount > 0 || waveLimitReached ? "warning" : modeMeta.variant} ping={hasError || isBreakerPaused || activeCount > 0 || stalledCount > 0}>
          {statusLabel}
        </Status>
        <span className="font-mono text-[10.5px] text-muted-foreground">{formatWaveMenuSummary(status)}</span>
      </div>
      {enabled && autonomyMode !== "strict" && (
        <div className="mx-1.5 mb-1 flex items-center justify-between gap-1.5 rounded-lg border border-border-subtle bg-surface-subtle/60 px-2 py-1 text-[10.5px] text-foreground-secondary">
          <span className="inline-flex items-center gap-1"><ShieldCheck className="size-3 text-success-fg" />{t("coordinator.autonomyLabel")}</span>
          <Badge variant={AUTONOMY_MODES[autonomyMode].variant} className="h-4 px-1.5 py-0 text-[10px]">{AUTONOMY_MODES[autonomyMode].label}</Badge>
        </div>
      )}
      {hasFetchError && (
        <div data-coordinator-fetch-error="true" className="mx-1.5 mb-1 flex items-start gap-1.5 rounded-lg border border-danger-border bg-danger-bg/75 px-2 py-1.5 text-[11px] text-danger-fg">
          <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
          <span className="leading-snug">{t("coordinator.fetchErrorBanner")}</span>
        </div>
      )}
      {hasConfigError && status?.config_error && (
        <div data-coordinator-config-error="true" className="mx-1.5 mb-1 flex items-start gap-1.5 rounded-lg border border-danger-border bg-danger-bg/75 px-2 py-1.5 text-[11px] text-danger-fg">
          <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
          <span className="leading-snug">{t("coordinator.configErrorPrefix", { error: status.config_error })}</span>
        </div>
      )}
      {status?.paused_by_breaker && (
        <div data-coordinator-breaker="true" className="mx-1.5 mb-1 flex items-start gap-1.5 rounded-lg border border-warning-border bg-warning-bg/75 px-2 py-1.5 text-[11px] text-warning-fg">
          <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
          <span className="leading-snug">{status.pause_reason || t("coordinator.breakerDefaultReason")}</span>
        </div>
      )}
      {waveLimitReached && status && (
        <MenuItem data-coordinator-menu-reset-wave="true" disabled={!enabled || isBusy} onClick={() => void onSelectMode({ reset_wave: true })} className="text-warning-fg">
          <RefreshCw className="size-3.5" /><span className="flex-1">{t("coordinator.resetWaveCount", { used: status.wave_used, budget: status.wave_budget })}</span>
        </MenuItem>
      )}
      <MenuSeparator />
      {!enabled && (
        <MenuItem data-coordinator-mode-option="off" disabled>
          <span aria-hidden="true" className={cn("size-1.5 shrink-0 rounded-full", COORDINATOR_MODES.off.dotClass)} />
          <span className="flex-1 truncate">{COORDINATOR_MODES.off.label}</span>
          <Check className="size-3.5 text-foreground" />
        </MenuItem>
      )}
      {SWITCHABLE_MODES.map((mode) => {
        const meta = COORDINATOR_MODES[mode];
        return (
          <MenuItem key={mode} data-coordinator-mode-option={mode} disabled={!enabled || isBusy} onClick={() => void onSelectMode({ mode })}>
            <span aria-hidden="true" className={cn("size-1.5 shrink-0 rounded-full", meta.dotClass)} />
            <span className="flex-1 truncate">{meta.label}</span>
            {currentMode === mode && <Check className="size-3.5 text-foreground" />}
          </MenuItem>
        );
      })}
      <MenuSeparator />
      <MenuItem data-coordinator-refresh="true" disabled={!enabled || isBusy} onClick={() => void onRefreshPlan()}>
        <RefreshCw className={cn(busyAction === "refresh" && "animate-spin")} /><span className="flex-1">{t("coordinator.refreshPlan")}</span>
      </MenuItem>
      <MenuItem data-coordinator-open-chief="true" onClick={() => { if (onOpenChat) onOpenChat(); else requestOpenAgentChat(); }}>
        <MessageSquare /><span className="flex-1">{t("nav.chatAgent")}</span>
      </MenuItem>
      <MenuItem data-coordinator-open-overlay="true" onClick={() => onOpenCoordinator("dispatches")}>
        <ExternalLink /><span className="flex-1">{t("coordinator.openHq")}</span>
      </MenuItem>
      <MenuItem data-coordinator-open-runners="true" onClick={() => onOpenCoordinator("runners")}>
        <Settings2 /><span className="flex-1">{t("coordinator.agentSettings")}</span>
      </MenuItem>
      {activeCount > 0 && (
        <>
          <MenuSeparator />
          <MenuItem variant="destructive" data-coordinator-stop-all="true" disabled={!enabled || isBusy} onClick={() => void onStopAll()}>
            <OctagonX /><span className="flex-1">{t("coordinator.stopAllCount", { count: activeCount })}</span>
          </MenuItem>
        </>
      )}
    </>
  );
}

function deriveCoordinatorPillState(
  status: CoordinatorStatusResponse | null,
  enabled: boolean,
  isError: boolean,
  unreadChiefCount: number,
  autonomy?: CoordinatorAutonomyStatus | null,
) {
  const currentMode = enabled && status ? normalizeCoordinatorMode(status.mode) : "off";
  const modeMeta = getCoordinatorModeMeta(currentMode);
  const activeCount = status?.active_count ?? 0;
  const readyCount = status?.ready_count ?? 0;
  const stalledCount = status?.stalled_count ?? 0;
  const hasFetchError = Boolean(enabled && isError);
  const hasConfigError = Boolean(enabled && status?.config_error?.trim());
  const hasError = hasFetchError || hasConfigError;
  const isBreakerPaused = Boolean(enabled && status?.paused_by_breaker);
  const waveLimitReached = isWaveBudgetLimitReached(status, currentMode);
  const autonomyMode: AutonomyMode = enabled && autonomy ? normalizeAutonomyMode(autonomy.autonomy_mode) : "strict";
  const pendingVetoCount = enabled && autonomy ? autonomy.pending_merges.length : 0;
  const isWarning = !hasError && (isBreakerPaused || stalledCount > 0 || waveLimitReached || pendingVetoCount > 0);
  const effectiveLabel = hasFetchError ? t("coordinator.statusConnectionError") : hasConfigError ? t("coordinator.statusConfigError")
    : isBreakerPaused ? t("coordinator.statusBreakerPaused") : waveLimitReached && status ? t("coordinator.statusWaveLimit", { used: status.wave_used, budget: status.wave_budget }) : modeMeta.label;
  const pillLabel = hasFetchError ? t("state.error") : hasConfigError ? t("coordinator.statusConfigErrorShort")
    : isBreakerPaused ? t("coordinator.statusBreakerPaused") : waveLimitReached && status ? t("coordinator.statusWaveLimit", { used: status.wave_used, budget: status.wave_budget }) : modeMeta.shortLabel;
  const healthState = hasFetchError ? "error" : hasConfigError ? "config-error" : isBreakerPaused ? "breaker" : isWarning ? "warning" : currentMode;
  const autonomySuffix = autonomyMode !== "strict" ? ` · ${AUTONOMY_MODES[autonomyMode].label}` : "";
  const vetoSuffix = pendingVetoCount > 0 ? t("coordinator.tooltipVetoSuffix", { count: pendingVetoCount }) : "";
  const tooltipSummary = hasFetchError
    ? t("coordinator.tooltipError")
    : hasConfigError
      ? t("coordinator.tooltipConfigError", { error: status?.config_error ?? "" })
      : isBreakerPaused
        ? t("coordinator.tooltipBreaker", { reason: status?.pause_reason ? ` — ${status.pause_reason}` : "" })
        : status
          ? t("coordinator.tooltipSummary", {
              label: effectiveLabel,
              autonomy: autonomySuffix,
              veto: vetoSuffix,
              active: activeCount,
              ready: readyCount,
              unread: unreadChiefCount > 0 ? t("coordinator.tooltipUnreadSuffix", { count: unreadChiefCount }) : "",
              stalled: stalledCount > 0 ? ` · stalled ${stalledCount}` : "",
            })
          : t("coordinator.tooltipOff");
  const dotClass = hasError ? "bg-danger-fg animate-pulse"
    : isBreakerPaused || stalledCount > 0 || pendingVetoCount > 0 ? "bg-warning-fg animate-pulse"
      : waveLimitReached ? "bg-warning-fg"
        : unreadChiefCount > 0 ? "bg-info-fg animate-pulse"
          : activeCount > 0 ? cn(modeMeta.dotClass, "animate-pulse") : modeMeta.dotClass;
  return {
    currentMode, activeCount, readyCount, stalledCount, hasError, isBreakerPaused, autonomyMode, pendingVetoCount,
    waveLimitReached, isWarning, effectiveLabel, pillLabel, healthState, tooltipSummary, dotClass,
  };
}

export function CoordinatorHeaderPillView(props: CoordinatorHeaderPillViewProps) {
  const tr = useT();
  const { status, enabled, isError = false, active = false, unreadChiefCount = 0, autonomy = null, onToggleOverlay, onOpenCoordinator } = props;
  const p = deriveCoordinatorPillState(status, enabled, isError, unreadChiefCount, autonomy);
  const buttonVariant = active || p.hasError || p.isWarning || p.readyCount > 0 || unreadChiefCount > 0 ? "secondary" : "ghost";
  const toneClass = cn(p.hasError && !active && "border-danger-border/80 text-danger-fg", p.isWarning && !active && "border-warning-border/80 text-warning-fg");

  return (
    <span
      data-coordinator-header-pill="true" data-coordinator-mode={p.currentMode} data-coordinator-health={p.healthState}
      data-coordinator-wave-limit={p.waveLimitReached ? "true" : "false"} data-coordinator-active={active ? "true" : "false"}
      data-coordinator-unread={unreadChiefCount} data-coordinator-autonomy={p.autonomyMode} data-coordinator-pending-veto={p.pendingVetoCount}
      className="inline-flex shrink-0 items-center"
    >
      <Tooltip content={p.tooltipSummary}>
        <Button
          variant={buttonVariant} size="xs" aria-label={tr("coordinator.triggerAria", { label: p.effectiveLabel })} aria-pressed={active}
          data-coordinator-trigger="true"
          onClick={() => { if (onToggleOverlay) onToggleOverlay(); else { setPendingCoordinatorWorkspaceTab("chief"); onOpenCoordinator("dispatches"); } }}
          className={cn("rounded-r-none active:scale-[0.97]", toneClass)}
        >
          <span aria-hidden="true" className={cn("size-1.5 shrink-0 rounded-full", p.dotClass)} />
          <Cpu className="size-3.5 shrink-0" />
          <span className="hidden md:inline whitespace-nowrap">{tr("coordinator.title")}</span>
          <span className="hidden lg:inline whitespace-nowrap text-muted-foreground">· {p.pillLabel}</span>
          {enabled && p.autonomyMode !== "strict" && (
            <Badge variant={AUTONOMY_MODES[p.autonomyMode].variant} data-coordinator-autonomy-badge={p.autonomyMode} className="hidden lg:inline-flex h-4 px-1.5 py-0 text-[10px] leading-none">
              {AUTONOMY_MODES[p.autonomyMode].shortLabel}
            </Badge>
          )}
          {p.pendingVetoCount > 0 && (
            <Badge variant="warning" mono data-coordinator-veto-count={p.pendingVetoCount} className="h-4 px-1 py-0 text-[10px] leading-none">
              L4:{p.pendingVetoCount}
            </Badge>
          )}
          <HeaderCountBadge hasError={p.hasError} isBreakerPaused={p.isBreakerPaused} stalledCount={p.stalledCount} unreadChiefCount={unreadChiefCount} readyCount={p.readyCount} activeCount={p.activeCount} />
          <Kbd className="hidden xl:inline-flex ml-0.5">S</Kbd>
        </Button>
      </Tooltip>
      <Menu>
        <Tooltip content={tr("coordinator.menuTooltip")}>
          <MenuTrigger render={
            <Button variant={buttonVariant} size="xs" aria-label={tr("coordinator.menuAria")} data-coordinator-menu-trigger="true" className={cn("rounded-l-none border-l border-border-subtle/70 px-1 active:scale-[0.97]", toneClass)}>
              <ChevronDown className="size-3 shrink-0 text-muted-foreground" />
            </Button>
          } />
        </Tooltip>
        <MenuContent align="end" className="min-w-[260px]">
          <CoordinatorMenuItems {...props} currentMode={p.currentMode} />
        </MenuContent>
      </Menu>
    </span>
  );
}

export function CoordinatorHeaderPill({
  enabled: enabledProp, active = false, onToggleOverlay, onOpenCoordinator, onOpenChat,
}: {
  enabled?: boolean; active?: boolean; onToggleOverlay?: () => void;
  onOpenCoordinator?: (tab?: CoordinatorOpenTab) => void; onOpenChat?: () => void;
}) {
  const liveFromStore = React.useSyncExternalStore(subscribeCoordinatorLiveMode, getCoordinatorLiveMode, () => true);
  const enabled = enabledProp ?? liveFromStore;
  const coord = useCoordinator(enabled);
  const chief = useChiefCoordinator(enabled);
  const autonomyCtl = useCoordinatorAutonomy(enabled);

  return (
    <CoordinatorHeaderPillView
      status={coord.status} enabled={enabled} isError={coord.isError} active={active}
      unreadChiefCount={chief.unreadCount} autonomy={autonomyCtl.autonomy} busyAction={coord.busyAction}
      onSelectMode={coord.setMode} onRefreshPlan={coord.refreshPlan} onStopAll={coord.stopAll}
      onToggleOverlay={onToggleOverlay} onOpenCoordinator={onOpenCoordinator ?? requestOpenCoordinatorOverlay}
      onOpenChat={onOpenChat}
    />
  );
}
