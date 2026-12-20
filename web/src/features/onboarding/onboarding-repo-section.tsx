import { Check, CheckCircle2, Eye, FolderGit2, Play } from "lucide-react";
import * as React from "react";
import type {
  OnboardingInitAction,
  OnboardingInitRepoRequest,
  OnboardingInitRepoResponse,
  OnboardingStatusResponse,
} from "@/api/generated/model";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { DISCLOSURE_ROW_CLASS, DisclosureSection } from "@/components/ui/disclosure-section";
import { cn } from "@/lib/cn";
import { type MessageKey, useT } from "@/lib/i18n";
import { ScrollFade } from "@/lib/use-scroll-fade";

export type OnboardingInitMode = "local_only" | "tracked";

export interface OnboardingRepoSectionProps {
  status: OnboardingStatusResponse;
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
  defaultOpen?: boolean;
}

export function buildInitSignature(
  mode: OnboardingInitMode,
  bootstrapC4: boolean,
  includeGitHooks: boolean,
): string {
  return `${mode}:${bootstrapC4 ? "c4" : "noc4"}:${includeGitHooks ? "hooks" : "nohooks"}`;
}

function RepoReadinessRow({ status }: { status: OnboardingStatusResponse }) {
  const t = useT();
  const { repo } = status;
  const languages = repo.detected_languages ?? [];
  const checks: { key: string; labelKey: MessageKey; ok: boolean }[] = [
    { key: "vernier", labelKey: "onboarding.repoCheckVernier", ok: repo.has_vernier_dir },
    { key: "c4", labelKey: "onboarding.repoCheckC4", ok: repo.has_c4_architecture },
    { key: "adr", labelKey: "onboarding.repoCheckAdr", ok: repo.has_adrs },
    { key: "openspec", labelKey: "onboarding.repoCheckOpenSpec", ok: repo.has_openspec },
    { key: "hooks", labelKey: "onboarding.repoCheckHooks", ok: repo.has_hooks },
  ];

  return (
    <div className={cn(DISCLOSURE_ROW_CLASS, "space-y-2")} data-onboarding-repo-readiness="true">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="font-mono text-[12px] font-medium text-foreground">
          {repo.repo_name || "repository"}
        </span>
        <div className="flex flex-wrap items-center gap-1.5">
          {checks.map((item) => (
            <Badge
              key={item.key}
              variant={item.ok ? "success" : "neutral"}
              dot
              data-onboarding-repo-check={item.key}
            >
              {t(item.labelKey)}
            </Badge>
          ))}
        </div>
      </div>

      {languages.length > 0 && (
        <p className="text-[11.5px] text-muted-foreground">
          {t("onboarding.repoDetectedStack", {
            languages: languages.join(", "),
            components: repo.detected_components,
          })}
        </p>
      )}
    </div>
  );
}

function DryRunPreviewList({ preview }: { preview: OnboardingInitRepoResponse }) {
  const t = useT();
  const actions: OnboardingInitAction[] = preview.actions ?? [];
  const excluded = preview.excluded_paths ?? [];

  return (
    <div
      data-onboarding-dry-run-preview="true"
      className="space-y-2 rounded-lg bg-surface-subtle/40 p-2.5"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="text-[11.5px] font-semibold text-foreground">
          {t("onboarding.repoPreviewTitle", { count: actions.length })}
        </span>
        <Badge variant="info" mono>
          {preview.mode}
        </Badge>
      </div>

      {preview.gitignore_impact && (
        <p className="text-[11px] text-foreground-secondary">{preview.gitignore_impact}</p>
      )}

      {excluded.length > 0 && (
        <div className="text-[11px] text-muted-foreground">
          <span className="font-medium text-foreground-secondary">
            {t("onboarding.repoPreviewExcluded")}{" "}
          </span>
          <span className="font-mono">{excluded.join(", ")}</span>
        </div>
      )}

      {actions.length > 0 && (
        <ScrollFade fadeSize={16} className="max-h-44 divide-y divide-border-subtle/60 overflow-y-auto rounded-md bg-surface">
          {actions.map((item) => (
            <div
              key={`${item.path}-${item.action}`}
              data-onboarding-preview-action={item.path}
              className="flex flex-wrap items-center justify-between gap-2 px-2.5 py-1.5 text-[11px]"
            >
              <span className="font-mono text-foreground break-all">{item.path}</span>
              <span className="inline-flex items-center gap-1.5 shrink-0">
                <Badge variant="neutral" mono>
                  {item.action}
                </Badge>
                <Badge variant={item.tracked ? "info" : "success"}>
                  {item.tracked
                    ? t("onboarding.repoActionTracked")
                    : t("onboarding.repoActionLocal")}
                </Badge>
              </span>
            </div>
          ))}
        </ScrollFade>
      )}
    </div>
  );
}

function RepoModeSelector({
  mode,
  recommendedMode,
  isGitRepo,
  disabled,
  onChange,
}: {
  mode: OnboardingInitMode;
  recommendedMode: OnboardingInitMode;
  isGitRepo: boolean;
  disabled: boolean;
  onChange: (next: OnboardingInitMode) => void;
}) {
  const t = useT();
  const options: {
    id: OnboardingInitMode;
    titleKey: MessageKey;
    descKey: MessageKey;
    disabled: boolean;
  }[] = [
    {
      id: "local_only",
      titleKey: "onboarding.repoModeLocalTitle",
      descKey: "onboarding.repoModeLocalDesc",
      disabled: !isGitRepo,
    },
    {
      id: "tracked",
      titleKey: "onboarding.repoModeTrackedTitle",
      descKey: "onboarding.repoModeTrackedDesc",
      disabled: false,
    },
  ];

  return (
    <div
      role="radiogroup"
      aria-label={t("onboarding.repoModeLabel")}
      data-onboarding-init-mode={mode}
      className="divide-y divide-border-subtle/70 rounded-lg bg-surface-subtle/25"
    >
      {options.map((opt) => {
        const selected = mode === opt.id;
        return (
          <button
            key={opt.id}
            type="button"
            role="radio"
            aria-checked={selected}
            disabled={opt.disabled || disabled}
            data-onboarding-mode-option={opt.id}
            onClick={() => onChange(opt.id)}
            className={cn(
              "flex w-full items-start gap-2.5 px-3 py-2 text-left transition-colors cursor-pointer disabled:opacity-50 disabled:cursor-not-allowed",
              selected
                ? "bg-surface-subtle/85 text-foreground"
                : "text-foreground-secondary hover:bg-surface-subtle/40",
            )}
          >
            <span className="min-w-0 flex-1 space-y-0.5">
              <span className="flex flex-wrap items-center gap-1.5 text-[12px] font-medium text-foreground">
                <span>{t(opt.titleKey)}</span>
                {recommendedMode === opt.id && (
                  <Badge variant="info">{t("onboarding.repoRecommended")}</Badge>
                )}
              </span>
              <span className="block text-[11px] leading-snug text-muted-foreground">
                {t(opt.descKey)}
              </span>
            </span>
            <span className="mt-0.5 flex size-4 shrink-0 items-center justify-center">
              {selected && <Check className="size-3.5 text-foreground" />}
            </span>
          </button>
        );
      })}
    </div>
  );
}

function RepoInitOptions({
  bootstrapC4,
  includeGitHooks,
  isGitRepo,
  onToggleC4,
  onToggleHooks,
}: {
  bootstrapC4: boolean;
  includeGitHooks: boolean;
  isGitRepo: boolean;
  onToggleC4: (checked: boolean) => void;
  onToggleHooks: (checked: boolean) => void;
}) {
  const t = useT();
  return (
    <div className="space-y-1.5">
      <label className="flex items-center gap-2 text-[11.5px] text-foreground-secondary cursor-pointer select-none">
        <input
          type="checkbox"
          checked={bootstrapC4}
          onChange={(e) => onToggleC4(e.target.checked)}
          className="size-3.5 rounded accent-foreground"
        />
        <span>{t("onboarding.repoOptionBootstrapC4")}</span>
      </label>
      <label className="flex items-center gap-2 text-[11.5px] text-foreground-secondary cursor-pointer select-none">
        <input
          type="checkbox"
          checked={includeGitHooks}
          disabled={!isGitRepo}
          onChange={(e) => onToggleHooks(e.target.checked)}
          className="size-3.5 rounded accent-foreground"
        />
        <span>{t("onboarding.repoOptionGitHooks")}</span>
      </label>
    </div>
  );
}

function RepoInitActions({
  initRepoPending,
  hasMatchingPreview,
  dryRunPreview,
  lastInitApplied,
  onPreview,
  onApply,
}: {
  initRepoPending: boolean;
  hasMatchingPreview: boolean;
  dryRunPreview: OnboardingInitRepoResponse | null;
  lastInitApplied: OnboardingInitRepoResponse | null;
  onPreview: () => void;
  onApply: () => void;
}) {
  const t = useT();
  return (
    <>
      <div className="flex flex-wrap items-center gap-2">
        <Button
          variant="secondary"
          size="xs"
          disabled={initRepoPending}
          data-onboarding-dry-run="true"
          onClick={onPreview}
        >
          <Eye className="size-3" />
          {initRepoPending && !hasMatchingPreview
            ? t("onboarding.repoPreviewRunning")
            : t("onboarding.repoPreviewBtn")}
        </Button>

        <Button
          variant="primary"
          size="xs"
          disabled={initRepoPending || !hasMatchingPreview}
          data-onboarding-apply-init="true"
          onClick={onApply}
        >
          <Play className="size-3" />
          {initRepoPending && hasMatchingPreview
            ? t("onboarding.repoApplyRunning")
            : t("onboarding.repoApplyBtn")}
        </Button>
      </div>

      {!hasMatchingPreview && (
        <p className="text-[11px] text-muted-foreground">
          {t("onboarding.repoApplyRequiresPreview")}
        </p>
      )}

      {hasMatchingPreview && dryRunPreview && (
        <DryRunPreviewList preview={dryRunPreview} />
      )}

      {lastInitApplied && !lastInitApplied.dry_run && (
        <p
          data-onboarding-init-applied="true"
          className="inline-flex items-center gap-1.5 text-[11.5px] text-success-fg"
        >
          <CheckCircle2 className="size-3.5 shrink-0" />
          {t("onboarding.repoAppliedSummary", {
            created: (lastInitApplied.created_files ?? []).length,
            updated: (lastInitApplied.updated_files ?? []).length,
          })}
        </p>
      )}
    </>
  );
}

export function OnboardingRepoSection({
  status,
  dryRunPreview,
  dryRunSignature,
  lastInitApplied,
  initRepoPending,
  onPreviewInit,
  onApplyInit,
  onInvalidateDryRun,
  defaultOpen = true,
}: OnboardingRepoSectionProps) {
  const t = useT();
  const { repo } = status;
  const recommendedMode: OnboardingInitMode =
    repo.recommended_mode === "tracked" || !repo.is_git_repo ? "tracked" : "local_only";

  const [mode, setMode] = React.useState<OnboardingInitMode>(recommendedMode);
  const [bootstrapC4, setBootstrapC4] = React.useState(true);
  const [includeGitHooks, setIncludeGitHooks] = React.useState(false);

  const currentSignature = buildInitSignature(mode, bootstrapC4, includeGitHooks);
  const hasMatchingPreview = Boolean(
    dryRunPreview && dryRunPreview.dry_run && dryRunSignature === currentSignature,
  );

  const handlePreview = () => {
    void onPreviewInit(
      { mode, bootstrap_c4: bootstrapC4, include_git_hooks: includeGitHooks },
      currentSignature,
    );
  };

  const handleApply = () => {
    if (!hasMatchingPreview) return;
    void onApplyInit({
      mode,
      bootstrap_c4: bootstrapC4,
      include_git_hooks: includeGitHooks,
    });
  };

  return (
    <DisclosureSection
      title={t("onboarding.stepRepoTitle")}
      icon={<FolderGit2 className="size-3.5" />}
      badge={
        <Badge variant={repo.repo_initialized ? "success" : "warning"} dot>
          {repo.repo_initialized
            ? t("onboarding.repoInitialized")
            : t("onboarding.repoBare")}
        </Badge>
      }
      tone={repo.repo_initialized || repo.is_demo ? "default" : "info"}
      defaultOpen={defaultOpen}
      testId="onboarding-repo-section"
    >
      <RepoReadinessRow status={status} />

      {repo.is_demo ? (
        <div className={cn(DISCLOSURE_ROW_CLASS, "text-[11.5px] text-muted-foreground")}>
          {t("onboarding.repoDemoNote")}
        </div>
      ) : (
        <div className={cn(DISCLOSURE_ROW_CLASS, "space-y-3")}>
          {!repo.is_git_repo && (
            <p className="text-[11.5px] text-warning-fg">{t("onboarding.repoNotGitNote")}</p>
          )}

          <RepoModeSelector
            mode={mode}
            recommendedMode={recommendedMode}
            isGitRepo={repo.is_git_repo}
            disabled={initRepoPending}
            onChange={(next) => {
              setMode(next);
              onInvalidateDryRun();
            }}
          />

          <RepoInitOptions
            bootstrapC4={bootstrapC4}
            includeGitHooks={includeGitHooks}
            isGitRepo={repo.is_git_repo}
            onToggleC4={(checked) => {
              setBootstrapC4(checked);
              onInvalidateDryRun();
            }}
            onToggleHooks={(checked) => {
              setIncludeGitHooks(checked);
              onInvalidateDryRun();
            }}
          />

          <RepoInitActions
            initRepoPending={initRepoPending}
            hasMatchingPreview={hasMatchingPreview}
            dryRunPreview={dryRunPreview}
            lastInitApplied={lastInitApplied}
            onPreview={handlePreview}
            onApply={handleApply}
          />
        </div>
      )}
    </DisclosureSection>
  );
}
