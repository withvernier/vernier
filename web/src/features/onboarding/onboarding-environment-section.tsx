import { CheckCircle2, Cpu, Download, RefreshCw, Terminal, Wrench } from "lucide-react";
import * as React from "react";
import type {
  OnboardingRunnerItem,
  OnboardingSetupSkillsRequest,
  OnboardingSetupSkillsResponse,
  OnboardingStatusResponse,
} from "@/api/generated/model";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { CopyChip } from "@/components/ui/copy-chip";
import { DISCLOSURE_ROW_CLASS, DisclosureSection } from "@/components/ui/disclosure-section";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import type { MacosCLIInstallBridgeStatus } from "./onboarding-store";

export interface OnboardingEnvironmentSectionProps {
  status: OnboardingStatusResponse;
  hasMacosCLIBridge: boolean;
  cliInstalling: boolean;
  cliBridgeStatus: MacosCLIInstallBridgeStatus | null;
  onInstallMacosCLI: () => void;
  onSetupSkills: (req: OnboardingSetupSkillsRequest) => Promise<unknown> | void;
  setupSkillsPending: boolean;
  lastSkillsResult: OnboardingSetupSkillsResponse | null;
  defaultOpen?: boolean;
}

function CLIRow({
  status,
  hasMacosCLIBridge,
  cliInstalling,
  cliBridgeStatus,
  onInstallMacosCLI,
}: Pick<
  OnboardingEnvironmentSectionProps,
  "status" | "hasMacosCLIBridge" | "cliInstalling" | "cliBridgeStatus" | "onInstallMacosCLI"
>) {
  const t = useT();
  const cliReady = status.cli.cli_in_path || Boolean(cliBridgeStatus?.installed);
  const resolvedPath = status.cli.cli_path || cliBridgeStatus?.cli_path || "";

  return (
    <div className={cn(DISCLOSURE_ROW_CLASS, "space-y-2")} data-onboarding-cli-row="true">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="inline-flex items-center gap-1.5 text-[12px] font-medium text-foreground">
          <Terminal className="size-3.5 text-muted-foreground" />
          {t("onboarding.cliLabel")}
        </span>
        <Badge variant={cliReady ? "success" : "warning"} dot>
          {cliReady ? t("onboarding.cliInstalled") : t("onboarding.cliMissing")}
        </Badge>
      </div>

      {resolvedPath && (
        <div className="truncate font-mono text-[11px] text-muted-foreground">
          {resolvedPath}
        </div>
      )}

      {!cliReady && (
        <div className="flex flex-wrap items-center gap-2 pt-0.5">
          {hasMacosCLIBridge && (
            <Button
              variant="secondary"
              size="xs"
              disabled={cliInstalling}
              data-onboarding-install-cli="true"
              onClick={onInstallMacosCLI}
            >
              <Download className="size-3" />
              {cliInstalling
                ? t("onboarding.cliInstallingMac")
                : t("onboarding.cliInstallMacBtn")}
            </Button>
          )}
          <span className="text-[11px] text-muted-foreground">
            {t("onboarding.cliCommandHint")}
          </span>
          <CopyChip value="vrn setup --install-bin" />
        </div>
      )}

      {!cliReady && status.cli.install_hint && !hasMacosCLIBridge && (
        <p className="text-[11px] text-muted-foreground">{status.cli.install_hint}</p>
      )}

      {cliBridgeStatus?.action === "install" && (cliBridgeStatus.message || cliBridgeStatus.error) && (
        <p
          data-onboarding-cli-feedback={cliBridgeStatus.ok ? "ok" : "error"}
          className={cn(
            "text-[11px]",
            cliBridgeStatus.ok ? "text-success-fg" : "text-danger-fg",
          )}
        >
          {cliBridgeStatus.ok ? cliBridgeStatus.message : cliBridgeStatus.error}
        </p>
      )}
    </div>
  );
}

function RunnersRow({
  status,
  selectedProfile,
  onSelectProfile,
}: {
  status: OnboardingStatusResponse;
  selectedProfile: string;
  onSelectProfile: (profile: string) => void;
}) {
  const t = useT();
  const runners: OnboardingRunnerItem[] = status.runners.runners ?? [];
  const availableRunners = runners.filter((r) => r.available);

  return (
    <div className={cn(DISCLOSURE_ROW_CLASS, "space-y-2")} data-onboarding-runners-row="true">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="inline-flex items-center gap-1.5 text-[12px] font-medium text-foreground">
          <Cpu className="size-3.5 text-muted-foreground" />
          {t("onboarding.runnersLabel")}
        </span>
        <Badge variant={status.runners.detected_count > 0 ? "info" : "neutral"} mono>
          {t("onboarding.runnersCount", { count: status.runners.detected_count })}
        </Badge>
      </div>

      <p className="font-mono text-[11px] text-muted-foreground break-all">
        {status.runners.config_exists
          ? t("onboarding.runnersConfigExists", { path: status.runners.config_path })
          : t("onboarding.runnersConfigMissing", { path: status.runners.config_path })}
      </p>

      {runners.length > 0 && (
        <div className="divide-y divide-border-subtle/60 rounded-lg bg-surface-subtle/25">
          {runners.map((runner) => (
            <div
              key={runner.id}
              data-onboarding-runner={runner.id}
              className="flex flex-wrap items-center justify-between gap-2 px-2.5 py-1.5 text-[11.5px]"
            >
              <div className="flex min-w-0 items-center gap-2">
                <span className="font-medium text-foreground">{runner.label || runner.id}</span>
                <span className="font-mono text-[10.5px] text-muted-foreground">
                  {runner.binary}
                </span>
                {runner.version && (
                  <span className="truncate font-mono text-[10px] text-muted-foreground">
                    {runner.version}
                  </span>
                )}
              </div>
              <div className="flex items-center gap-1.5">
                {runner.default && (
                  <Badge variant="default">{t("onboarding.runnerDefault")}</Badge>
                )}
                <Badge variant={runner.available ? "success" : "neutral"} dot>
                  {runner.available
                    ? t("onboarding.runnerAvailable")
                    : t("onboarding.runnerMissing")}
                </Badge>
              </div>
            </div>
          ))}
        </div>
      )}

      {availableRunners.length > 0 && (
        <div className="flex flex-wrap items-center gap-2 pt-0.5">
          <label
            htmlFor="onboarding-default-runner"
            className="text-[11px] text-muted-foreground"
          >
            {t("onboarding.runnerDefaultSelectLabel")}
          </label>
          <select
            id="onboarding-default-runner"
            value={selectedProfile}
            onChange={(e) => onSelectProfile(e.target.value)}
            className="h-7 rounded-lg border border-border-subtle bg-surface px-2 text-[11.5px] text-foreground outline-none focus-visible:ring-2 focus-visible:ring-[var(--ring)]"
          >
            {availableRunners.map((r) => (
              <option key={r.id} value={r.id}>
                {r.label || r.id}
              </option>
            ))}
          </select>
        </div>
      )}
    </div>
  );
}

function SkillsRow({
  status,
  selectedProfile,
  onSetupSkills,
  setupSkillsPending,
  lastSkillsResult,
}: Pick<
  OnboardingEnvironmentSectionProps,
  "status" | "onSetupSkills" | "setupSkillsPending" | "lastSkillsResult"
> & {
  selectedProfile: string;
}) {
  const t = useT();
  const [forceOverwrite, setForceOverwrite] = React.useState(false);
  const tools = status.skills.tools ?? [];

  const skillsBadgeVariant =
    status.skills.status === "fresh"
      ? "success"
      : status.skills.status === "drifted"
        ? "warning"
        : "neutral";
  const skillsBadgeLabel =
    status.skills.status === "fresh"
      ? t("onboarding.skillsFresh")
      : status.skills.status === "drifted"
        ? t("onboarding.skillsDrifted")
        : t("onboarding.skillsMissing");

  const handleSync = () => {
    void onSetupSkills({
      force: forceOverwrite,
      seed_runners: true,
      ...(selectedProfile ? { default_profile: selectedProfile } : {}),
    });
  };

  return (
    <div className={cn(DISCLOSURE_ROW_CLASS, "space-y-2.5")} data-onboarding-skills-row="true">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="inline-flex items-center gap-1.5 text-[12px] font-medium text-foreground">
          <Wrench className="size-3.5 text-muted-foreground" />
          {t("onboarding.skillsLabel")}
        </span>
        <Badge variant={skillsBadgeVariant} dot>
          {skillsBadgeLabel}
        </Badge>
      </div>

      {tools.length > 0 && (
        <div className="flex flex-wrap gap-2">
          {tools.map((tool) => (
            <span
              key={tool.tool}
              data-onboarding-skill-tool={tool.tool}
              className="inline-flex items-center gap-1.5 rounded-md bg-surface-subtle/60 px-2 py-1 text-[11px] text-foreground-secondary"
            >
              <span className="font-mono font-medium text-foreground">{tool.tool}</span>
              <span className="text-muted-foreground">
                {t("onboarding.skillsToolSummary", {
                  fresh: tool.files_fresh,
                  total: tool.files_total,
                })}
              </span>
            </span>
          ))}
        </div>
      )}

      {status.skills.skills_drifted && (
        <label className="flex items-center gap-2 text-[11.5px] text-foreground-secondary cursor-pointer select-none">
          <input
            type="checkbox"
            checked={forceOverwrite}
            onChange={(e) => setForceOverwrite(e.target.checked)}
            className="size-3.5 rounded accent-foreground"
          />
          <span>{t("onboarding.skillsForceLabel")}</span>
        </label>
      )}

      <div className="flex flex-wrap items-center gap-2">
        <Button
          variant={status.skills.status === "fresh" ? "outline" : "primary"}
          size="xs"
          disabled={setupSkillsPending}
          data-onboarding-setup-skills="true"
          onClick={handleSync}
        >
          <RefreshCw className={cn("size-3", setupSkillsPending && "animate-spin")} />
          {setupSkillsPending
            ? t("onboarding.setupSkillsRunning")
            : t("onboarding.setupSkillsBtn")}
        </Button>
        {lastSkillsResult && (
          <span
            data-onboarding-skills-result="true"
            className="inline-flex items-center gap-1 text-[11px] text-success-fg"
          >
            <CheckCircle2 className="size-3.5 shrink-0" />
            {t("onboarding.setupSkillsDone", {
              written: lastSkillsResult.written_count,
              action: lastSkillsResult.runners_action,
            })}
          </span>
        )}
      </div>
    </div>
  );
}

export function OnboardingEnvironmentSection(props: OnboardingEnvironmentSectionProps) {
  const t = useT();
  const { status, defaultOpen = true } = props;
  const defaultChoice =
    status.runners.default_profile || status.runners.recommended_profile || "";
  const [selectedProfile, setSelectedProfile] = React.useState(defaultChoice);

  React.useEffect(() => {
    if (!selectedProfile && defaultChoice) {
      setSelectedProfile(defaultChoice);
    }
  }, [defaultChoice, selectedProfile]);

  const envReady = status.skills.skills_installed && !status.skills.skills_drifted;

  return (
    <DisclosureSection
      title={t("onboarding.stepEnvironmentTitle")}
      icon={<Wrench className="size-3.5" />}
      badge={
        <Badge variant={envReady ? "success" : "warning"} dot>
          {envReady ? t("onboarding.skillsFresh") : t("onboarding.statusNeedsSetup")}
        </Badge>
      }
      tone={envReady ? "default" : "warning"}
      defaultOpen={defaultOpen}
      testId="onboarding-environment-section"
    >
      <CLIRow
        status={status}
        hasMacosCLIBridge={props.hasMacosCLIBridge}
        cliInstalling={props.cliInstalling}
        cliBridgeStatus={props.cliBridgeStatus}
        onInstallMacosCLI={props.onInstallMacosCLI}
      />
      <RunnersRow
        status={status}
        selectedProfile={selectedProfile}
        onSelectProfile={setSelectedProfile}
      />
      <SkillsRow
        status={status}
        selectedProfile={selectedProfile}
        onSetupSkills={props.onSetupSkills}
        setupSkillsPending={props.setupSkillsPending}
        lastSkillsResult={props.lastSkillsResult}
      />
    </DisclosureSection>
  );
}
