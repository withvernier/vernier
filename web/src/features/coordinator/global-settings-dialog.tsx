import { useQuery } from "@tanstack/react-query";
import { Clock, Settings } from "lucide-react";
import * as React from "react";
import { getDeskBaseUrl } from "@/api/desk/auth-session";
import {
  type ServerCapabilities,
  useCurrentUserSnapshot,
  useServerCapabilitiesSnapshot,
} from "@/api/desk/capabilities";
import { loadRepositoryFile } from "@/api/desk/repository-file";
import { DeskApiError } from "@/api/mutator";
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
import { cn } from "@/lib/cn";
import { getLocale, type Locale, normalizeLocale, useT } from "@/lib/i18n";
import { useScrollFadeCallback } from "@/lib/use-scroll-fade";
import {
  type CoordinatorAutonomyUpdateRequest,
  resolveEffectiveAutonomyAxes,
  useCoordinatorAutonomy,
} from "./autonomy-api";
import {
  axesToControlLevel,
  formatAutonomyCompactLabel,
  formatRemainingLease,
  getAutonomyAxesCopy,
} from "./autonomy-axes-copy";
import { AutonomyAdvancedParamsDisclosure } from "./autonomy-dial-card";
import {
  type ChatSettingsDrawerProps,
  type ChatSettingsSection,
  type CoordinatorLanguagePolicy,
  SettingsJournalSection,
  SettingsLanguagesSection,
  SettingsModeBlock,
  SettingsRunnersSection,
} from "./chat-settings-drawer";
import { AutonomyAxesControl } from "./control-level-switcher";
import { CoordinatorLimitsEditor } from "./coordinator-runners-panel";
import { SettingsAuthTokensSection } from "./settings-auth-tokens-section";
import { SettingsBackupSection } from "./settings-backup-section";
import { SettingsPluginsSection } from "./settings-plugins-section";
import { normalizeRunners } from "./types";
import { useCoordinatorUIStore } from "./ui-store";
import { useChiefCoordinator } from "./use-chief-coordinator";
import { useCoordinator } from "./use-coordinator";

const LANGUAGE_POLICY_PATH = ".vernier/policy.yaml";
const SHOW_ALL_PANELS_STORAGE_KEY = "vernier.ui.showAllEngineeringPanels";
const SHOW_ALL_PANELS_EVENT = "vernier:show-all-engineering-panels";

function readStoredShowAllEngineeringPanels(): boolean {
  if (typeof window === "undefined") return false;
  try {
    const raw = window.localStorage.getItem(SHOW_ALL_PANELS_STORAGE_KEY);
    return raw === "true" || raw === "1";
  } catch {
    return false;
  }
}

function writeStoredShowAllEngineeringPanels(next: boolean): void {
  if (typeof window === "undefined") return;
  try {
    window.localStorage.setItem(
      SHOW_ALL_PANELS_STORAGE_KEY,
      next ? "true" : "false",
    );
  } catch {
    // Ignore storage quota / privacy mode errors.
  }
  window.dispatchEvent(new CustomEvent(SHOW_ALL_PANELS_EVENT, { detail: next }));
}

export function SettingsWorkspacePanelsSection({
  showAllEngineeringPanels,
  onToggleShowAllEngineeringPanels,
}: {
  showAllEngineeringPanels?: boolean;
  onToggleShowAllEngineeringPanels?: (next: boolean) => void;
}) {
  const tr = useT();
  const label = tr("coordinator.settings.showAllPanelsLabel");
  const description = tr("coordinator.settings.showAllPanelsDescription");
  const switchId = React.useId();
  const [localChecked, setLocalChecked] = React.useState<boolean>(
    readStoredShowAllEngineeringPanels,
  );

  const checked = showAllEngineeringPanels ?? localChecked;

  const handleToggle = () => {
    const next = !checked;
    if (showAllEngineeringPanels === undefined) {
      setLocalChecked(next);
    }
    if (onToggleShowAllEngineeringPanels) {
      onToggleShowAllEngineeringPanels(next);
    } else {
      writeStoredShowAllEngineeringPanels(next);
    }
  };

  return (
    <div className="px-5 py-4">
      <div className="flex items-start justify-between gap-4">
        <div className="min-w-0 space-y-0.5">
          <label
            htmlFor={switchId}
            className="block cursor-pointer text-[11.5px] font-semibold text-foreground"
          >
            {label}
          </label>
          <p className="text-[11px] text-muted-foreground">{description}</p>
        </div>
        <button
          id={switchId}
          type="button"
          role="switch"
          aria-checked={checked}
          aria-label={label}
          data-setting-show-all-panels="true"
          data-state={checked ? "checked" : "unchecked"}
          onClick={handleToggle}
          className={cn(
            "relative mt-0.5 inline-flex h-5 w-9 shrink-0 cursor-pointer items-center rounded-full border transition-colors outline-none",
            "focus-visible:ring-2 focus-visible:ring-[var(--ring)]",
            checked
              ? "border-primary bg-primary"
              : "border-border-strong bg-surface-subtle",
          )}
        >
          <span
            aria-hidden="true"
            className={cn(
              "pointer-events-none block size-3.5 rounded-full bg-surface shadow-xs transition-transform",
              checked ? "translate-x-4" : "translate-x-0.5",
            )}
          />
        </button>
      </div>
    </div>
  );
}

function parsePolicyLocale(raw: unknown): Locale | null {
  if (raw == null || raw === "") return null;
  if (typeof raw !== "string") throw new Error("Invalid policy language");
  const tag = raw.trim().toLowerCase().split(/[.@]/, 1)[0].replaceAll("_", "-");
  if (!raw.trim()) return null;
  if (!/^(?:en|ru|zh|ja|jp|de|es|fr|ko|pt)(?:-[a-z0-9]{2,8})*$/.test(tag)) {
    throw new Error("Unsupported policy language");
  }
  const primary = tag.split("-", 1)[0];
  return normalizeLocale(primary === "jp" ? "ja" : primary);
}

export async function loadCoordinatorLanguagePolicy(signal?: AbortSignal): Promise<CoordinatorLanguagePolicy> {
  let file: Awaited<ReturnType<typeof loadRepositoryFile>>;
  try {
    file = await loadRepositoryFile({ kind: "repository", path: LANGUAGE_POLICY_PATH }, signal);
  } catch (error) {
    if (error instanceof DeskApiError && error.status === 404) {
      return { document_language: null, communication_language: null };
    }
    throw error;
  }
  const { parse } = await import("yaml");
  const config = parse(file.text) as { languages?: { document?: unknown; communication?: unknown } } | null;
  return {
    document_language: parsePolicyLocale(config?.languages?.document),
    communication_language: parsePolicyLocale(config?.languages?.communication),
  };
}

function GlobalCoordinatorTab(
  props: ChatSettingsDrawerProps & {
    showAllEngineeringPanels?: boolean;
    onToggleShowAllEngineeringPanels?: (next: boolean) => void;
  },
) {
  useT();
  const {
    status,
    autonomy = null,
    enabled,
    busyAction,
    onSetControlLevel,
    onUpdateAutonomy,
    onSetMode,
    showAllEngineeringPanels,
    onToggleShowAllEngineeringPanels,
  } = props;
  const languagePolicy = useQuery({
    queryKey: ["coordinator-language-policy", getDeskBaseUrl()],
    queryFn: ({ signal }) => loadCoordinatorLanguagePolicy(signal),
    enabled,
    retry: false,
  });
  const locale = getLocale();
  const copy = getAutonomyAxesCopy(locale);
  const axes = enabled
    ? resolveEffectiveAutonomyAxes(autonomy)
    : {
        autoStage: "manual" as const,
        maxAutoRisk: "low" as const,
        mergeTargetMode: "main" as const,
        hedwigPolicy: "pause" as const,
        leaseUntil: null,
        leaseExpired: false,
      };
  const compactMeta = formatAutonomyCompactLabel(axes, locale);
  const leaseRemaining = enabled ? formatRemainingLease(axes.leaseUntil, locale) : null;

  const handleUpdateAutonomy = (req: CoordinatorAutonomyUpdateRequest) => {
    if (onUpdateAutonomy) return onUpdateAutonomy(req);
    const nextStage = (req.auto_stage as typeof axes.autoStage) ?? axes.autoStage;
    const nextRisk = (req.max_auto_risk as typeof axes.maxAutoRisk) ?? axes.maxAutoRisk;
    return onSetControlLevel?.(axesToControlLevel(nextStage, nextRisk));
  };

  return (
    <div data-global-settings-panel="settings" className="divide-y divide-border-subtle">
      <SettingsModeBlock {...props} />

      <SettingsLanguagesSection
        policy={enabled ? languagePolicy.data : undefined}
        loading={languagePolicy.isLoading}
        unavailable={enabled && languagePolicy.isError}
      />

      <SettingsWorkspacePanelsSection
        showAllEngineeringPanels={showAllEngineeringPanels}
        onToggleShowAllEngineeringPanels={onToggleShowAllEngineeringPanels}
      />

      {onSetMode && (
        <div className="px-5 py-4">
          <CoordinatorLimitsEditor
            status={status}
            enabled={enabled}
            busyAction={busyAction}
            variant="inline"
            onSaveLimits={onSetMode}
          />
        </div>
      )}

      <div data-global-settings-autonomy="true" className="space-y-3 px-5 py-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex min-w-0 flex-wrap items-center gap-2">
            <span className="text-[11.5px] font-semibold text-foreground">{copy.title}</span>
            <span className="inline-flex h-5 items-center gap-1 rounded-md bg-surface-subtle px-1.5 text-[10.5px] font-medium text-foreground-secondary">
              <span className={cn("size-1.5 rounded-full shrink-0", compactMeta.dotClass)} />
              <span>{compactMeta.label}</span>
            </span>
            {leaseRemaining && (
              <span
                data-autonomy-lease-badge="true"
                className="inline-flex h-5 items-center gap-1 rounded-md bg-surface-subtle px-1.5 font-mono text-[10px] text-muted-foreground"
              >
                <Clock className="size-2.5 shrink-0" />
                <span>{leaseRemaining}</span>
              </span>
            )}
          </div>
        </div>

        <AutonomyAxesControl
          axes={axes}
          disabled={!enabled || Boolean(busyAction)}
          onUpdateAutonomy={handleUpdateAutonomy}
        />

        {autonomy && (
          <AutonomyAdvancedParamsDisclosure
            autonomy={autonomy}
            enabled={enabled}
            busyAction={busyAction}
            onUpdateAutonomy={handleUpdateAutonomy}
          />
        )}
      </div>

      <SettingsAuthTokensSection enabled={enabled} />

      <SettingsBackupSection enabled={enabled} />
    </div>
  );
}

export function canShowPluginsSettingsTab(
  capabilities: Pick<ServerCapabilities, "mode" | "can_admin">,
  userMode?: string,
): boolean {
  const isRemote = capabilities.mode === "remote" || userMode === "remote";
  return !isRemote || capabilities.can_admin;
}

function GlobalSettingsTabsHeader({
  title,
  tabs,
  activeSection,
  onSelect,
}: {
  title: string;
  tabs: Array<{ id: ChatSettingsSection; label: string }>;
  activeSection: ChatSettingsSection;
  onSelect: (next: ChatSettingsSection) => void;
}) {
  return (
    <div className="shrink-0 space-y-3 border-b border-border-subtle px-5 pt-4 pb-3.5">
      <div className="flex items-center gap-2 pr-8">
        <Settings className="size-4 shrink-0 text-muted-foreground" />
        <DialogTitle className="text-[14.5px]">{title}</DialogTitle>
      </div>
      <SegmentedTrack
        role="tablist"
        aria-label={title}
        className="w-full max-w-full overflow-x-auto no-scrollbar"
      >
        {tabs.map((item) => (
          <SegmentedItem
            key={item.id}
            active={activeSection === item.id}
            role="tab"
            aria-selected={activeSection === item.id}
            data-global-settings-tab={item.id}
            onClick={() => onSelect(item.id)}
            className="flex-1 justify-center"
          >
            {item.label}
          </SegmentedItem>
        ))}
      </SegmentedTrack>
    </div>
  );
}

function GlobalSettingsDialogBody({
  isLive,
  section,
  showPluginsTab,
  onSectionChange,
  onOpenTask,
  onClose,
  showAllEngineeringPanels,
  onToggleShowAllEngineeringPanels,
}: {
  isLive: boolean;
  section: ChatSettingsSection;
  showPluginsTab: boolean;
  onSectionChange: (next: ChatSettingsSection) => void;
  onOpenTask?: (taskCode: string) => void;
  onClose: () => void;
  showAllEngineeringPanels?: boolean;
  onToggleShowAllEngineeringPanels?: (next: boolean) => void;
}) {
  const tr = useT();
  const scrollRef = useScrollFadeCallback<HTMLDivElement>("y", { fadeSize: 24 });
  const coord = useCoordinator(isLive);
  const chief = useChiefCoordinator(isLive);
  const autonomyCtl = useCoordinatorAutonomy(isLive);
  const busyAction = chief.busyAction || coord.busyAction || autonomyCtl.busyAction;
  const effectiveSection: ChatSettingsSection =
    section === "plugins" && !showPluginsTab ? "settings" : section;

  const openTask = onOpenTask
    ? (code: string) => {
        onClose();
        onOpenTask(code);
      }
    : undefined;

  const sharedProps: ChatSettingsDrawerProps = {
    section: effectiveSection,
    onSectionChange,
    status: coord.status ?? null,
    runners: normalizeRunners(coord.runners),
    defaultProfile: coord.defaultProfile,
    chiefProfile: chief.chiefProfile,
    intakeProfile: chief.intakeProfile,
    autonomy: autonomyCtl.autonomy,
    enabled: isLive,
    busyAction,
    onSetControlLevel: autonomyCtl.setControlLevel,
    onUpdateAutonomy: autonomyCtl.updateAutonomy,
    onSetMode: coord.setMode,
    onRefreshPlan: coord.refreshPlan,
    onStopAll: coord.stopAll,
    onSaveRunners: coord.saveRunners,
    onChangeChiefProfile: chief.setChiefProfile,
    onChangeIntakeProfile: chief.setIntakeProfile,
    onDryRun: coord.dryRunRunner,
    onRetryDispatch: coord.retryDispatch,
    onResumeDispatch: chief.resumeDispatch,
    onOpenTask: openTask,
    onClose,
  };

  const tabs: Array<{ id: ChatSettingsSection; label: string }> = [
    { id: "settings", label: tr("coordinator.chatSettingsTabControl") },
    { id: "runners", label: tr("coordinator.chatSettingsTabRunners") },
    { id: "journal", label: tr("coordinator.chatSettingsTabJournal") },
    ...(showPluginsTab
      ? [{ id: "plugins" as const, label: tr("coordinator.chatSettingsTabPlugins") }]
      : []),
  ];

  return (
    <>
      <GlobalSettingsTabsHeader
        title={tr("coordinator.chatSettingsTitle")}
        tabs={tabs}
        activeSection={effectiveSection}
        onSelect={onSectionChange}
      />
      <div
        ref={scrollRef}
        data-global-settings-scroll="true"
        className="min-h-0 flex-1 overflow-y-auto no-scrollbar"
      >
        {effectiveSection === "settings" && (
          <GlobalCoordinatorTab
            {...sharedProps}
            showAllEngineeringPanels={showAllEngineeringPanels}
            onToggleShowAllEngineeringPanels={onToggleShowAllEngineeringPanels}
          />
        )}
        {effectiveSection === "runners" && <SettingsRunnersSection {...sharedProps} />}
        {effectiveSection === "journal" && <SettingsJournalSection {...sharedProps} />}
        {effectiveSection === "plugins" && showPluginsTab && (
          <div data-global-settings-panel="plugins">
            <SettingsPluginsSection enabled={isLive} />
          </div>
        )}
      </div>
    </>
  );
}

export function GlobalSettingsDialog({
  isLive,
  onOpenTask,
  showAllEngineeringPanels,
  onToggleShowAllEngineeringPanels,
}: {
  isLive: boolean;
  onOpenTask?: (taskCode: string) => void;
  showAllEngineeringPanels?: boolean;
  onToggleShowAllEngineeringPanels?: (next: boolean) => void;
}) {
  const tr = useT();
  const open = useCoordinatorUIStore((s) => s.settingsOpen);
  const section = useCoordinatorUIStore((s) => s.settingsSection);
  const setSettingsOpen = useCoordinatorUIStore((s) => s.setSettingsOpen);
  const setSettingsSection = useCoordinatorUIStore((s) => s.setSettingsSection);
  const capabilities = useServerCapabilitiesSnapshot();
  const user = useCurrentUserSnapshot();
  const showPluginsTab = canShowPluginsSettingsTab(capabilities, user?.mode);
  const effectiveSection: ChatSettingsSection =
    section === "plugins" && !showPluginsTab ? "settings" : section;

  React.useEffect(() => {
    if (section === "plugins" && !showPluginsTab) {
      setSettingsSection("settings");
    }
  }, [section, showPluginsTab, setSettingsSection]);

  return (
    <Dialog open={open} onOpenChange={setSettingsOpen}>
      <DialogContent
        aria-label={tr("coordinator.chatSettingsTitle")}
        data-global-settings-dialog="true"
        data-global-settings-section={effectiveSection}
        className="flex max-h-[84vh] w-[min(94vw,640px)] flex-col overflow-hidden p-0"
      >
        {open && (
          <GlobalSettingsDialogBody
            isLive={isLive}
            section={effectiveSection}
            showPluginsTab={showPluginsTab}
            onSectionChange={setSettingsSection}
            onOpenTask={onOpenTask}
            onClose={() => setSettingsOpen(false)}
            showAllEngineeringPanels={showAllEngineeringPanels}
            onToggleShowAllEngineeringPanels={onToggleShowAllEngineeringPanels}
          />
        )}
      </DialogContent>
    </Dialog>
  );
}
