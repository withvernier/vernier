import { useQueryClient } from "@tanstack/react-query";
import { ArrowRight, RefreshCw, Sparkles, X } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import {
  getGetOnboardingStatusQueryKey,
  useGetOnboardingStatus,
  usePostOnboardingSetupSkills,
} from "@/api/generated/desk";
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
import { useT } from "@/lib/i18n";
import { ScrollFade } from "@/lib/use-scroll-fade";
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
  shouldShowSkillsDriftChip,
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

export function OnboardingView(props: OnboardingViewProps) {
  const t = useT();
  const { status, isFetching, initialStep = "appearance" } = props;
  const [activeStep, setActiveStep] = React.useState<OnboardingStepId>(initialStep);
  const bodyRef = React.useRef<HTMLDivElement | null>(null);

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
        <OnboardingStepPanelContent activeStep={activeStep} props={props} />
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

export function OnboardingSkillsDriftChip({ enabled }: { enabled: boolean }) {
  const t = useT();
  const queryClient = useQueryClient();
  const statusQueryKey = React.useMemo(() => getGetOnboardingStatusQueryKey(), []);
  const dismissed = useOnboardingUIStore((s) => s.skillsChipDismissed);
  const dismissChip = useOnboardingUIStore((s) => s.dismissSkillsChip);
  const resetChip = useOnboardingUIStore((s) => s.resetSkillsChip);

  const statusQuery = useGetOnboardingStatus({
    query: {
      enabled,
      staleTime: 15_000,
      refetchOnWindowFocus: false,
      retry: false,
    },
  });

  const syncMutation = usePostOnboardingSetupSkills({
    mutation: {
      onSuccess: (res) => {
        queryClient.setQueryData(statusQueryKey, res.status);
        if (!res.status.skills.skills_drifted) {
          resetChip();
        }
        toast.success(
          t("onboarding.setupSkillsDone", {
            written: res.written_count,
            action: res.runners_action,
          }),
        );
      },
      onError: () => {
        toast.error(t("onboarding.loadError"));
      },
    },
  });

  if (!enabled || !shouldShowSkillsDriftChip(statusQuery.data, dismissed)) {
    return null;
  }

  return (
    <div
      data-onboarding-skills-drift-chip="true"
      className="desk-glass-island pointer-events-auto inline-flex h-[32px] shrink-0 items-center gap-1.5 rounded-xl border border-warning-border/80 bg-warning-bg/75 px-2 text-[11px] text-warning-fg"
    >
      <Sparkles className="size-3 shrink-0" />
      <span className="hidden lg:inline font-medium">{t("onboarding.skillsDriftChip")}</span>
      <button
        type="button"
        disabled={syncMutation.isPending}
        data-onboarding-skills-drift-sync="true"
        onClick={() =>
          syncMutation.mutate({ data: { force: true, seed_runners: false } })
        }
        className="rounded-md bg-surface/85 px-1.5 py-0.5 text-[10.5px] font-semibold text-foreground hover:bg-surface transition-colors cursor-pointer disabled:opacity-60"
      >
        {syncMutation.isPending
          ? t("onboarding.skillsDriftSyncing")
          : t("onboarding.skillsDriftAction")}
      </button>
      <button
        type="button"
        aria-label={t("onboarding.skillsDriftDismissAria")}
        data-onboarding-skills-drift-dismiss="true"
        onClick={dismissChip}
        className="rounded p-0.5 text-warning-fg/80 hover:text-warning-fg transition-colors cursor-pointer"
      >
        <X className="size-3" />
      </button>
    </div>
  );
}
