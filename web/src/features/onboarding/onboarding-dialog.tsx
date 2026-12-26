import { ArrowRight, RefreshCw, Sparkles } from "lucide-react";
import * as React from "react";
import type {
  OnboardingInitRepoRequest,
  OnboardingInitRepoResponse,
  OnboardingPrepareProjectResponse,
  OnboardingSetupSkillsRequest,
  OnboardingSetupSkillsResponse,
  OnboardingStatusResponse,
} from "@/api/generated/model";
import type { DataMode } from "@/api/use-desk-data";
import type { ThemePreference, ThemePreset } from "@/app/theme";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
import { cn } from "@/lib/cn";
import { getLocale, type Locale, useT } from "@/lib/i18n";
import { ScrollFade } from "@/lib/use-scroll-fade";
import { OnboardingQuickstartActionsContext } from "./onboarding-quickstart-section";
import {
  ONBOARDING_STEPS,
  OnboardingStepPanelContent,
  resolveStepIndicator,
  StepStatusGlyph,
} from "./onboarding-step-panels";
import {
  closeOnboardingModal,
  hasMacosCLIInstallBridge,
  type MacosCLIInstallBridgeStatus,
  onboardingRepoKey,
  requestMacosCLIInstall,
  shouldAutoShowOnboarding,
  useOnboardingUIStore,
} from "./onboarding-store";
import { type OnboardingControlLevel, useOnboarding } from "./use-onboarding";

export type OnboardingStepId = "appearance" | "environment" | "repo" | "quickstart";

export interface OnboardingViewProps {
  status: OnboardingStatusResponse | null;
  isLoading: boolean;
  isFetching: boolean;
  isError: boolean;
  themePreference: ThemePreference;
  activeThemePreset: ThemePreset;
  setThemePreference: (next: ThemePreference) => void;
  controlLevel: OnboardingControlLevel;
  controlLevelDisabled?: boolean;
  onSelectControlLevel: (level: OnboardingControlLevel) => void;
  hasMacosCLIBridge: boolean;
  cliInstalling: boolean;
  cliBridgeStatus: MacosCLIInstallBridgeStatus | null;
  onInstallMacosCLI: () => void;
  onSetupSkills: (req: OnboardingSetupSkillsRequest) => Promise<unknown> | void;
  setupSkillsPending: boolean;
  lastSkillsResult: OnboardingSetupSkillsResponse | null;
  dryRunPreview: OnboardingInitRepoResponse | null;
  dryRunSignature: string;
  lastInitApplied: OnboardingInitRepoResponse | null;
  initRepoPending: boolean;
  onPreviewInit: (
    req: Omit<OnboardingInitRepoRequest, "dry_run">,
    signature: string,
  ) => Promise<unknown> | void;
  onApplyInit: (
    req: Omit<OnboardingInitRepoRequest, "dry_run">,
  ) => Promise<unknown> | void;
  onInvalidateDryRun: () => void;
  preparePending: boolean;
  lastPrepareResult: OnboardingPrepareProjectResponse | null;
  onPrepareProject: () => Promise<unknown> | void;
  dismissPending: boolean;
  onToggleDismissRepo: (dismissed: boolean) => Promise<unknown> | void;
  onRefresh: () => void;
  onOpenDemo: () => void;
  onOpenTask: (taskKey: string) => void;
  onClose: () => void;
  initialStep?: OnboardingStepId;
}

function OnboardingFooter({
  status,
  isFetching,
  dismissPending,
  activeStepIndex,
  onNextStep,
  onToggleDismissRepo,
  onRefresh,
  onClose,
}: Pick<
  OnboardingViewProps,
  | "status"
  | "isFetching"
  | "dismissPending"
  | "onToggleDismissRepo"
  | "onRefresh"
  | "onClose"
> & {
  activeStepIndex: number;
  onNextStep: () => void;
}) {
  const t = useT();
  const isLastStep = activeStepIndex >= ONBOARDING_STEPS.length - 1;
  const showNext = !isLastStep && !status?.ready;

  return (
    <div className="shrink-0">
      <div className="flex h-13 items-center justify-between gap-2 border-t border-border/70 px-6">
        <div className="flex min-w-0 items-center gap-1.5">
          {status && !status.repo.is_demo && (
            <Button
              variant="ghost"
              size="sm"
              disabled={dismissPending}
              title={
                status.repo.dismissed
                  ? t("onboarding.restoreForRepo")
                  : t("onboarding.skipForRepo")
              }
              data-onboarding-dismiss-repo="true"
              onClick={() => void onToggleDismissRepo(!status.repo.dismissed)}
            >
              {status.repo.dismissed
                ? t("onboarding.restoreForRepo")
                : t("onboarding.skipShort")}
            </Button>
          )}
          <Button
            variant="ghost"
            size="sm"
            disabled={isFetching}
            data-onboarding-refresh="true"
            onClick={onRefresh}
          >
            <RefreshCw className={cn("size-3.5", isFetching && "animate-spin")} />
            <span>{t("onboarding.refresh")}</span>
          </Button>
        </div>

        <div className="flex shrink-0 items-center gap-2">
          {showNext ? (
            <Button
              variant="primary"
              size="sm"
              data-onboarding-next="true"
              onClick={onNextStep}
            >
              <span>{t("onboarding.nextStep")}</span>
              <ArrowRight className="size-3.5" />
            </Button>
          ) : (
            <Button
              variant="primary"
              size="sm"
              data-onboarding-continue="true"
              onClick={onClose}
            >
              <span>{t("onboarding.continue")}</span>
            </Button>
          )}
        </div>
      </div>

      {status?.repo.dismissed && (
        <div className="border-t border-border/50 bg-surface-subtle/40 px-6 py-2 text-[11px] text-muted-foreground">
          {t("onboarding.dismissedNote")}
        </div>
      )}
    </div>
  );
}

const DAY1_BANNER_COPY: Partial<
  Record<Locale, { title: string; subtitle: string; startAction: string }>
> = {
  ru: {
    title: "Открыть проект и начать первую задачу в парном режиме",
    subtitle:
      "C4, ADR, OpenSpec и волны не обязательны на старте — они откроются спокойно по мере роста проекта.",
    startAction: "Сразу к первой задаче",
  },
  en: {
    title: "Open project and start your first task in pair mode",
    subtitle:
      "C4 maps, ADRs, OpenSpec, and parallel waves are optional on Day 1 and unlock calmly as your project grows.",
    startAction: "Start first task",
  },
};

function getDay1BannerCopy() {
  const locale = getLocale();
  return DAY1_BANNER_COPY[locale] ?? DAY1_BANNER_COPY.en!;
}

function OnboardingDay1Banner({ onStartPair }: { onStartPair: () => void }) {
  const day1Copy = getDay1BannerCopy();
  return (
    <div
      data-onboarding-day1-banner="true"
      className="mb-4 flex flex-wrap items-center justify-between gap-2.5 rounded-xl border border-border/65 bg-surface-subtle/45 px-3.5 py-2.5"
    >
      <div className="flex min-w-0 flex-1 items-start gap-2">
        <Sparkles className="mt-0.5 size-3.5 shrink-0 text-success-fg" />
        <div className="min-w-0 space-y-0.5">
          <p className="text-[12px] font-medium leading-snug text-foreground">
            {day1Copy.title}
          </p>
          <p className="text-[11px] leading-snug text-muted-foreground">
            {day1Copy.subtitle}
          </p>
        </div>
      </div>
      <Button
        variant="secondary"
        size="xs"
        data-onboarding-start-pair="true"
        onClick={onStartPair}
        className="shrink-0"
      >
        <span>{day1Copy.startAction}</span>
        <ArrowRight className="size-3" />
      </Button>
    </div>
  );
}

export function OnboardingView(props: OnboardingViewProps) {
  const t = useT();
  const { status, isFetching, initialStep = "appearance" } = props;
  const [activeStep, setActiveStep] = React.useState<OnboardingStepId>(initialStep);
  const bodyRef = React.useRef<HTMLDivElement | null>(null);
  const quickstartActions = React.useMemo(
    () => ({ onStartPairMode: props.onClose }),
    [props.onClose],
  );

  const activeStepIndex = ONBOARDING_STEPS.findIndex((step) => step.id === activeStep);

  const selectStep = React.useCallback((next: OnboardingStepId) => {
    setActiveStep(next);
    if (bodyRef.current) {
      bodyRef.current.scrollTop = 0;
    }
  }, []);

  const handleNextStep = React.useCallback(() => {
    const next = ONBOARDING_STEPS[Math.min(activeStepIndex + 1, ONBOARDING_STEPS.length - 1)];
    if (next) selectStep(next.id);
  }, [activeStepIndex, selectStep]);

  const statusBadge = !status
    ? null
    : status.repo.is_demo
      ? { variant: "info" as const, label: t("onboarding.statusDemo") }
      : status.ready
        ? { variant: "success" as const, label: t("onboarding.statusReady") }
        : { variant: "warning" as const, label: t("onboarding.statusNeedsSetup") };

  return (
    <div
      data-onboarding-view="true"
      data-onboarding-step={activeStep}
      className="flex max-h-[86vh] flex-col"
    >
      <DialogHeader className="shrink-0 border-b border-border/70 px-6 py-4 pr-12">
        <div className="flex flex-wrap items-center gap-2.5">
          <DialogTitle>{t("onboarding.title")}</DialogTitle>
          {statusBadge && (
            <Badge variant={statusBadge.variant} dot>
              {statusBadge.label}
            </Badge>
          )}
        </div>
        <DialogDescription className="mt-1 text-[12px] leading-snug text-muted-foreground">
          {t("onboarding.subtitle")}
        </DialogDescription>
      </DialogHeader>

      <div className="shrink-0 px-6 pt-3">
        <SegmentedTrack
          role="tablist"
          aria-label={t("onboarding.title")}
          className="grid h-8 w-full grid-cols-4"
        >
          {ONBOARDING_STEPS.map((step) => {
            const active = activeStep === step.id;
            const indicator = resolveStepIndicator(step.id, status, props.cliBridgeStatus);
            return (
              <SegmentedItem
                key={step.id}
                role="tab"
                aria-selected={active}
                active={active}
                data-onboarding-tab={step.id}
                onClick={() => selectStep(step.id)}
                className="h-7 min-w-0 px-2 text-[11.5px]"
              >
                <StepStatusGlyph state={indicator} />
                <span className="truncate">{t(step.labelKey)}</span>
              </SegmentedItem>
            );
          })}
        </SegmentedTrack>
      </div>

      <ScrollFade
        ref={bodyRef}
        fadeSize={20}
        role="tabpanel"
        data-onboarding-panel={activeStep}
        className="min-h-[340px] max-h-[58vh] flex-1 overflow-y-auto px-6 py-4"
      >
        {activeStep === "appearance" && (
          <OnboardingDay1Banner onStartPair={props.onClose} />
        )}
        <OnboardingQuickstartActionsContext.Provider value={quickstartActions}>
          <OnboardingStepPanelContent activeStep={activeStep} props={props} />
        </OnboardingQuickstartActionsContext.Provider>
      </ScrollFade>

      <OnboardingFooter
        status={status}
        isFetching={isFetching}
        dismissPending={props.dismissPending}
        activeStepIndex={activeStepIndex}
        onNextStep={handleNextStep}
        onToggleDismissRepo={props.onToggleDismissRepo}
        onRefresh={props.onRefresh}
        onClose={props.onClose}
      />
    </div>
  );
}

export interface OnboardingControllerProps {
  dataMode: DataMode;
  liveReady: boolean;
  themePreference: ThemePreference;
  activeThemePreset: ThemePreset;
  setThemePreference: (next: ThemePreference) => void;
  onOpenDemo: () => void;
  onOpenTask: (taskKey: string) => void;
  onRefreshDesk: () => void;
}

export function OnboardingController({
  dataMode,
  liveReady,
  themePreference,
  activeThemePreset,
  setThemePreference,
  onOpenDemo,
  onOpenTask,
  onRefreshDesk,
}: OnboardingControllerProps) {
  const enabled = dataMode === "live" && liveReady;
  const manualOpen = useOnboardingUIStore((s) => s.manualOpen);
  const autoClosedRepos = useOnboardingUIStore((s) => s.autoClosedRepos);
  const cliInstalling = useOnboardingUIStore((s) => s.cliInstalling);
  const cliBridgeStatus = useOnboardingUIStore((s) => s.cliBridgeStatus);

  const onboarding = useOnboarding({ enabled, onRefreshDesk });
  const autoOpen = shouldAutoShowOnboarding(onboarding.status, {
    dataMode,
    liveReady,
    autoClosedRepos,
  });
  const isOpen = manualOpen || autoOpen;
  const repoKey = onboardingRepoKey(onboarding.status);

  const handleClose = React.useCallback(() => {
    closeOnboardingModal(repoKey);
  }, [repoKey]);

  const handleToggleDismiss = React.useCallback(
    async (dismissed: boolean) => {
      await onboarding.setDismissed(dismissed);
      if (dismissed) {
        closeOnboardingModal(repoKey);
      }
    },
    [onboarding, repoKey],
  );

  const handleOpenDemo = React.useCallback(() => {
    closeOnboardingModal(repoKey);
    onOpenDemo();
  }, [onOpenDemo, repoKey]);

  const handleOpenTask = React.useCallback(
    (taskKey: string) => {
      closeOnboardingModal(repoKey);
      onOpenTask(taskKey);
    },
    [onOpenTask, repoKey],
  );

  return (
    <Dialog
      open={isOpen}
      onOpenChange={(nextOpen) => {
        if (!nextOpen) handleClose();
      }}
    >
      <DialogContent className="w-[min(94vw,680px)] p-0 overflow-hidden">
        <OnboardingView
          status={onboarding.status}
          isLoading={onboarding.isLoading}
          isFetching={onboarding.isFetching}
          isError={onboarding.isError}
          themePreference={themePreference}
          activeThemePreset={activeThemePreset}
          setThemePreference={setThemePreference}
          controlLevel={onboarding.currentControlLevel}
          controlLevelDisabled={!enabled || onboarding.controlLevelBusy}
          onSelectControlLevel={(lvl) => void onboarding.setControlLevel(lvl)}
          hasMacosCLIBridge={hasMacosCLIInstallBridge()}
          cliInstalling={cliInstalling}
          cliBridgeStatus={cliBridgeStatus}
          onInstallMacosCLI={() => void requestMacosCLIInstall()}
          onSetupSkills={onboarding.setupSkills}
          setupSkillsPending={onboarding.setupSkillsPending}
          lastSkillsResult={onboarding.lastSkillsResult}
          dryRunPreview={onboarding.dryRunPreview}
          dryRunSignature={onboarding.dryRunSignature}
          lastInitApplied={onboarding.lastInitApplied}
          initRepoPending={onboarding.initRepoPending}
          onPreviewInit={onboarding.previewInitRepo}
          onApplyInit={onboarding.applyInitRepo}
          onInvalidateDryRun={onboarding.invalidateDryRun}
          preparePending={onboarding.preparePending}
          lastPrepareResult={onboarding.lastPrepareResult}
          onPrepareProject={() => onboarding.prepareProject()}
          dismissPending={onboarding.dismissPending}
          onToggleDismissRepo={handleToggleDismiss}
          onRefresh={() => void onboarding.refresh()}
          onOpenDemo={handleOpenDemo}
          onOpenTask={handleOpenTask}
          onClose={handleClose}
        />
      </DialogContent>
    </Dialog>
  );
}
