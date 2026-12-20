import {
  AlertTriangle, OctagonX, PlayCircle, RefreshCw, RotateCcw, Settings2, ShieldCheck, X,
} from "lucide-react";
import * as React from "react";
import { Status } from "@/components/dice/status";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
import { cn } from "@/lib/cn";
import { t, useT } from "@/lib/i18n";
import { useScrollFadeCallback } from "@/lib/use-scroll-fade";
import {
  type ControlLevel, type CoordinatorAutonomyStatus, type CoordinatorAutonomyUpdateRequest,
  resolveEffectiveControlLevel,
} from "./autonomy-api";
import { ControlLevelSelector } from "./control-level-switcher";
import { type CoordinatorJournalEntry, CoordinatorJournalPanel } from "./coordinator-journal-panel";
import { CoordinatorLimitsEditor, CoordinatorRunnersPanel } from "./coordinator-runners-panel";
import {
  COORDINATOR_MODES, canResumeDispatch, type CoordinatorMode, type CoordinatorStatusResponse,
  type DetectedRunner, type Dispatch, type DryRunResult, getDispatchStatusMeta, groupDispatches,
  type ModeRequest, normalizeCoordinatorMode, normalizeDispatches, normalizeRunners,
  normalizeWaiting, type ResumeRequest, type RunnersConfig,
} from "./types";

export type ChatSettingsSection = "settings" | "runners" | "journal";
const SWITCHABLE_MODES: readonly CoordinatorMode[] = ["paused", "suggest", "armed"];

export interface ChatSettingsDrawerProps {
  section: ChatSettingsSection;
  onSectionChange: (next: ChatSettingsSection) => void;
  status: CoordinatorStatusResponse | null;
  runners: DetectedRunner[];
  defaultProfile?: string;
  chiefProfile?: string;
  intakeProfile?: string;
  autonomy?: CoordinatorAutonomyStatus | null;
  enabled: boolean;
  busyAction: string | null;
  initialDryRuns?: Record<string, DryRunResult>;
  journalEntries?: CoordinatorJournalEntry[];
  onSetControlLevel?: (level: ControlLevel) => Promise<unknown> | void;
  onUpdateAutonomy?: (req: CoordinatorAutonomyUpdateRequest) => Promise<unknown> | void;
  onSetMode?: (req: ModeRequest) => Promise<unknown> | void;
  onRefreshPlan?: () => Promise<unknown> | void;
  onStopAll?: () => Promise<unknown> | void;
  onSaveRunners?: (cfg: RunnersConfig) => Promise<unknown> | void;
  onChangeChiefProfile?: (profileId: string) => void;
  onChangeIntakeProfile?: (profileId: string) => void;
  onDryRun?: (id: string) => Promise<DryRunResult | null>;
  onRetryDispatch?: (id: number, profileId?: string) => Promise<unknown> | void;
  onResumeDispatch?: (id: number, req?: ResumeRequest) => Promise<unknown> | void;
  onOpenTask?: (taskCode: string) => void;
  onClose: () => void;
}

export function SettingsModeBlock(props: ChatSettingsDrawerProps) {
  const { status, enabled, busyAction, onSetMode, onRefreshPlan, onStopAll } = props;
  const currentMode = enabled && status ? normalizeCoordinatorMode(status.mode) : "off";
  const isBusy = Boolean(busyAction);
  const activeCount = status?.active_count ?? 0;
  const waveLimitReached =
    currentMode === "armed" &&
    Boolean(status) &&
    !status!.paused_by_breaker &&
    status!.wave_budget > 0 &&
    status!.wave_used >= status!.wave_budget;

  return (
    <div className="space-y-2.5 p-3.5">
      <div className="flex items-center justify-between gap-2">
        <span className="text-[11.5px] font-semibold text-foreground">
          {t("coordinator.chatSettingsModeLabel")}
        </span>
        <div className="flex items-center gap-1">
          {onRefreshPlan && (
            <Button
              type="button" variant="ghost" size="xs" data-chat-settings-refresh="true"
              disabled={!enabled || isBusy} onClick={() => void onRefreshPlan()}
              className="h-6 px-1.5 text-[10.5px]"
            >
              <RefreshCw className={cn("size-3", busyAction === "refresh" && "animate-spin")} />
              <span>{t("coordinator.refreshPlan")}</span>
            </Button>
          )}
          {activeCount > 0 && onStopAll && (
            <Button
              type="button" variant="destructive-outline" size="xs" data-chat-settings-stop-all="true"
              disabled={!enabled || isBusy} onClick={() => void onStopAll()}
              className="h-6 px-1.5 text-[10.5px]"
            >
              <OctagonX className="size-3" />
              <span>{t("coordinator.stopAllCount", { count: activeCount })}</span>
            </Button>
          )}
        </div>
      </div>

      <div role="radiogroup" aria-label={t("coordinator.chatSettingsModeLabel")} data-chat-settings-mode="true" className="grid grid-cols-3 gap-1">
        {SWITCHABLE_MODES.map((mode) => {
          const meta = COORDINATOR_MODES[mode];
          const active = currentMode === mode;
          return (
            <button
              key={mode}
              type="button"
              role="radio"
              aria-checked={active}
              data-chat-settings-mode-option={mode}
              disabled={!enabled || isBusy || !onSetMode}
              onClick={() => { if (!active) void onSetMode?.({ mode }); }}
              className={cn(
                "inline-flex h-7 items-center justify-center gap-1 rounded-full border px-2.5 text-[11px] font-medium transition-colors cursor-pointer whitespace-nowrap disabled:pointer-events-none disabled:opacity-45",
                active
                  ? "border-border-strong bg-surface text-foreground shadow-[0_1px_2px_oklch(0_0_0/5%)]"
                  : "border-transparent bg-surface-subtle/60 text-muted-foreground hover:border-border-subtle hover:text-foreground",
              )}
            >
              <span className={cn("size-1.5 rounded-full shrink-0", meta.dotClass)} />
              <span>{meta.shortLabel}</span>
            </button>
          );
        })}
      </div>

      {enabled && status?.paused_by_breaker && (
        <div role="alert" data-chat-settings-breaker="true" className="flex items-start gap-1.5 rounded-lg border border-warning-border bg-warning-bg/50 px-2.5 py-1.5 text-[11px] text-warning-fg">
          <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
          <span>{status.pause_reason || t("coordinator.breakerDefaultReason")}</span>
        </div>
      )}

      {waveLimitReached && status && onSetMode && (
        <div className="flex items-center justify-between gap-2 rounded-lg border border-warning-border bg-warning-bg/40 px-2.5 py-1.5 text-[11px] text-warning-fg">
          <span>{t("coordinator.statusWaveLimit", { used: status.wave_used, budget: status.wave_budget })}</span>
          <Button type="button" variant="outline" size="xs" disabled={!enabled || isBusy} onClick={() => void onSetMode({ reset_wave: true })} className="h-6 px-2 text-[10.5px]">
            {t("coordinator.resetWave")}
          </Button>
        </div>
      )}
    </div>
  );
}

function SettingsControlSection(props: ChatSettingsDrawerProps) {
  const { status, autonomy = null, enabled, busyAction, onSetControlLevel, onUpdateAutonomy, onSetMode } = props;
  const currentLevel = enabled ? resolveEffectiveControlLevel(autonomy) : "a0";
  const handleControlLevel = (lvl: ControlLevel) =>
    onSetControlLevel ? onSetControlLevel(lvl) : onUpdateAutonomy?.({ control_level: lvl });

  return (
    <div data-chat-settings-panel="settings" className="divide-y divide-border-subtle">
      <div className="space-y-2 p-3.5">
        <div className="text-[11.5px] font-semibold text-foreground">
          {t("coordinator.controlLevelLabel")}
        </div>
        <ControlLevelSelector currentLevel={currentLevel} disabled={!enabled || Boolean(busyAction)} compact onSelectLevel={handleControlLevel} />
        <div data-control-level-a0-mandatory="true" className="flex items-start gap-1.5 text-[10.5px] leading-snug text-muted-foreground">
          <ShieldCheck className="mt-0.5 size-3 shrink-0 text-success-fg" />
          <span>{t("coordinator.controlLevelA0MandatoryNote")}</span>
        </div>
      </div>
      <SettingsModeBlock {...props} />
      {onSetMode && (
        <div className="p-3.5">
          <CoordinatorLimitsEditor status={status} enabled={enabled} busyAction={busyAction} variant="inline" onSaveLimits={onSetMode} />
        </div>
      )}
    </div>
  );
}

export function SettingsRunnersSection(props: ChatSettingsDrawerProps) {
  const {
    status, runners, defaultProfile = "", chiefProfile = "", intakeProfile = "",
    autonomy = null, enabled, busyAction, initialDryRuns, onSaveRunners,
    onChangeChiefProfile, onChangeIntakeProfile, onDryRun, onSetMode, onUpdateAutonomy,
    onRefreshPlan, onOpenTask,
  } = props;
  const grouped = groupDispatches(normalizeDispatches(status));
  const waiting = normalizeWaiting(status);

  return (
    <div data-chat-settings-panel="runners" className="divide-y divide-border-subtle">
      <div data-chat-settings-wave-preview="true" className="space-y-2 p-3.5">
        <div className="flex items-center justify-between gap-2">
          <span className="text-[11.5px] font-semibold text-foreground">{t("coordinator.chatSettingsWavePreviewTitle")}</span>
          {onRefreshPlan && (
            <Button type="button" variant="outline" size="xs" disabled={!enabled || Boolean(busyAction)} onClick={() => void onRefreshPlan()} className="h-6 px-2 text-[10.5px]">
              <RefreshCw className={cn("size-3", busyAction === "refresh" && "animate-spin")} />
              <span>{t("coordinator.dockRefreshWave")}</span>
            </Button>
          )}
        </div>
        {grouped.pending.length === 0 && waiting.length === 0 ? (
          <p className="text-[11.5px] text-muted-foreground">{t("coordinator.chatSettingsWavePreviewEmpty")}</p>
        ) : (
          <div className="space-y-1.5 text-[11px]">
            {grouped.pending.map((d) => (
              <div key={d.id} className="flex items-center justify-between gap-2 rounded-lg border border-border-subtle px-2.5 py-1">
                <button type="button" onClick={() => onOpenTask?.(d.task_key)} className="truncate font-mono text-[11px] font-medium text-foreground hover:underline cursor-pointer">
                  {d.task_key} {d.part_key}
                </button>
                <Badge variant="info" mono className="h-4 px-1.5 py-0 text-[10px]">{d.profile_id || defaultProfile || "auto"}</Badge>
              </div>
            ))}
            {waiting.slice(0, 5).map((w) => (
              <div key={`${w.task}:${w.part}`} className="flex items-center justify-between gap-2 text-muted-foreground">
                <button type="button" onClick={() => onOpenTask?.(w.task)} className="font-mono text-[10.5px] hover:text-foreground hover:underline cursor-pointer">
                  {w.task} {w.part}
                </button>
                <span className="truncate text-[10.5px]">{w.reasons?.[0]?.message || w.reasons?.[0]?.code || ""}</span>
              </div>
            ))}
          </div>
        )}
      </div>
      <div className="p-3.5">
        {!enabled ? (
          <p className="text-[12px] text-muted-foreground">{t("coordinator.runnersLiveOnly")}</p>
        ) : (
          <CoordinatorRunnersPanel
            runners={normalizeRunners(runners)} defaultProfile={defaultProfile} chiefProfile={chiefProfile}
            intakeProfile={intakeProfile} enabled={enabled} busyAction={busyAction} status={status}
            autonomy={autonomy} initialDryRuns={initialDryRuns} onSaveRunners={onSaveRunners ?? (() => {})}
            onChangeChiefProfile={onChangeChiefProfile} onChangeIntakeProfile={onChangeIntakeProfile}
            onDryRun={onDryRun ?? (async () => null)} onUpdateLimits={onSetMode} onUpdateAutonomy={onUpdateAutonomy}
          />
        )}
      </div>
    </div>
  );
}

function RecentDispatchRow({
  dispatch, enabled, busyAction, onOpenTask, onRetryDispatch, onResumeDispatch,
}: {
  dispatch: Dispatch; enabled: boolean; busyAction: string | null; onOpenTask?: (taskCode: string) => void;
  onRetryDispatch?: (id: number, profileId?: string) => Promise<unknown> | void;
  onResumeDispatch?: (id: number, req?: ResumeRequest) => Promise<unknown> | void;
}) {
  const meta = getDispatchStatusMeta(dispatch.status);
  const dis = !enabled || Boolean(busyAction);
  return (
    <div data-chat-settings-recent-dispatch={dispatch.id} className="flex flex-wrap items-center justify-between gap-2 py-1.5 text-[11px]">
      <div className="flex min-w-0 flex-1 items-center gap-1.5">
        <Status variant={meta.variant}>{meta.label}</Status>
        <button type="button" onClick={() => onOpenTask?.(dispatch.task_key)} className="font-mono font-semibold text-foreground hover:underline cursor-pointer">
          {dispatch.task_key}
        </button>
        {dispatch.part_key && <span className="font-mono text-muted-foreground">{dispatch.part_key}</span>}
      </div>
      <div className="flex shrink-0 items-center gap-1">
        {dispatch.profile_id && <Badge variant="outline" mono className="h-4 px-1 py-0 text-[9.5px]">{dispatch.profile_id}</Badge>}
        {canResumeDispatch(dispatch) && onResumeDispatch && (
          <Button type="button" variant="ghost" size="icon-sm" aria-label={t("coordinator.dispatchResume")} disabled={dis} onClick={() => void onResumeDispatch(dispatch.id, { profile_id: dispatch.profile_id })} className="size-6">
            <PlayCircle className="size-3" />
          </Button>
        )}
        {meta.canRetry && onRetryDispatch && (
          <Button type="button" variant="ghost" size="icon-sm" aria-label={t("common.retry")} disabled={dis} onClick={() => void onRetryDispatch(dispatch.id, dispatch.profile_id)} className="size-6">
            <RotateCcw className="size-3" />
          </Button>
        )}
      </div>
    </div>
  );
}

export function SettingsJournalSection(props: ChatSettingsDrawerProps) {
  const recentDispatches = groupDispatches(normalizeDispatches(props.status)).recent;
  return (
    <div data-chat-settings-panel="journal" className="divide-y divide-border-subtle">
      <div data-chat-settings-recent-dispatches="true" className="space-y-1.5 p-3.5">
        <div className="text-[11.5px] font-semibold text-foreground">{t("coordinator.chatSettingsRecentDispatches")}</div>
        {recentDispatches.length === 0 ? (
          <p className="text-[11.5px] text-muted-foreground">{t("coordinator.chatSettingsNoRecentDispatches")}</p>
        ) : (
          <div className="divide-y divide-border-subtle">
            {recentDispatches.slice(0, 8).map((d) => (
              <RecentDispatchRow
                key={d.id} dispatch={d} enabled={props.enabled} busyAction={props.busyAction}
                onOpenTask={props.onOpenTask} onRetryDispatch={props.onRetryDispatch} onResumeDispatch={props.onResumeDispatch}
              />
            ))}
          </div>
        )}
      </div>
      <div className="p-3.5">
        <CoordinatorJournalPanel entries={props.journalEntries} enabled={props.enabled} busyAction={props.busyAction} onOpenTask={props.onOpenTask} />
      </div>
    </div>
  );
}

export function ChatSettingsDrawer(props: ChatSettingsDrawerProps) {
  useT();
  const scrollRef = useScrollFadeCallback<HTMLDivElement>("y", { fadeSize: 24 });
  const tabs: Array<{ id: ChatSettingsSection; label: string }> = [
    { id: "settings", label: t("coordinator.chatSettingsTabControl") },
    { id: "runners", label: t("coordinator.chatSettingsTabRunners") },
    { id: "journal", label: t("coordinator.chatSettingsTabJournal") },
  ];
  return (
    <aside
      aria-label={t("coordinator.chatSettingsTitle")}
      data-chat-settings-drawer="true"
      data-chat-settings-section={props.section}
      className="flex min-h-0 w-full shrink-0 flex-col overflow-hidden rounded-2xl border border-border bg-surface/95 lg:w-[440px]"
    >
      <div className="shrink-0 space-y-2 border-b border-border-subtle px-3.5 py-2.5">
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-1.5 text-[12.5px] font-semibold text-foreground">
            <Settings2 className="size-3.5 text-muted-foreground" />
            <span>{t("coordinator.chatSettingsTitle")}</span>
          </div>
          <Button type="button" variant="ghost" size="icon-sm" aria-label={t("coordinator.chatSettingsCloseAria")} data-chat-settings-close="true" onClick={props.onClose} className="size-6">
            <X className="size-3.5" />
          </Button>
        </div>
        <SegmentedTrack role="tablist" aria-label={t("coordinator.chatSettingsTitle")} className="w-full">
          {tabs.map((item) => (
            <SegmentedItem key={item.id} active={props.section === item.id} role="tab" aria-selected={props.section === item.id} data-chat-settings-tab={item.id} onClick={() => props.onSectionChange(item.id)} className="flex-1 justify-center">
              {item.label}
            </SegmentedItem>
          ))}
        </SegmentedTrack>
      </div>
      <div ref={scrollRef} data-chat-settings-scroll="true" className="min-h-0 flex-1 overflow-y-auto no-scrollbar">
        {props.section === "settings" && <SettingsControlSection {...props} />}
        {props.section === "runners" && <SettingsRunnersSection {...props} />}
        {props.section === "journal" && <SettingsJournalSection {...props} />}
      </div>
    </aside>
  );
}
