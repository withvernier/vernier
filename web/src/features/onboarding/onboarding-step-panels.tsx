import { Check, Loader2 } from "lucide-react";
import type { OnboardingStatusResponse } from "@/api/generated/model";
import { type MessageKey, useT } from "@/lib/i18n";
import type { OnboardingStepId, OnboardingViewProps } from "./onboarding-dialog";
import { OnboardingEnvironmentSection } from "./onboarding-environment-section";
import { OnboardingPreferencesSection } from "./onboarding-preferences-section";
import { OnboardingQuickstartSection } from "./onboarding-quickstart-section";
import { OnboardingRepoSection } from "./onboarding-repo-section";
import type { MacosCLIInstallBridgeStatus } from "./onboarding-store";

export const ONBOARDING_STEPS: readonly {
  id: OnboardingStepId;
  labelKey: MessageKey;
}[] = [
  { id: "appearance", labelKey: "onboarding.tabAppearance" },
  { id: "environment", labelKey: "onboarding.tabEnvironment" },
  { id: "repo", labelKey: "onboarding.tabRepo" },
  { id: "quickstart", labelKey: "onboarding.tabQuickstart" },
];

type StepIndicatorState = "done" | "attention" | "neutral";

export function resolveStepIndicator(
  stepId: OnboardingStepId,
  status: OnboardingStatusResponse | null,
  cliBridgeStatus: MacosCLIInstallBridgeStatus | null,
): StepIndicatorState {
  if (stepId === "appearance") return "done";
  if (!status) return "neutral";
  if (stepId === "environment") {
    const cliOk = status.cli.cli_in_path || Boolean(cliBridgeStatus?.installed);
    const skillsOk =
      status.skills.skills_installed && !status.skills.skills_drifted;
    return cliOk && skillsOk ? "done" : "attention";
  }
  if (stepId === "repo") {
    return status.repo.repo_initialized || status.repo.is_demo
      ? "done"
      : "attention";
  }
  return status.prepare_task.exists ? "done" : "neutral";
}

export function StepStatusGlyph({ state }: { state: StepIndicatorState }) {
  if (state === "done") {
    return (
      <Check aria-hidden="true" className="size-3 shrink-0 text-success-fg" />
    );
  }
  if (state === "attention") {
    return (
      <span
        aria-hidden="true"
        className="size-1.5 shrink-0 rounded-full bg-warning-fg"
      />
    );
  }
  return (
    <span
      aria-hidden="true"
      className="size-1.5 shrink-0 rounded-full bg-muted-foreground/45"
    />
  );
}

function StepEmptyState({ isLoading }: { isLoading: boolean }) {
  const t = useT();
  return (
    <div className="flex min-h-[220px] flex-col items-center justify-center gap-2 rounded-xl border border-border/60 bg-surface-subtle/35 px-4 py-6 text-center text-[12px] text-muted-foreground">
      {isLoading ? (
        <Loader2 className="size-4 animate-spin text-muted-foreground" />
      ) : (
        <span>{t("onboarding.statusPendingLoad")}</span>
      )}
    </div>
  );
}

export function OnboardingStepPanelContent({
  activeStep,
  props,
}: {
  activeStep: OnboardingStepId;
  props: OnboardingViewProps;
}) {
  const t = useT();
  const { status, isError } = props;

  return (
    <>
      {isError && !status && activeStep !== "appearance" && (
        <div className="mb-4 rounded-xl border border-danger-border bg-danger-bg px-3.5 py-2.5 text-[12px] text-danger-fg">
          {t("onboarding.loadError")}
        </div>
      )}

      {activeStep === "appearance" && (
        <OnboardingPreferencesSection
          themePreference={props.themePreference}
          activeThemePreset={props.activeThemePreset}
          setThemePreference={props.setThemePreference}
          controlLevel={props.controlLevel}
          controlLevelDisabled={props.controlLevelDisabled}
          onSelectControlLevel={props.onSelectControlLevel}
        />
      )}

      {activeStep === "environment" &&
        (status ? (
          <OnboardingEnvironmentSection
            status={status}
            hasMacosCLIBridge={props.hasMacosCLIBridge}
            cliInstalling={props.cliInstalling}
            cliBridgeStatus={props.cliBridgeStatus}
            onInstallMacosCLI={props.onInstallMacosCLI}
            onSetupSkills={props.onSetupSkills}
            setupSkillsPending={props.setupSkillsPending}
            lastSkillsResult={props.lastSkillsResult}
          />
        ) : (
          <StepEmptyState isLoading={props.isLoading} />
        ))}

      {activeStep === "repo" &&
        (status ? (
          <OnboardingRepoSection
            status={status}
            dryRunPreview={props.dryRunPreview}
            dryRunSignature={props.dryRunSignature}
            lastInitApplied={props.lastInitApplied}
            initRepoPending={props.initRepoPending}
            onPreviewInit={props.onPreviewInit}
            onApplyInit={props.onApplyInit}
            onInvalidateDryRun={props.onInvalidateDryRun}
          />
        ) : (
          <StepEmptyState isLoading={props.isLoading} />
        ))}

      {activeStep === "quickstart" &&
        (status ? (
          <OnboardingQuickstartSection
            status={status}
            preparePending={props.preparePending}
            lastPrepareResult={props.lastPrepareResult}
            onPrepareProject={props.onPrepareProject}
            onOpenDemo={props.onOpenDemo}
            onOpenTask={props.onOpenTask}
          />
        ) : (
          <StepEmptyState isLoading={props.isLoading} />
        ))}
    </>
  );
}
