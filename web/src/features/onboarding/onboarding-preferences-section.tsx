import { Check, Globe, Monitor, Palette, ShieldCheck } from "lucide-react";
import * as React from "react";
import {
  DARK_THEME_PRESETS,
  LIGHT_THEME_PRESETS,
  type ThemePreference,
  type ThemePreset,
} from "@/app/theme";
import { Badge } from "@/components/ui/badge";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
import {
  type CoordinatorAutonomyStatus,
  type CoordinatorAutonomyUpdateRequest,
  resolveEffectiveAutonomyAxes,
} from "@/features/coordinator/autonomy-api";
import {
  AUTO_STAGE_DOT_CLASS,
  AUTO_STAGE_ORDER,
  AUTONOMY_PRESETS,
  type AutonomyPresetId,
  type AutoStage,
  axesToControlLevel,
  buildPresetUpdateRequest,
  controlLevelToAxes,
  getAutonomyAxesCopy,
  MAX_AUTO_RISK_DOT_CLASS,
  MAX_AUTO_RISK_ORDER,
  type MaxAutoRisk,
  matchAutonomyPreset,
} from "@/features/coordinator/autonomy-axes-copy";
import { cn } from "@/lib/cn";
import {
  BUNDLED_LOCALES,
  getLocale,
  type Locale,
  type MessageKey,
  useLocale,
  useT,
} from "@/lib/i18n";
import type { OnboardingControlLevel } from "./use-onboarding";

export interface OnboardingPreferencesSectionProps {
  themePreference: ThemePreference;
  activeThemePreset: ThemePreset;
  setThemePreference: (next: ThemePreference) => void;
  controlLevel: OnboardingControlLevel;
  controlLevelDisabled?: boolean;
  onSelectControlLevel: (level: OnboardingControlLevel) => void;
  autonomy?: CoordinatorAutonomyStatus | null;
  onUpdateAutonomy?: (req: CoordinatorAutonomyUpdateRequest) => Promise<unknown> | void;
  defaultOpen?: boolean;
}

function LanguageBlock() {
  const t = useT();
  const [locale, setLocale] = useLocale();
  return (
    <section className="space-y-2">
      <div className="flex items-center justify-between gap-2">
        <span className="inline-flex items-center gap-1.5 text-[12px] font-medium text-foreground">
          <Globe className="size-3.5 text-muted-foreground" />
          {t("onboarding.languageLabel")}
        </span>
        <span className="font-mono text-[10.5px] text-muted-foreground">
          {BUNDLED_LOCALES.length}
        </span>
      </div>
      <div
        role="radiogroup"
        aria-label={t("onboarding.languageLabel")}
        data-onboarding-locale-picker="true"
        className="grid grid-cols-3 gap-1.5"
      >
        {BUNDLED_LOCALES.map((item) => {
          const selected = locale === item.code;
          return (
            <button
              key={item.code}
              type="button"
              role="radio"
              aria-checked={selected}
              data-onboarding-locale={item.code}
              onClick={() => setLocale(item.code as Locale)}
              className={cn(
                "flex h-8 min-w-0 items-center justify-between gap-1.5 rounded-lg border px-2.5 text-[12px] transition-colors cursor-pointer outline-none",
                "focus-visible:ring-2 focus-visible:ring-[var(--ring)]",
                selected
                  ? "border-foreground/40 bg-surface-subtle font-medium text-foreground shadow-2xs"
                  : "border-border/60 bg-surface/80 text-foreground-secondary hover:bg-surface-subtle/60 hover:text-foreground",
              )}
            >
              <span className="truncate">{item.nativeName}</span>
              <span className="shrink-0 font-mono text-[10px] text-muted-foreground">
                {item.shortLabel}
              </span>
            </button>
          );
        })}
      </div>
    </section>
  );
}

function ThemeBlock({
  themePreference,
  setThemePreference,
}: {
  themePreference: ThemePreference;
  setThemePreference: (next: ThemePreference) => void;
}) {
  const t = useT();

  const renderPresetButton = (preset: ThemePreset) => {
    const selected = themePreference === preset.id;
    const label = t(`theme.preset.${preset.id}.label` as MessageKey);
    return (
      <button
        key={preset.id}
        type="button"
        role="radio"
        aria-checked={selected}
        data-onboarding-theme={preset.id}
        onClick={() => setThemePreference(preset.id)}
        className={cn(
          "inline-flex h-7 items-center gap-1.5 rounded-lg border px-2 text-[11px] transition-colors cursor-pointer outline-none",
          "focus-visible:ring-2 focus-visible:ring-[var(--ring)]",
          selected
            ? "border-foreground/45 bg-surface font-medium text-foreground shadow-2xs"
            : "border-border/60 bg-surface/65 text-foreground-secondary hover:bg-surface hover:text-foreground",
        )}
      >
        <span aria-hidden="true" className="inline-flex shrink-0 items-center gap-0.5">
          {preset.swatches.slice(0, 3).map((color, idx) => (
            <span
              key={idx}
              style={{ backgroundColor: color }}
              className="size-2 rounded-full ring-1 ring-black/15 dark:ring-white/15"
            />
          ))}
        </span>
        <span className="whitespace-nowrap">{label}</span>
      </button>
    );
  };

  return (
    <section className="space-y-2">
      <div className="flex items-center justify-between gap-2">
        <span className="inline-flex items-center gap-1.5 text-[12px] font-medium text-foreground">
          <Palette className="size-3.5 text-muted-foreground" />
          {t("onboarding.themeLabel")}
        </span>
        <button
          type="button"
          role="radio"
          aria-checked={themePreference === "system"}
          data-onboarding-theme="system"
          onClick={() => setThemePreference("system")}
          className={cn(
            "inline-flex h-7 items-center gap-1.5 rounded-lg border px-2.5 text-[11.5px] transition-colors cursor-pointer outline-none",
            "focus-visible:ring-2 focus-visible:ring-[var(--ring)]",
            themePreference === "system"
              ? "border-foreground/45 bg-surface-subtle font-medium text-foreground shadow-2xs"
              : "border-border/60 bg-surface text-foreground-secondary hover:bg-surface-subtle/60 hover:text-foreground",
          )}
        >
          <Monitor className="size-3" />
          {t("onboarding.themeSystem")}
        </button>
      </div>
      <div
        role="radiogroup"
        aria-label={t("onboarding.themeLabel")}
        data-onboarding-theme-picker="true"
        className="space-y-2 rounded-xl border border-border/60 bg-surface-subtle/35 p-2.5"
      >
        <div className="flex items-start gap-2">
          <span className="w-14 shrink-0 pt-1 text-[11px] font-medium text-muted-foreground">
            {t("onboarding.themeLightGroup")}
          </span>
          <div className="flex min-w-0 flex-1 flex-wrap gap-1.5">
            {LIGHT_THEME_PRESETS.map(renderPresetButton)}
          </div>
        </div>
        <div className="flex items-start gap-2 border-t border-border/45 pt-2">
          <span className="w-14 shrink-0 pt-1 text-[11px] font-medium text-muted-foreground">
            {t("onboarding.themeDarkGroup")}
          </span>
          <div className="flex min-w-0 flex-1 flex-wrap gap-1.5">
            {DARK_THEME_PRESETS.map(renderPresetButton)}
          </div>
        </div>
      </div>
    </section>
  );
}

function OnboardingPresetsList({
  controlLevel,
  activePreset,
  disabled,
  onSelectPreset,
}: {
  controlLevel: OnboardingControlLevel;
  activePreset: AutonomyPresetId | null;
  disabled?: boolean;
  onSelectPreset: (presetId: AutonomyPresetId) => void;
}) {
  const t = useT();
  const copy = getAutonomyAxesCopy(getLocale());
  return (
    <div
      role="radiogroup"
      aria-label={t("onboarding.controlLevelLabel")}
      data-onboarding-control-level={controlLevel}
      data-onboarding-autonomy-presets="true"
      className="divide-y divide-border/50 overflow-hidden rounded-xl border border-border/60 bg-surface-subtle/35"
    >
      {AUTONOMY_PRESETS.map((preset) => {
        const active = activePreset === preset.id;
        const text = copy.presets[preset.id];
        const isDefault = preset.id === "at_desk";
        return (
          <button
            key={preset.id}
            type="button"
            role="radio"
            aria-checked={active}
            disabled={disabled}
            data-onboarding-preset={preset.id}
            data-onboarding-preset-default={isDefault ? "true" : undefined}
            onClick={() => onSelectPreset(preset.id)}
            className={cn(
              "flex w-full items-start gap-3 px-3.5 py-2.5 text-left transition-colors cursor-pointer outline-none",
              "focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-[var(--ring)]",
              "disabled:opacity-60 disabled:cursor-not-allowed",
              active
                ? "bg-surface text-foreground"
                : "bg-transparent text-foreground-secondary hover:bg-surface/65",
            )}
          >
            <span className={cn("mt-1.5 size-2 shrink-0 rounded-full", preset.dotClass)} />
            <span className="min-w-0 flex-1 space-y-0.5">
              <span className="flex flex-wrap items-center gap-1.5">
                <span className="text-[12px] font-medium leading-tight text-foreground">
                  {text.label}
                </span>
                {isDefault && (
                  <Badge variant="info" className="h-4 px-1.5 py-0 text-[10px]">
                    {copy.defaultBadge}
                  </Badge>
                )}
                <span className="font-mono text-[10.5px] text-muted-foreground">
                  {copy.stages[preset.autoStage].label} · {copy.risks[preset.maxAutoRisk].label}
                </span>
              </span>
              <span className="block text-[11px] leading-snug text-muted-foreground">
                {text.summary}
              </span>
            </span>
            <span className="mt-0.5 flex size-4 shrink-0 items-center justify-center">
              {active && <Check className="size-3.5 text-foreground" />}
            </span>
          </button>
        );
      })}
    </div>
  );
}

function OnboardingAxesPicker({
  activeStage,
  activeRisk,
  disabled,
  onSelectStage,
  onSelectRisk,
}: {
  activeStage: AutoStage;
  activeRisk: MaxAutoRisk;
  disabled?: boolean;
  onSelectStage: (stage: AutoStage) => void;
  onSelectRisk: (risk: MaxAutoRisk) => void;
}) {
  const copy = getAutonomyAxesCopy(getLocale());
  return (
    <div
      data-onboarding-autonomy-axes="true"
      className="space-y-2 rounded-xl border border-border/60 bg-surface-subtle/25 p-3"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="text-[11px] font-medium text-foreground-secondary">
          {copy.stageAxisLabel}
        </span>
        <SegmentedTrack
          role="radiogroup"
          aria-label={copy.stageAxisLabel}
          data-onboarding-axis="stage"
        >
          {AUTO_STAGE_ORDER.map((stage) => {
            const active = activeStage === stage;
            return (
              <SegmentedItem
                key={stage}
                active={active}
                role="radio"
                aria-checked={active}
                disabled={disabled}
                data-onboarding-auto-stage={stage}
                onClick={() => onSelectStage(stage)}
                className="px-2 text-[11px]"
              >
                <span className={cn("size-1.5 shrink-0 rounded-full", AUTO_STAGE_DOT_CLASS[stage])} />
                <span>{copy.stages[stage].label}</span>
              </SegmentedItem>
            );
          })}
        </SegmentedTrack>
      </div>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="text-[11px] font-medium text-foreground-secondary">
          {copy.riskAxisLabel}
        </span>
        <SegmentedTrack
          role="radiogroup"
          aria-label={copy.riskAxisLabel}
          data-onboarding-axis="risk"
        >
          {MAX_AUTO_RISK_ORDER.map((risk) => {
            const active = activeRisk === risk;
            return (
              <SegmentedItem
                key={risk}
                active={active}
                role="radio"
                aria-checked={active}
                disabled={disabled}
                data-onboarding-max-risk={risk}
                onClick={() => onSelectRisk(risk)}
                className="px-2 text-[11px]"
              >
                <span
                  className={cn("size-1.5 shrink-0 rounded-full", MAX_AUTO_RISK_DOT_CLASS[risk])}
                />
                <span>{copy.risks[risk].label}</span>
              </SegmentedItem>
            );
          })}
        </SegmentedTrack>
      </div>
    </div>
  );
}

function ControlLevelBlock({
  controlLevel,
  autonomy,
  disabled,
  onSelectControlLevel,
  onUpdateAutonomy,
}: {
  controlLevel: OnboardingControlLevel;
  autonomy?: CoordinatorAutonomyStatus | null;
  disabled?: boolean;
  onSelectControlLevel: (level: OnboardingControlLevel) => void;
  onUpdateAutonomy?: (req: CoordinatorAutonomyUpdateRequest) => Promise<unknown> | void;
}) {
  const t = useT();
  const derivedAxes = React.useMemo(() => {
    if (autonomy) return resolveEffectiveAutonomyAxes(autonomy);
    return {
      ...controlLevelToAxes(controlLevel),
      mergeTargetMode: "main" as const,
      hedwigPolicy: "pause" as const,
      leaseUntil: null,
      leaseExpired: false,
    };
  }, [autonomy, controlLevel]);

  const [localOverride, setLocalOverride] = React.useState<{
    autoStage: AutoStage;
    maxAutoRisk: MaxAutoRisk;
    presetId: AutonomyPresetId | null;
  } | null>(null);

  const activeStage = autonomy ? derivedAxes.autoStage : (localOverride?.autoStage ?? derivedAxes.autoStage);
  const activeRisk = autonomy ? derivedAxes.maxAutoRisk : (localOverride?.maxAutoRisk ?? derivedAxes.maxAutoRisk);
  const activePreset = autonomy
    ? matchAutonomyPreset(derivedAxes)
    : (localOverride?.presetId ?? matchAutonomyPreset(derivedAxes));

  const handleSelectPreset = (presetId: AutonomyPresetId) => {
    const spec = AUTONOMY_PRESETS.find((p) => p.id === presetId) ?? AUTONOMY_PRESETS[1];
    setLocalOverride({ autoStage: spec.autoStage, maxAutoRisk: spec.maxAutoRisk, presetId });
    if (onUpdateAutonomy) void onUpdateAutonomy(buildPresetUpdateRequest(presetId));
    else onSelectControlLevel(axesToControlLevel(spec.autoStage, spec.maxAutoRisk));
  };

  const handleSelectStage = (stage: AutoStage) => {
    setLocalOverride({ autoStage: stage, maxAutoRisk: activeRisk, presetId: null });
    if (onUpdateAutonomy) void onUpdateAutonomy({ auto_stage: stage });
    else onSelectControlLevel(axesToControlLevel(stage, activeRisk));
  };

  const handleSelectRisk = (risk: MaxAutoRisk) => {
    setLocalOverride({ autoStage: activeStage, maxAutoRisk: risk, presetId: null });
    if (onUpdateAutonomy) void onUpdateAutonomy({ max_auto_risk: risk });
    else onSelectControlLevel(axesToControlLevel(activeStage, risk));
  };

  return (
    <section className="space-y-2.5">
      <div className="space-y-0.5">
        <div className="flex items-center gap-1.5 text-[12px] font-medium text-foreground">
          <ShieldCheck className="size-3.5 text-muted-foreground" />
          <span>{t("onboarding.controlLevelLabel")}</span>
        </div>
        <p className="text-[11.5px] leading-snug text-muted-foreground">
          {t("onboarding.controlLevelHint")}
        </p>
      </div>
      <OnboardingPresetsList
        controlLevel={controlLevel}
        activePreset={activePreset}
        disabled={disabled}
        onSelectPreset={handleSelectPreset}
      />
      <OnboardingAxesPicker
        activeStage={activeStage}
        activeRisk={activeRisk}
        disabled={disabled}
        onSelectStage={handleSelectStage}
        onSelectRisk={handleSelectRisk}
      />
      <div
        data-onboarding-a0-mandatory="true"
        className="flex items-start gap-2 rounded-xl border border-border/60 bg-surface-subtle/25 px-3.5 py-2.5 text-[11.5px] text-muted-foreground"
      >
        <ShieldCheck className="mt-0.5 size-3.5 shrink-0 text-success-fg" />
        <div className="space-y-0.5 leading-snug">
          <div className="font-medium text-foreground">
            {t("onboarding.controlLevelA0MandatoryTitle")}
          </div>
          <div>{t("onboarding.controlLevelA0MandatoryDesc")}</div>
        </div>
      </div>
    </section>
  );
}

export function OnboardingPreferencesSection({
  themePreference,
  setThemePreference,
  controlLevel,
  controlLevelDisabled,
  onSelectControlLevel,
  autonomy,
  onUpdateAutonomy,
}: OnboardingPreferencesSectionProps) {
  return (
    <div data-testid="onboarding-preferences-section" className="space-y-4">
      <LanguageBlock />
      <ThemeBlock
        themePreference={themePreference}
        setThemePreference={setThemePreference}
      />
      <ControlLevelBlock
        controlLevel={controlLevel}
        autonomy={autonomy}
        disabled={controlLevelDisabled}
        onSelectControlLevel={onSelectControlLevel}
        onUpdateAutonomy={onUpdateAutonomy}
      />
    </div>
  );
}
