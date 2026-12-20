import { Check, Globe, Monitor, Palette, ShieldCheck } from "lucide-react";
import * as React from "react";
import {
  DARK_THEME_PRESETS,
  LIGHT_THEME_PRESETS,
  type ThemePreference,
  type ThemePreset,
} from "@/app/theme";
import { CONTROL_LEVELS } from "@/features/coordinator/autonomy-api";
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
  code: "A0" | "A1" | "A2" | "A3" | "A4";
  titleKey: MessageKey;
  dotClass: string;
}[] = [
  {
    level: "a0",
    code: "A0",
    titleKey: "onboarding.controlLevelA0Title",
    dotClass: "bg-muted-foreground",
  },
  {
    level: "a1",
    code: "A1",
    titleKey: "onboarding.controlLevelA1Title",
    dotClass: "bg-l1-bar",
  },
  {
    level: "a2",
    code: "A2",
    titleKey: "onboarding.controlLevelA2Title",
    dotClass: "bg-l2-bar",
  },
  {
    level: "a3",
    code: "A3",
    titleKey: "onboarding.controlLevelA3Title",
    dotClass: "bg-l3-bar",
  },
  {
    level: "a4",
    code: "A4",
    titleKey: "onboarding.controlLevelA4Title",
    dotClass: "bg-l4-bar",
  },
];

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

function ControlLevelBlock({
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
    <section className="space-y-2">
      <div className="space-y-0.5">
        <div className="flex items-center gap-1.5 text-[12px] font-medium text-foreground">
          <ShieldCheck className="size-3.5 text-muted-foreground" />
          <span>{t("onboarding.controlLevelLabel")}</span>
        </div>
        <p className="text-[11.5px] leading-snug text-muted-foreground">
          {t("onboarding.controlLevelHint")}
        </p>
      </div>

      <div
        role="radiogroup"
        aria-label={t("onboarding.controlLevelLabel")}
        data-onboarding-control-level={controlLevel}
        className="divide-y divide-border/50 overflow-hidden rounded-xl border border-border/60 bg-surface-subtle/35"
      >
        {ONBOARDING_CONTROL_OPTIONS.map((opt) => {
          const active = controlLevel === opt.level;
          const meta = CONTROL_LEVELS[opt.level];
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
                "flex w-full items-start gap-3 px-3.5 py-2.5 text-left transition-colors cursor-pointer outline-none",
                "focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-[var(--ring)]",
                "disabled:opacity-60 disabled:cursor-not-allowed",
                active
                  ? "bg-surface text-foreground"
                  : "bg-transparent text-foreground-secondary hover:bg-surface/65",
              )}
            >
              <span className={cn("mt-1.5 size-2 shrink-0 rounded-full", opt.dotClass)} />
              <span className="min-w-0 flex-1 space-y-0.5">
                <span className="block text-[12px] font-medium leading-tight text-foreground">
                  {t(opt.titleKey)}
                </span>
                <span className="block text-[11.5px] leading-snug text-foreground-secondary">
                  {meta.autoLine}
                </span>
                <span className="block text-[11px] leading-snug text-muted-foreground">
                  {meta.humanLine}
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
        data-onboarding-a0-mandatory="true"
        className="flex items-start gap-2 rounded-xl border border-border/60 bg-surface-subtle/25 px-3.5 py-2.5 text-[11.5px] text-muted-foreground"
      >
        <ShieldCheck className="mt-0.5 size-3.5 shrink-0 text-success-fg" />
        <div className="space-y-0.5 leading-snug">
          <div className="font-medium text-foreground">{t("onboarding.controlLevelA0MandatoryTitle")}</div>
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
        disabled={controlLevelDisabled}
        onSelectControlLevel={onSelectControlLevel}
      />
    </div>
  );
}
