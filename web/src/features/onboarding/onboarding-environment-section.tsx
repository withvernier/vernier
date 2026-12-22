import {
  CheckCircle2,
  ChevronDown,
  ChevronUp,
  Cpu,
  Download,
  RefreshCw,
  Terminal,
  Wrench,
} from "lucide-react";
import * as React from "react";
import { useServerCapabilitiesSnapshot } from "@/api/desk/capabilities";
import type {
  OnboardingRunnerItem,
  OnboardingSetupSkillsRequest,
  OnboardingSetupSkillsResponse,
  OnboardingStatusResponse,
} from "@/api/generated/model";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { CopyChip } from "@/components/ui/copy-chip";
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
  isRemote?: boolean;
}

const COMPACT_RUNNERS_LIMIT = 4;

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
    <div className="space-y-2 px-4 py-3.5" data-onboarding-cli-row="true">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="inline-flex items-center gap-2 text-[12.5px] font-medium text-foreground">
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
              size="sm"
              disabled={cliInstalling}
              data-onboarding-install-cli="true"
              onClick={onInstallMacosCLI}
            >
              <Download className="size-3.5" />
              {cliInstalling
                ? t("onboarding.cliInstallingMac")
                : t("onboarding.cliInstallMacBtn")}
            </Button>
          )}
          <span className="text-[11.5px] text-muted-foreground">
            {t("onboarding.cliCommandHint")}
          </span>
          <CopyChip value="vrn setup --install-bin" />
        </div>
      )}

      {!cliReady && status.cli.install_hint && !hasMacosCLIBridge && (
        <p className="text-[11.5px] text-muted-foreground">{status.cli.install_hint}</p>
      )}

      {cliBridgeStatus?.action === "install" && (cliBridgeStatus.message || cliBridgeStatus.error) && (
        <p
          data-onboarding-cli-feedback={cliBridgeStatus.ok ? "ok" : "error"}
          className={cn(
            "text-[11.5px]",
            cliBridgeStatus.ok ? "text-success-fg" : "text-danger-fg",
          )}
        >
          {cliBridgeStatus.ok ? cliBridgeStatus.message : cliBridgeStatus.error}
        </p>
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
    <div className="space-y-2.5 px-4 py-3.5" data-onboarding-skills-row="true">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="inline-flex items-center gap-2 text-[12.5px] font-medium text-foreground">
          <Wrench className="size-3.5 text-muted-foreground" />
          {t("onboarding.skillsLabel")}
        </span>
        <Badge variant={skillsBadgeVariant} dot>
          {skillsBadgeLabel}
        </Badge>
      </div>

      {tools.length > 0 && (
        <div className="flex flex-wrap gap-1.5">
          {tools.map((tool) => (
            <span
              key={tool.tool}
              data-onboarding-skill-tool={tool.tool}
              className="inline-flex items-center gap-1.5 rounded-md border border-border/50 bg-surface/80 px-2 py-0.5 text-[11px] text-foreground-secondary"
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

      <div className="flex flex-wrap items-center gap-2.5 pt-0.5">
        <Button
          variant={status.skills.status === "fresh" ? "outline" : "primary"}
          size="sm"
          disabled={setupSkillsPending}
          data-onboarding-setup-skills="true"
          onClick={handleSync}
        >
          <RefreshCw className={cn("size-3.5", setupSkillsPending && "animate-spin")} />
          {setupSkillsPending
            ? t("onboarding.setupSkillsRunning")
            : t("onboarding.setupSkillsBtn")}
        </Button>
        {lastSkillsResult && (
          <span
            data-onboarding-skills-result="true"
            className="inline-flex items-center gap-1.5 text-[11.5px] text-success-fg"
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

function RunnersRow({
  status,
  selectedProfile,
  onSelectProfile,
  isRemote = false,
}: {
  status: OnboardingStatusResponse;
  selectedProfile: string;
  onSelectProfile: (profile: string) => void;
  isRemote?: boolean;
}) {
  const t = useT();
  const [showAllRunners, setShowAllRunners] = React.useState(false);
  const runners: OnboardingRunnerItem[] = status.runners.runners ?? [];
  const availableRunners = runners.filter((r) => r.available);
  const canCollapse = runners.length > COMPACT_RUNNERS_LIMIT + 1;
  const visibleRunners =
    canCollapse && !showAllRunners ? runners.slice(0, COMPACT_RUNNERS_LIMIT) : runners;

  return (
    <div className="space-y-2.5 px-4 py-3.5" data-onboarding-runners-row="true">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="inline-flex items-center gap-2 text-[12.5px] font-medium text-foreground">
          <Cpu className="size-3.5 text-muted-foreground" />
          {t("onboarding.runnersLabel")}
        </span>
        <Badge variant={status.runners.detected_count > 0 ? "info" : "neutral"} mono>
          {t("onboarding.runnersCount", { count: status.runners.detected_count })}
        </Badge>
      </div>

      {!isRemote && (
        <p className="truncate font-mono text-[11px] text-muted-foreground">
          {status.runners.config_exists
            ? t("onboarding.runnersConfigExists", { path: status.runners.config_path })
            : t("onboarding.runnersConfigMissing", { path: status.runners.config_path })}
        </p>
      )}

      {availableRunners.length > 0 && (
        <div className="flex flex-wrap items-center justify-between gap-2">
          <label
            htmlFor="onboarding-default-runner"
            className="text-[11.5px] text-muted-foreground"
          >
            {t("onboarding.runnerDefaultSelectLabel")}
          </label>
          <select
            id="onboarding-default-runner"
            value={selectedProfile}
            onChange={(e) => onSelectProfile(e.target.value)}
            className="h-8 max-w-[260px] rounded-lg border border-border bg-surface px-2.5 text-[12px] text-foreground outline-none focus-visible:ring-2 focus-visible:ring-[var(--ring)]"
          >
            {availableRunners.map((r) => (
              <option key={r.id} value={r.id}>
                {r.label || r.id}
              </option>
            ))}
          </select>
        </div>
      )}

      {visibleRunners.length > 0 && (
        <div className="divide-y divide-border/40 border-t border-border/45 pt-1">
          {visibleRunners.map((runner) => (
            <div
              key={runner.id}
              data-onboarding-runner={runner.id}
              className="flex items-center justify-between gap-3 py-1.5 text-[12px]"
            >
              <div className="flex min-w-0 flex-1 items-center gap-2">
                <span className="truncate font-medium text-foreground">
                  {runner.label || runner.id}
                </span>
                <span className="shrink-0 font-mono text-[10.5px] text-muted-foreground">
                  {runner.binary}
                </span>
                {runner.version && (
                  <span className="hidden sm:inline truncate font-mono text-[10.5px] text-muted-foreground/80">
                    {runner.version}
                  </span>
                )}
              </div>
              <div className="flex shrink-0 items-center gap-1.5">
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

      {canCollapse && (
        <button
          type="button"
          onClick={() => setShowAllRunners((prev) => !prev)}
          className="inline-flex items-center gap-1 text-[11.5px] font-medium text-muted-foreground hover:text-foreground transition-colors cursor-pointer"
        >
          {showAllRunners ? (
            <>
              <ChevronUp className="size-3.5" />
              {t("onboarding.runnersShowLess")}
            </>
          ) : (
            <>
              <ChevronDown className="size-3.5" />
              {t("onboarding.runnersShowAll", { count: runners.length })}
            </>
          )}
        </button>
      )}
    </div>
  );
}

export function OnboardingEnvironmentSection(props: OnboardingEnvironmentSectionProps) {
  const { status } = props;
  const capabilities = useServerCapabilitiesSnapshot();
  const remoteMode =
    props.isRemote ??
    (capabilities.mode === "remote" || !capabilities.local_workspace_tools);
  const defaultChoice =
    status.runners.default_profile || status.runners.recommended_profile || "";
  const [selectedProfile, setSelectedProfile] = React.useState(defaultChoice);

  React.useEffect(() => {
    if (!selectedProfile && defaultChoice) {
      setSelectedProfile(defaultChoice);
    }
  }, [defaultChoice, selectedProfile]);

  return (
    <div
      data-testid="onboarding-environment-section"
      className="divide-y divide-border/50 overflow-hidden rounded-xl border border-border/60 bg-surface-subtle/35"
    >
      {remoteMode ? (
        <div
          data-onboarding-remote-env="true"
          className="px-4 py-3 text-[11.5px] text-muted-foreground"
        >
          Удалённый сервер Vernier: локальная установка CLI и системные пути хоста отключены в браузерном режиме.
        </div>
      ) : (
        <CLIRow
          status={status}
          hasMacosCLIBridge={props.hasMacosCLIBridge}
          cliInstalling={props.cliInstalling}
          cliBridgeStatus={props.cliBridgeStatus}
          onInstallMacosCLI={props.onInstallMacosCLI}
        />
      )}
      <SkillsRow
        status={status}
        selectedProfile={selectedProfile}
        onSetupSkills={props.onSetupSkills}
        setupSkillsPending={props.setupSkillsPending}
        lastSkillsResult={props.lastSkillsResult}
      />
      <RunnersRow
        status={status}
        selectedProfile={selectedProfile}
        onSelectProfile={setSelectedProfile}
        isRemote={remoteMode}
      />
    </div>
  );
}
