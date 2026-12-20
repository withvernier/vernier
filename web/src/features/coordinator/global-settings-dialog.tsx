import { Settings, ShieldCheck } from "lucide-react";
import * as React from "react";
import {
  Dialog,
  DialogContent,
  DialogTitle,
} from "@/components/ui/dialog";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
import { cn } from "@/lib/cn";
import { t, useT } from "@/lib/i18n";
import { useScrollFadeCallback } from "@/lib/use-scroll-fade";
import {
  CONTROL_LEVELS,
  type ControlLevel,
  resolveEffectiveControlLevel,
  useCoordinatorAutonomy,
} from "./autonomy-api";
import {
  type ChatSettingsDrawerProps,
  type ChatSettingsSection,
  SettingsJournalSection,
  SettingsModeBlock,
  SettingsRunnersSection,
} from "./chat-settings-drawer";
import { ControlLevelSelector } from "./control-level-switcher";
import { CoordinatorLimitsEditor } from "./coordinator-runners-panel";
import { normalizeRunners } from "./types";
import { useCoordinatorUIStore } from "./ui-store";
import { useChiefCoordinator } from "./use-chief-coordinator";
import { useCoordinator } from "./use-coordinator";

function GlobalCoordinatorTab(props: ChatSettingsDrawerProps) {
  const tr = useT();
  const {
    status,
    autonomy = null,
    enabled,
    busyAction,
    onSetControlLevel,
    onUpdateAutonomy,
    onSetMode,
  } = props;
  const currentLevel = enabled ? resolveEffectiveControlLevel(autonomy) : "a0";
  const currentMeta = CONTROL_LEVELS[currentLevel];
  const handleControlLevel = (lvl: ControlLevel) =>
    onSetControlLevel ? onSetControlLevel(lvl) : onUpdateAutonomy?.({ control_level: lvl });

  return (
    <div data-global-settings-panel="settings" className="divide-y divide-border-subtle">
      <div className="px-1.5 py-0.5">
        <SettingsModeBlock {...props} />
      </div>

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

      <div className="space-y-2 px-5 py-4">
        <div className="flex flex-wrap items-center justify-between gap-2.5">
          <div className="flex min-w-0 items-center gap-2">
            <span className="text-[11.5px] font-semibold text-foreground">
              {tr("coordinator.controlLevelLabel")}
            </span>
            <span className="inline-flex h-5 items-center gap-1 rounded-md bg-surface-subtle px-1.5 font-mono text-[10.5px] font-medium text-foreground-secondary">
              <span className={cn("size-1.5 rounded-full shrink-0", currentMeta.dotClass)} />
              <span>{currentMeta.shortLabel}</span>
            </span>
          </div>
          <ControlLevelSelector
            currentLevel={currentLevel}
            disabled={!enabled || Boolean(busyAction)}
            compact
            onSelectLevel={handleControlLevel}
          />
        </div>
        <div
          data-control-level-a0-mandatory="true"
          className="flex items-center gap-1.5 text-[11px] leading-snug text-muted-foreground"
        >
          <ShieldCheck className="size-3 shrink-0 text-success-fg" />
          <span>{tr("coordinator.controlLevelA0MandatoryNote")}</span>
        </div>
      </div>
    </div>
  );
}

function GlobalSettingsDialogBody({
  isLive,
  section,
  onSectionChange,
  onOpenTask,
  onClose,
}: {
  isLive: boolean;
  section: ChatSettingsSection;
  onSectionChange: (next: ChatSettingsSection) => void;
  onOpenTask?: (taskCode: string) => void;
  onClose: () => void;
}) {
  const tr = useT();
  const scrollRef = useScrollFadeCallback<HTMLDivElement>("y", { fadeSize: 24 });
  const coord = useCoordinator(isLive);
  const chief = useChiefCoordinator(isLive);
  const autonomyCtl = useCoordinatorAutonomy(isLive);
  const busyAction = chief.busyAction || coord.busyAction || autonomyCtl.busyAction;

  const openTask = onOpenTask
    ? (code: string) => {
        onClose();
        onOpenTask(code);
      }
    : undefined;

  const sharedProps: ChatSettingsDrawerProps = {
    section,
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
  ];

  return (
    <>
      <div className="shrink-0 space-y-3 border-b border-border-subtle px-5 pt-4 pb-3.5">
        <div className="flex items-center gap-2 pr-8">
          <Settings className="size-4 shrink-0 text-muted-foreground" />
          <DialogTitle className="text-[14.5px]">
            {tr("coordinator.chatSettingsTitle")}
          </DialogTitle>
        </div>
        <SegmentedTrack
          role="tablist"
          aria-label={tr("coordinator.chatSettingsTitle")}
          className="w-full"
        >
          {tabs.map((item) => (
            <SegmentedItem
              key={item.id}
              active={section === item.id}
              role="tab"
              aria-selected={section === item.id}
              data-global-settings-tab={item.id}
              onClick={() => onSectionChange(item.id)}
              className="flex-1 justify-center"
            >
              {item.label}
            </SegmentedItem>
          ))}
        </SegmentedTrack>
      </div>
      <div
        ref={scrollRef}
        data-global-settings-scroll="true"
        className="min-h-0 flex-1 overflow-y-auto no-scrollbar"
      >
        {section === "settings" && <GlobalCoordinatorTab {...sharedProps} />}
        {section === "runners" && (
          <div className="px-1.5 py-0.5">
            <SettingsRunnersSection {...sharedProps} />
          </div>
        )}
        {section === "journal" && (
          <div className="px-1.5 py-0.5">
            <SettingsJournalSection {...sharedProps} />
          </div>
        )}
      </div>
    </>
  );
}

export function GlobalSettingsDialog({
  isLive,
  onOpenTask,
}: {
  isLive: boolean;
  onOpenTask?: (taskCode: string) => void;
}) {
  useT();
  const open = useCoordinatorUIStore((s) => s.settingsOpen);
  const section = useCoordinatorUIStore((s) => s.settingsSection);
  const setSettingsOpen = useCoordinatorUIStore((s) => s.setSettingsOpen);
  const setSettingsSection = useCoordinatorUIStore((s) => s.setSettingsSection);

  return (
    <Dialog open={open} onOpenChange={setSettingsOpen}>
      <DialogContent
        aria-label={t("coordinator.chatSettingsTitle")}
        data-global-settings-dialog="true"
        data-global-settings-section={section}
        className="flex max-h-[84vh] w-[min(94vw,640px)] flex-col overflow-hidden p-0"
      >
        {open && (
          <GlobalSettingsDialogBody
            isLive={isLive}
            section={section}
            onSectionChange={setSettingsSection}
            onOpenTask={onOpenTask}
            onClose={() => setSettingsOpen(false)}
          />
        )}
      </DialogContent>
    </Dialog>
  );
}
