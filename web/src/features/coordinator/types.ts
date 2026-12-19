import type {
  CoordinatorActionCardView,
  CoordinatorCardDecideRequest,
  CoordinatorCardDecideResponse,
  CoordinatorCardsListResponse,
  CoordinatorChiefResetRequest,
  CoordinatorChiefSettingsView,
  CoordinatorChiefStatusResponse,
  CoordinatorChiefWakeRequest,
  CoordinatorChiefWakeResponse,
  CoordinatorIntakeEnqueueRequest,
  CoordinatorIntakeJobView,
  CoordinatorIntakeListResponse,
  CoordinatorManualRun,
  CoordinatorSessionView,
  CoordinatorStatusResponse as GeneratedCoordinatorStatusResponse,
  CoordinatorTurnView,
  DetectedRunner,
  Dispatch,
  DryRunResult,
  IntakeBrief,
  LogsResponse,
  ModeRequest,
  ResumeRequest,
  RunnerProfile,
  RunnersConfig,
  RunnersResponse,
  Waiting,
} from "@/api/generated/model";
import { t } from "@/lib/i18n";
import { type CoordinatorWorkspaceTab, coordinatorUIStore } from "./ui-store";

export type {
  CoordinatorActionCardView,
  CoordinatorCardDecideRequest,
  CoordinatorCardDecideResponse,
  CoordinatorCardsListResponse,
  CoordinatorChiefResetRequest,
  CoordinatorChiefSettingsView,
  CoordinatorChiefStatusResponse,
  CoordinatorChiefWakeRequest,
  CoordinatorChiefWakeResponse,
  CoordinatorIntakeEnqueueRequest,
  CoordinatorIntakeJobView,
  CoordinatorIntakeListResponse,
  CoordinatorManualRun,
  CoordinatorSessionView,
  CoordinatorTurnView,
  DetectedRunner,
  Dispatch,
  DryRunResult,
  IntakeBrief,
  LogsResponse,
  ModeRequest,
  ResumeRequest,
  RunnerProfile,
  RunnersConfig,
  RunnersResponse,
  Waiting,
};

export type CoordinatorStatusResponse = Omit<
  GeneratedCoordinatorStatusResponse,
  "total_active_runs" | "manual_runs"
> & {
  total_active_runs?: number;
  manual_runs?: GeneratedCoordinatorStatusResponse["manual_runs"];
};

export type DiceStatusVariant = "success" | "warning" | "danger" | "info" | "neutral";
export type CoordinatorMode = "suggest" | "armed" | "paused";
export type CoordinatorDisplayMode = CoordinatorMode | "off";

export type CoordinatorDispatchStatus =
  | "pending_confirm"
  | "queued"
  | "running"
  | "stalled"
  | "completed"
  | "failed"
  | "stopped"
  | "skipped";

export interface CoordinatorModeMeta {
  mode: CoordinatorDisplayMode;
  label: string;
  shortLabel: string;
  description: string;
  variant: DiceStatusVariant;
  dotClass: string;
}

export const COORDINATOR_MODES: Record<CoordinatorDisplayMode, CoordinatorModeMeta> = {
  off: {
    mode: "off",
    get label() { return t("coordinator.modeOff"); },
    get shortLabel() { return t("coordinator.modeOff"); },
    get description() { return t("coordinator.modeOffDesc"); },
    variant: "neutral",
    dotClass: "bg-muted-foreground/60",
  },
  suggest: {
    mode: "suggest",
    get label() { return t("coordinator.modeSuggest"); },
    get shortLabel() { return t("coordinator.modeSuggest"); },
    get description() { return t("coordinator.modeSuggestDesc"); },
    variant: "info",
    dotClass: "bg-info-fg",
  },
  armed: {
    mode: "armed",
    get label() { return t("coordinator.modeArmed"); },
    get shortLabel() { return t("coordinator.modeArmed"); },
    get description() { return t("coordinator.modeArmedDesc"); },
    variant: "success",
    dotClass: "bg-success-fg",
  },
  paused: {
    mode: "paused",
    get label() { return t("coordinator.modePaused"); },
    get shortLabel() { return t("coordinator.modePaused"); },
    get description() { return t("coordinator.modePausedDesc"); },
    variant: "warning",
    dotClass: "bg-warning-fg",
  },
};

export function normalizeCoordinatorMode(raw?: string | null): CoordinatorDisplayMode {
  const value = (raw || "").trim().toLowerCase();
  if (value === "suggest" || value === "armed" || value === "paused") {
    return value;
  }
  return "off";
}

export function getCoordinatorModeMeta(raw?: string | null): CoordinatorModeMeta {
  return COORDINATOR_MODES[normalizeCoordinatorMode(raw)];
}

export interface DispatchStatusMeta {
  label: string;
  variant: DiceStatusVariant;
  ping: boolean;
  isActive: boolean;
  canStop: boolean;
  canRetry: boolean;
}

const DISPATCH_STATUS_MAP: Record<string, DispatchStatusMeta> = {
  pending_confirm: {
    get label() { return t("coordinator.dispatchPendingConfirm"); },
    variant: "info",
    ping: false,
    isActive: false,
    canStop: false,
    canRetry: false,
  },
  queued: {
    get label() { return t("coordinator.dispatchQueued"); },
    variant: "info",
    ping: true,
    isActive: true,
    canStop: true,
    canRetry: false,
  },
  running: {
    get label() { return t("coordinator.dispatchRunning"); },
    variant: "success",
    ping: true,
    isActive: true,
    canStop: true,
    canRetry: false,
  },
  stalled: {
    get label() { return t("coordinator.dispatchStalled"); },
    variant: "warning",
    ping: true,
    isActive: true,
    canStop: true,
    canRetry: true,
  },
  completed: {
    get label() { return t("coordinator.dispatchCompleted"); },
    variant: "success",
    ping: false,
    isActive: false,
    canStop: false,
    canRetry: false,
  },
  failed: {
    get label() { return t("coordinator.dispatchFailed"); },
    variant: "danger",
    ping: false,
    isActive: false,
    canStop: false,
    canRetry: true,
  },
  stopped: {
    get label() { return t("coordinator.dispatchStopped"); },
    variant: "neutral",
    ping: false,
    isActive: false,
    canStop: false,
    canRetry: true,
  },
  skipped: {
    get label() { return t("coordinator.dispatchSkipped"); },
    variant: "neutral",
    ping: false,
    isActive: false,
    canStop: false,
    canRetry: true,
  },
};

export function getDispatchStatusMeta(status?: string | null): DispatchStatusMeta {
  const key = (status || "").trim().toLowerCase();
  return (
    DISPATCH_STATUS_MAP[key] ?? {
      label: key || t("common.unknown"),
      variant: "neutral",
      ping: false,
      isActive: false,
      canStop: false,
      canRetry: false,
    }
  );
}

export interface HookStatusMeta {
  label: string;
  variant: DiceStatusVariant;
}

export function getHookStatusMeta(status?: string | null): HookStatusMeta {
  switch ((status || "").trim().toLowerCase()) {
    case "ready":
      return { label: t("coordinator.hooksReady"), variant: "success" };
    case "not_configured":
      return { label: t("coordinator.hooksNotConfigured"), variant: "warning" };
    default:
      return { label: t("coordinator.hooksNone"), variant: "neutral" };
  }
}

export function normalizeDispatches(status?: CoordinatorStatusResponse | null): Dispatch[] {
  return Array.isArray(status?.dispatches) ? status.dispatches : [];
}

export function normalizeRunners(runners?: DetectedRunner[] | null): DetectedRunner[] {
  return Array.isArray(runners) ? runners : [];
}

export function normalizeWaiting(status?: CoordinatorStatusResponse | null): Waiting[] {
  return Array.isArray(status?.waiting) ? status.waiting : [];
}

export function normalizeManualRuns(
  status?: CoordinatorStatusResponse | null,
): CoordinatorManualRun[] {
  return Array.isArray(status?.manual_runs) ? status.manual_runs : [];
}

export function getTotalActiveRuns(status?: CoordinatorStatusResponse | null): number {
  if (!status) return 0;
  const { total_active_runs: total, active_count: active } = status;
  if (typeof total === "number" && Number.isFinite(total)) return Math.max(0, total);
  return (Number.isFinite(active) ? Math.max(0, active) : 0) + normalizeManualRuns(status).length;
}

export const SWITCHABLE_MODES: readonly CoordinatorMode[] = ["suggest", "armed", "paused"];

export function coordinatorState(status: CoordinatorStatusResponse | null, enabled: boolean, isError = false) {
  const snapshot = enabled ? status : null;
  const modeMeta = getCoordinatorModeMeta(snapshot?.mode);
  const currentMode = enabled && !snapshot ? undefined : modeMeta.mode;
  const hasFetchError = enabled && isError;
  const hasConfigError = Boolean(snapshot?.config_error?.trim());
  const hasError = hasFetchError || hasConfigError;
  const isBreakerPaused = Boolean(snapshot?.paused_by_breaker);
  const waveLimitReached = Boolean(snapshot && currentMode === "armed" && !isBreakerPaused &&
    snapshot.wave_budget > 0 && snapshot.wave_used >= snapshot.wave_budget);
  const stalledCount = snapshot?.stalled_count ?? 0;
  const readyCount = snapshot?.ready_count ?? 0;
  // Manual work contributes to the total but is outside the supervisor's Stop All.
  const managedCount = snapshot?.active_count ?? 0;
  const totalActiveRuns = snapshot ? getTotalActiveRuns(snapshot) : undefined;
  const hasActiveRuns = (totalActiveRuns ?? 0) > 0;
  const warning = isBreakerPaused || stalledCount > 0 || waveLimitReached;
  const variant: DiceStatusVariant = hasError ? "danger" : warning ? "warning" : modeMeta.variant;
  const ping = hasError || isBreakerPaused || hasActiveRuns || stalledCount > 0;

  const notice = hasFetchError ? { code: "error", label: t("coordinator.statusConnectionError") }
    : hasConfigError ? { code: "config-error", label: t("coordinator.statusConfigError") }
    : isBreakerPaused ? { code: "breaker", label: t("coordinator.statusBreakerPaused") }
    : waveLimitReached && snapshot ? { code: "wave-limit", label: t("coordinator.statusWaveLimit", { used: snapshot.wave_used, budget: snapshot.wave_budget }) }
    : !enabled ? { code: "off", label: modeMeta.label }
    : !snapshot ? { code: "loading", label: t("common.loading") } : null;
  return {
    currentMode, modeMeta, hasFetchError, hasConfigError, hasError, isBreakerPaused, waveLimitReached,
    stalledCount, readyCount, managedCount, totalActiveRuns, hasActiveRuns, warning, variant, ping, notice,
    statusCode: notice?.code ?? currentMode, effectiveLabel: notice?.label ?? modeMeta.label,
  };
}

export interface GroupedDispatches {
  stalled: Dispatch[];
  active: Dispatch[];
  pending: Dispatch[];
  recent: Dispatch[];
}

export function groupDispatches(dispatches: Dispatch[]): GroupedDispatches {
  const stalled: Dispatch[] = [];
  const active: Dispatch[] = [];
  const pending: Dispatch[] = [];
  const recent: Dispatch[] = [];

  for (const d of dispatches) {
    switch (d.status) {
      case "stalled":
        stalled.push(d);
        break;
      case "running":
      case "queued":
        active.push(d);
        break;
      case "pending_confirm":
        pending.push(d);
        break;
      default:
        recent.push(d);
        break;
    }
  }

  return { stalled, active, pending, recent };
}

export function resolveDefaultProfileId(
  runners: DetectedRunner[],
  preferred?: string | null,
): string {
  const trimmed = (preferred || "").trim();
  if (trimmed && runners.some((r) => r.id === trimmed)) {
    return trimmed;
  }
  const explicitDefault = runners.find((r) => r.default && r.available);
  if (explicitDefault) return explicitDefault.id;
  const firstAvailable = runners.find((r) => r.available);
  if (firstAvailable) return firstAvailable.id;
  const anyDefault = runners.find((r) => r.default);
  if (anyDefault) return anyDefault.id;
  return runners[0]?.id ?? "codex";
}

export function formatIdleDuration(
  isoTimestamp?: string | null,
  nowMs = Date.now(),
): string {
  if (!isoTimestamp) return "";
  const parsed = Date.parse(isoTimestamp);
  if (!Number.isFinite(parsed)) return "";
  const diffSec = Math.max(0, Math.floor((nowMs - parsed) / 1000));
  if (diffSec < 60) return `${diffSec}с`;
  const mins = Math.floor(diffSec / 60);
  if (mins < 60) return `${mins}м`;
  const hours = Math.floor(mins / 60);
  const remMins = mins % 60;
  return remMins > 0 ? `${hours}ч ${remMins}м` : `${hours}ч`;
}

export type LogLineTone = "error" | "warn" | "info" | "muted" | "default";

export interface ParsedLogLine {
  index: number;
  text: string;
  tone: LogLineTone;
  stream?: "stderr" | "stdout";
}

export function classifyLogLine(line: string): Pick<ParsedLogLine, "tone" | "stream"> {
  const trimmed = line.trim();
  if (!trimmed) return { tone: "muted" };
  const lower = trimmed.toLowerCase();
  if (
    lower.startsWith("[stderr]") ||
    lower.includes("error:") ||
    lower.includes("fatal:") ||
    lower.includes("panic:") ||
    lower.includes("failed") ||
    lower.includes("exit status ")
  ) {
    return {
      tone: "error",
      stream: lower.startsWith("[stderr]") ? "stderr" : undefined,
    };
  }
  if (
    lower.includes("warn:") ||
    lower.includes("warning:") ||
    lower.includes("stalled") ||
    lower.includes("timeout")
  ) {
    return { tone: "warn" };
  }
  if (
    lower.startsWith("vrn ") ||
    lower.startsWith("$ ") ||
    lower.startsWith("[tool]") ||
    lower.startsWith("[coord]")
  ) {
    return { tone: "info" };
  }
  return { tone: "default", stream: "stdout" };
}

export function parseCoordinatorLogLines(raw: string): ParsedLogLine[] {
  if (!raw) return [];
  const normalized = raw.replace(/\r\n/g, "\n").replace(/\n$/, "");
  if (!normalized) return [];
  return normalized.split("\n").map((text, index) => ({
    index: index + 1,
    text,
    ...classifyLogLine(text),
  }));
}

export const OPEN_COORDINATOR_EVENT = "vrn:open-coordinator";
export const OPEN_COORDINATOR_TAB_EVENT = "vrn:coordinator-tab";
export const OPEN_AGENT_CHAT_EVENT = "vrn:open-agent-chat";

export type CoordinatorOpenTab = "dispatches" | "runners";
export type { CoordinatorWorkspaceTab };

export function isCoordinatorWorkspaceTab(val: unknown): val is CoordinatorWorkspaceTab {
  return val === "chief" || val === "dispatches" || val === "intake" || val === "runners";
}

const RESUMABLE_DISPATCH_STATUSES = new Set(["failed", "stopped", "stalled"]);

export function canResumeDispatch(dispatch?: Dispatch | null): boolean {
  if (!dispatch) return false;
  if (!dispatch.provider_session_id?.trim()) return false;
  if (dispatch.interrupted_by_restart) return true;
  return RESUMABLE_DISPATCH_STATUSES.has((dispatch.status || "").trim().toLowerCase());
}

export function getResumableDispatches(dispatches: Dispatch[]): Dispatch[] {
  return dispatches.filter(canResumeDispatch);
}

export interface CoordinatorTurnWithInstruction extends CoordinatorTurnView {
  operator_instruction?: string;
}

export interface ChiefTurnsHistoryResponse {
  session?: CoordinatorSessionView | null;
  turns: CoordinatorTurnWithInstruction[];
  cards: CoordinatorActionCardView[];
  state_digest?: string;
  rev?: number;
}

export interface ChiefSessionsListResponse {
  sessions: CoordinatorSessionView[];
  active_session_id?: number;
}

export interface ChiefChatEntry {
  id: string;
  role: "operator" | "chief" | "system";
  text: string;
  timestamp: string;
  turn?: CoordinatorTurnWithInstruction;
  silent?: boolean;
  deferredCount?: number;
  rejectedCards?: string[];
  cardsCount?: number;
}

export function consumePendingCoordinatorTab(): CoordinatorWorkspaceTab | null {
  return coordinatorUIStore.getState().consumePendingTab();
}

export function setPendingCoordinatorWorkspaceTab(tab: CoordinatorWorkspaceTab): void {
  coordinatorUIStore.getState().setPendingTab(tab);
  if (typeof window !== "undefined") {
    window.dispatchEvent(
      new CustomEvent<CoordinatorWorkspaceTab>(OPEN_COORDINATOR_TAB_EVENT, { detail: tab }),
    );
  }
}

export function requestOpenCoordinatorOverlay(tab?: CoordinatorOpenTab): void {
  if (tab) {
    coordinatorUIStore.getState().setPendingTab(tab);
  }
  if (typeof window === "undefined") return;
  const targetHash = tab === "runners" ? "#coordinator/runners" : "#coordinator";
  try {
    if (window.location.hash !== targetHash) {
      window.history.replaceState(
        window.history.state,
        "",
        `${window.location.pathname}${window.location.search}${targetHash}`,
      );
    }
  } catch {}
  window.dispatchEvent(
    new CustomEvent<CoordinatorOpenTab | undefined>(OPEN_COORDINATOR_EVENT, {
      detail: tab,
    }),
  );
  if (tab) {
    window.dispatchEvent(
      new CustomEvent<CoordinatorOpenTab>(OPEN_COORDINATOR_TAB_EVENT, { detail: tab }),
    );
  }
}

export const requestOpenCoordinatorSheet = requestOpenCoordinatorOverlay;

export function requestOpenAgentChat(): void {
  if (typeof window === "undefined") return;
  try {
    if (window.location.hash !== "#chat") {
      window.history.replaceState(
        window.history.state,
        "",
        `${window.location.pathname}${window.location.search}#chat`,
      );
    }
  } catch {}
  window.dispatchEvent(new CustomEvent(OPEN_AGENT_CHAT_EVENT));
}

export function setCoordinatorLiveMode(live: boolean): void {
  coordinatorUIStore.getState().setLiveMode(live);
}

export function getCoordinatorLiveMode(): boolean {
  return coordinatorUIStore.getState().liveMode;
}

export function subscribeCoordinatorLiveMode(listener: () => void): () => void {
  return coordinatorUIStore.subscribe(
    (state) => state.liveMode,
    () => listener(),
  );
}
