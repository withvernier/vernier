import { Check, Globe, Lock, Monitor, Palette, ShieldCheck } from "lucide-react";
import * as React from "react";
import {
  DARK_THEME_PRESETS,
  LIGHT_THEME_PRESETS,
  type ThemePreference,
  type ThemePreset,
} from "@/app/theme";
import { Badge } from "@/components/ui/badge";
import { DISCLOSURE_ROW_CLASS, DisclosureSection } from "@/components/ui/disclosure-section";
import { cn } from "@/lib/cn";
import {
  BUNDLED_LOCALES,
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
  defaultOpen?: boolean;
}

const ONBOARDING_CONTROL_OPTIONS: readonly {
  level: OnboardingControlLevel;
  code: "A0" | "A1" | "A2";
  titleKey: MessageKey;
  descKey: MessageKey;
  dotClass: string;
}[] = [
  {
    level: "a0",
    code: "A0",
    titleKey: "onboarding.controlLevelA0Title",
    descKey: "onboarding.controlLevelA0Desc",
    dotClass: "bg-muted-foreground",
  },
  {
    level: "a1",
    code: "A1",
    titleKey: "onboarding.controlLevelA1Title",
    descKey: "onboarding.controlLevelA1Desc",
    dotClass: "bg-l1-bar",
  },
  {
    level: "a2",
    code: "A2",
    titleKey: "onboarding.controlLevelA2Title",
    descKey: "onboarding.controlLevelA2Desc",
    dotClass: "bg-l2-bar",
  },
];

function LanguageRow() {
  const t = useT();
  const [locale, setLocale] = useLocale();
  return (
    <div className={cn(DISCLOSURE_ROW_CLASS, "space-y-2")}>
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
        className="flex flex-wrap gap-1.5"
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
                "inline-flex items-center gap-1.5 rounded-lg border px-2 py-1 text-[11.5px] transition-colors cursor-pointer",
                selected
                  ? "border-foreground/45 bg-surface-subtle font-semibold text-foreground"
                  : "border-border-subtle bg-surface text-foreground-secondary hover:bg-surface-subtle/70 hover:text-foreground",
              )}
            >
              <span className="font-mono text-[9.5px] text-muted-foreground">
                {item.shortLabel}
              </span>
              <span>{item.nativeName}</span>
            </button>
          );
        })}
      </div>
    </div>
  );
}

function ThemeRow({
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
          "inline-flex items-center gap-1.5 rounded-lg border px-2 py-1 text-[11px] transition-colors cursor-pointer",
          selected
            ? "border-foreground/45 bg-surface-subtle font-semibold text-foreground"
            : "border-border-subtle bg-surface text-foreground-secondary hover:bg-surface-subtle/70 hover:text-foreground",
        )}
      >
        <span
          aria-hidden="true"
          className="grid h-3 w-4 shrink-0 grid-cols-3 overflow-hidden rounded-[3px] border border-border-strong/60"
        >
          <span style={{ backgroundColor: preset.swatches[0] }} />
          <span style={{ backgroundColor: preset.swatches[1] }} />
          <span style={{ backgroundColor: preset.swatches[2] }} />
        </span>
        <span>{label}</span>
      </button>
    );
  };

  return (
    <div className={cn(DISCLOSURE_ROW_CLASS, "space-y-2")}>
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
            "inline-flex items-center gap-1 rounded-lg border px-2 py-0.5 text-[11px] transition-colors cursor-pointer",
            themePreference === "system"
              ? "border-foreground/45 bg-surface-subtle font-semibold text-foreground"
              : "border-border-subtle bg-surface text-foreground-secondary hover:bg-surface-subtle/70",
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
        className="space-y-1.5"
      >
        <div className="flex flex-wrap items-center gap-1.5">
          <span className="w-11 shrink-0 text-[10.5px] font-medium text-muted-foreground">
            {t("onboarding.themeLightGroup")}
          </span>
          {LIGHT_THEME_PRESETS.map(renderPresetButton)}
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          <span className="w-11 shrink-0 text-[10.5px] font-medium text-muted-foreground">
            {t("onboarding.themeDarkGroup")}
          </span>
          {DARK_THEME_PRESETS.map(renderPresetButton)}
        </div>
      </div>
    </div>
  );
}

function ControlLevelRow({
  controlLevel,
  disabled,
  onSelectControlLevel,
}: {
  controlLevel: OnboardingControlLevel;
  disabled?: boolean;
  onSelectControlLevel: (level: OnboardingControlLevel) => void;
}) {
  const t = useT();
  return (
    <div className={cn(DISCLOSURE_ROW_CLASS, "space-y-2.5")}>
      <div className="space-y-0.5">
        <div className="flex items-center gap-1.5 text-[12px] font-medium text-foreground">
          <ShieldCheck className="size-3.5 text-success-fg" />
          <span>{t("onboarding.controlLevelLabel")}</span>
        </div>
        <p className="text-[11.5px] text-muted-foreground">
          {t("onboarding.controlLevelHint")}
        </p>
      </div>
      <div
        role="radiogroup"
        aria-label={t("onboarding.controlLevelLabel")}
        data-onboarding-control-level={controlLevel}
        className="divide-y divide-border-subtle/70 rounded-lg bg-surface-subtle/25"
      >
        {ONBOARDING_CONTROL_OPTIONS.map((opt) => {
          const active = controlLevel === opt.level;
          return (
            <button
              key={opt.level}
              type="button"
              role="radio"
              aria-checked={active}
              disabled={disabled}
              data-onboarding-control-option={opt.level}
              onClick={() => onSelectControlLevel(opt.level)}
              className={cn(
                "flex w-full items-start gap-2.5 px-3 py-2 text-left transition-colors cursor-pointer disabled:opacity-60 disabled:cursor-not-allowed",
                active
                  ? "bg-surface-subtle/80 text-foreground"
                  : "bg-surface text-foreground-secondary hover:bg-surface-subtle/40",
              )}
            >
              <span className={cn("mt-1.5 size-2 shrink-0 rounded-full", opt.dotClass)} />
              <span className="min-w-0 flex-1 space-y-0.5">
                <span className="block text-[12px] font-medium text-foreground">
                  {t(opt.titleKey)}
                </span>
                <span className="block text-[11px] leading-snug text-muted-foreground">
                  {t(opt.descKey)}
                </span>
              </span>
              <span className="mt-0.5 flex size-4 shrink-0 items-center justify-center">
                {active && <Check className="size-3.5 text-foreground" />}
              </span>
            </button>
          );
        })}
      </div>
      <div
        data-onboarding-a3-locked="true"
        className="flex items-start gap-2 rounded-lg bg-warning-bg/35 px-2.5 py-2 text-[11px] text-warning-fg"
      >
        <Lock className="mt-0.5 size-3.5 shrink-0" />
        <div className="space-y-0.5 leading-snug">
          <div className="font-semibold">{t("onboarding.controlLevelA3Title")}</div>
          <div className="text-foreground-secondary">{t("onboarding.controlLevelA3Desc")}</div>
        </div>
      </div>
    </div>
  );
}

export function OnboardingPreferencesSection({
  themePreference,
  activeThemePreset,
  setThemePreference,
  controlLevel,
  controlLevelDisabled,
  onSelectControlLevel,
  defaultOpen = true,
}: OnboardingPreferencesSectionProps) {
  const t = useT();
  const activeThemeLabel = t(`theme.preset.${activeThemePreset.id}.label` as MessageKey);
  return (
    <DisclosureSection
      title={t("onboarding.stepPreferencesTitle")}
      icon={<ShieldCheck className="size-3.5" />}
      badge={
        <Badge variant="neutral" mono>
          {controlLevel.toUpperCase()}
        </Badge>
      }
      collapsedSummary={`${activeThemeLabel} · ${controlLevel.toUpperCase()}`}
      defaultOpen={defaultOpen}
      testId="onboarding-preferences-section"
    >
      <LanguageRow />
      <ThemeRow
        themePreference={themePreference}
        setThemePreference={setThemePreference}
      />
      <ControlLevelRow
        controlLevel={controlLevel}
        disabled={controlLevelDisabled}
        onSelectControlLevel={onSelectControlLevel}
      />
    </DisclosureSection>
  );
}
