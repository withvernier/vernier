import {
  AlertTriangle, OctagonX, PlayCircle, RefreshCw, RotateCcw,
} from "lucide-react";
import { useMemo } from "react";
import { Status } from "@/components/dice/status";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/cn";
import { getLocaleMetadata, type Locale, useLocale, useT } from "@/lib/i18n";
import type {
  ControlLevel, CoordinatorAutonomyStatus, CoordinatorAutonomyUpdateRequest,
} from "./autonomy-api";
import { type CoordinatorJournalEntry, CoordinatorJournalPanel } from "./coordinator-journal-panel";
import { CoordinatorRunnersPanel } from "./coordinator-runners-panel";
import {
  COORDINATOR_MODES, canResumeDispatch, type CoordinatorMode, type CoordinatorStatusResponse,
  type DetectedRunner, type Dispatch, type DryRunResult, getDispatchStatusMeta, groupDispatches,
  type ModeRequest, normalizeCoordinatorMode, normalizeDispatches, normalizeRunners,
  normalizeWaiting, type ResumeRequest, type RunnersConfig,
} from "./types";
import { useWaveIntentAdvisories, WaveIntentAdvisories } from "./wave-intent-advisories";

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

export interface CoordinatorLanguagePolicy {
  document_language: Locale | null;
  communication_language: Locale | null;
}

const LANGUAGE_LABELS: Record<Locale, [communication: string, document: string, repositoryDefault: string]> = {
  en: ["Communication language", "Documentation language", "Repository convention"],
  ru: ["Язык ответов", "Язык документации", "По правилам репозитория"],
  "zh-CN": ["沟通语言", "文档语言", "遵循仓库惯例"],
  ja: ["コミュニケーション言語", "ドキュメントの言語", "リポジトリの規約に従う"],
  de: ["Kommunikationssprache", "Dokumentationssprache", "Konvention des Repositorys"],
  es: ["Idioma de comunicación", "Idioma de la documentación", "Convención del repositorio"],
  fr: ["Langue de communication", "Langue de la documentation", "Convention du dépôt"],
  ko: ["소통 언어", "문서 언어", "저장소 규칙 따름"],
  "pt-BR": ["Idioma de comunicação", "Idioma da documentação", "Convenção do repositório"],
};

export function SettingsLanguagesSection({
  policy,
  loading = false,
  unavailable = false,
}: {
  policy?: CoordinatorLanguagePolicy;
  loading?: boolean;
  unavailable?: boolean;
}) {
  const [locale] = useLocale();
  const tr = useT();
  const [communicationLabel, documentLabel, repositoryDefault] = LANGUAGE_LABELS[locale];
  const communication = policy?.communication_language;
  const document = policy?.document_language;
  const pendingValue = loading ? tr("common.loading") : unavailable ? tr("common.unknown") : null;

  return (
    <dl className="space-y-2 px-5 py-3 text-[11.5px]" data-coordinator-language-policy="true">
      <div className="flex flex-wrap items-baseline justify-between gap-x-3">
        <dt>{communicationLabel} <span className="text-muted-foreground">({communication ? ".vernier/policy.yaml" : "UI"})</span></dt>
        <dd className="font-medium" data-language="communication">
          {pendingValue ?? getLocaleMetadata(communication ?? locale).nativeName}
        </dd>
      </div>
      <div className="flex flex-wrap items-baseline justify-between gap-x-3">
        <dt>{documentLabel} <span className="text-muted-foreground">(.vernier/policy.yaml)</span></dt>
        <dd className="font-medium" data-language="document">
          {pendingValue ?? (document ? getLocaleMetadata(document).nativeName : repositoryDefault)}
        </dd>
      </div>
    </dl>
  );
}

export function SettingsModeBlock(props: ChatSettingsDrawerProps) {
  const tr = useT();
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
          {tr("coordinator.chatSettingsModeLabel")}
        </span>
        <div className="flex items-center gap-1">
          {onRefreshPlan && (
            <Button
              type="button" variant="ghost" size="xs" data-chat-settings-refresh="true"
              disabled={!enabled || isBusy} onClick={() => void onRefreshPlan()}
              className="h-6 px-1.5 text-[10.5px]"
            >
              <RefreshCw className={cn("size-3", busyAction === "refresh" && "animate-spin")} />
              <span>{tr("coordinator.refreshPlan")}</span>
            </Button>
          )}
          {activeCount > 0 && onStopAll && (
            <Button
              type="button" variant="destructive-outline" size="xs" data-chat-settings-stop-all="true"
              disabled={!enabled || isBusy} onClick={() => void onStopAll()}
              className="h-6 px-1.5 text-[10.5px]"
            >
              <OctagonX className="size-3" />
              <span>{tr("coordinator.stopAllCount", { count: activeCount })}</span>
            </Button>
          )}
        </div>
      </div>

      <div role="radiogroup" aria-label={tr("coordinator.chatSettingsModeLabel")} data-chat-settings-mode="true" className="grid grid-cols-3 gap-1">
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
          <span>{status.pause_reason || tr("coordinator.breakerDefaultReason")}</span>
        </div>
      )}

      {waveLimitReached && status && onSetMode && (
        <div className="flex items-center justify-between gap-2 rounded-lg border border-warning-border bg-warning-bg/40 px-2.5 py-1.5 text-[11px] text-warning-fg">
          <span>{tr("coordinator.statusWaveLimit", { used: status.wave_used, budget: status.wave_budget })}</span>
          <Button type="button" variant="outline" size="xs" disabled={!enabled || isBusy} onClick={() => void onSetMode({ reset_wave: true })} className="h-6 px-2 text-[10.5px]">
            {tr("coordinator.resetWave")}
          </Button>
        </div>
      )}
    </div>
  );
}

export function SettingsRunnersSection(props: ChatSettingsDrawerProps) {
  const tr = useT();
  const {
    status, runners, defaultProfile = "", chiefProfile = "", intakeProfile = "",
    enabled, busyAction, initialDryRuns, onSaveRunners,
    onChangeChiefProfile, onChangeIntakeProfile, onDryRun,
    onRefreshPlan, onOpenTask,
  } = props;
  const pending = useMemo(() => groupDispatches(normalizeDispatches(status)).pending, [status]);
  const waiting = useMemo(() => normalizeWaiting(status).slice(0, 5), [status]);
  const intentDrift = useWaveIntentAdvisories(pending, waiting, enabled);

  async function refreshPlan() {
    if (await onRefreshPlan?.() !== null) intentDrift.refresh();
  }

  return (
    <div data-chat-settings-panel="runners" className="divide-y divide-border-subtle">
      <div data-chat-settings-wave-preview="true" className="space-y-2 p-3.5">
        <div className="flex items-center justify-between gap-2">
          <span className="text-[11.5px] font-semibold text-foreground">{tr("coordinator.chatSettingsWavePreviewTitle")}</span>
          {onRefreshPlan && (
            <Button type="button" variant="outline" size="xs" disabled={!enabled || Boolean(busyAction)} onClick={() => void refreshPlan()} className="h-6 px-2 text-[10.5px]">
              <RefreshCw className={cn("size-3", busyAction === "refresh" && "animate-spin")} />
              <span>{tr("coordinator.dockRefreshWave")}</span>
            </Button>
          )}
        </div>
        {pending.length === 0 && waiting.length === 0 ? (
          <p className="text-[11.5px] text-muted-foreground">{tr("coordinator.chatSettingsWavePreviewEmpty")}</p>
        ) : (
          <div className="space-y-1.5 text-[11px]">
            {pending.map((d) => (
              <div key={d.id} className="space-y-0.5 rounded-lg border border-border-subtle px-2.5 py-1">
                <div className="flex items-center justify-between gap-2">
                  <button type="button" onClick={() => onOpenTask?.(d.task_key)} className="truncate font-mono text-[11px] font-medium text-foreground hover:underline cursor-pointer">
                    {d.task_key} {d.part_key}
                  </button>
                  <Badge variant="info" mono className="h-4 px-1.5 py-0 text-[10px]">{d.profile_id || defaultProfile || "auto"}</Badge>
                </div>
                <WaveIntentAdvisories advisories={intentDrift.forPart({
                  taskKey: d.task_key, taskId: d.task_id, part: d.part_key, plan: d.plan_version,
                })} />
              </div>
            ))}
            {waiting.map((w) => (
              <div key={`${w.task}:${w.part}`} className="space-y-0.5 text-muted-foreground">
                <div className="flex items-center justify-between gap-2">
                  <button type="button" onClick={() => onOpenTask?.(w.task)} className="font-mono text-[10.5px] hover:text-foreground hover:underline cursor-pointer">
                    {w.task} {w.part}
                  </button>
                  <span className="truncate text-[10.5px]">{w.reasons?.[0]?.message || w.reasons?.[0]?.code || ""}</span>
                </div>
                <WaveIntentAdvisories advisories={intentDrift.forPart({ taskKey: w.task, part: w.part, plan: w.plan })} />
              </div>
            ))}
          </div>
        )}
      </div>
      <div className="p-3.5">
        {!enabled ? (
          <p className="text-[12px] text-muted-foreground">{tr("coordinator.runnersLiveOnly")}</p>
        ) : (
          <CoordinatorRunnersPanel
            runners={normalizeRunners(runners)} defaultProfile={defaultProfile} chiefProfile={chiefProfile}
            intakeProfile={intakeProfile} enabled={enabled} busyAction={busyAction}
            initialDryRuns={initialDryRuns} onSaveRunners={onSaveRunners ?? (() => {})}
            onChangeChiefProfile={onChangeChiefProfile} onChangeIntakeProfile={onChangeIntakeProfile}
            onDryRun={onDryRun ?? (async () => null)}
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
  const tr = useT();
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
          <Button type="button" variant="ghost" size="icon-sm" aria-label={tr("coordinator.dispatchResume")} disabled={dis} onClick={() => void onResumeDispatch(dispatch.id, { profile_id: dispatch.profile_id })} className="size-6">
            <PlayCircle className="size-3" />
          </Button>
        )}
        {meta.canRetry && onRetryDispatch && (
          <Button type="button" variant="ghost" size="icon-sm" aria-label={tr("common.retry")} disabled={dis} onClick={() => void onRetryDispatch(dispatch.id, dispatch.profile_id)} className="size-6">
            <RotateCcw className="size-3" />
          </Button>
        )}
      </div>
    </div>
  );
}

export function SettingsJournalSection(props: ChatSettingsDrawerProps) {
  const tr = useT();
  const recentDispatches = groupDispatches(normalizeDispatches(props.status)).recent;
  return (
    <div data-chat-settings-panel="journal" className="divide-y divide-border-subtle">
      <div data-chat-settings-recent-dispatches="true" className="space-y-1.5 p-3.5">
        <div className="text-[11.5px] font-semibold text-foreground">{tr("coordinator.chatSettingsRecentDispatches")}</div>
        {recentDispatches.length === 0 ? (
          <p className="text-[11.5px] text-muted-foreground">{tr("coordinator.chatSettingsNoRecentDispatches")}</p>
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
