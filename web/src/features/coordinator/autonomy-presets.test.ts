import { afterEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { TooltipProvider } from "@/components/ui/tooltip";
import { BUNDLED_LOCALES, getLocale, setLocale } from "@/lib/i18n";
import type { ControlLevel, CoordinatorAutonomyStatus } from "./autonomy-api";
import {
  AUTO_STAGE_ORDER,
  type AutonomyAxesState,
  type AutoStage,
  formatAutonomyCompactLabel,
  getAutonomyAxesCopy,
  MAX_AUTO_RISK_ORDER,
  type MaxAutoRisk,
  MERGE_TARGET_ORDER,
} from "./autonomy-axes-copy";
import {
  applyAutonomyPreset,
  buildFallbackAutonomyAxes,
  buildHumanPresetCards,
  buildShiftTemplateChips,
  formatHumanAutonomyLabel,
  resolveAutonomyPreset,
} from "./autonomy-presets";
import {
  ControlLevelInfoMenuBody,
  ControlLevelSwitcherView,
} from "./control-level-switcher";

const NOW_MS = Date.parse("2026-12-26T10:00:00Z");
const ACTIVE_LEASE = "2026-12-26T18:00:00Z";
const EXPIRED_LEASE = "2026-12-26T09:00:00Z";
const RAW_CODE_RE = /\bA[0-4]\b/i;
const MERGE_ANGLICISM_RE = /мерж/i;
const initialLocale = getLocale();

afterEach(() => {
  setLocale(initialLocale, { persist: false, notifyBridge: false });
});

function makeAxes(
  autoStage: AutoStage,
  maxAutoRisk: MaxAutoRisk,
  overrides: Partial<AutonomyAxesState> = {},
): AutonomyAxesState {
  return {
    autoStage,
    maxAutoRisk,
    mergeTargetMode: "main",
    hedwigPolicy: "pause",
    leaseUntil: null,
    leaseExpired: false,
    ...overrides,
  };
}

function makeAutonomyStatus(
  overrides: Partial<CoordinatorAutonomyStatus> = {},
): CoordinatorAutonomyStatus {
  return {
    control_level: "a4",
    autonomy_mode: "green_autopilot",
    audit_sample_pct: 10,
    merge_veto_seconds: 15,
    pending_merges: [],
    recent_merges: [],
    audit_log: [],
    rev: 1,
    ...overrides,
  };
}

describe("resolveAutonomyPreset and applyAutonomyPreset", () => {
  it("resolves manual, desk, safe_auto, and custom across snake_case, camelCase, and lease states", () => {
    expect(resolveAutonomyPreset(null, NOW_MS)).toBe("manual");
    expect(resolveAutonomyPreset(undefined, NOW_MS)).toBe("manual");
    expect(resolveAutonomyPreset({ auto_stage: "manual", max_auto_risk: "low" }, NOW_MS)).toBe("manual");
    expect(resolveAutonomyPreset({ auto_stage: "review", max_auto_risk: "low" }, NOW_MS)).toBe("desk");
    expect(resolveAutonomyPreset({ auto_stage: "accept", max_auto_risk: "low" }, NOW_MS)).toBe("desk");
    expect(resolveAutonomyPreset({ auto_stage: "merge", max_auto_risk: "low" }, NOW_MS)).toBe("safe_auto");

    expect(resolveAutonomyPreset(makeAxes("manual", "low"), NOW_MS)).toBe("manual");
    expect(resolveAutonomyPreset(makeAxes("review", "low"), NOW_MS)).toBe("desk");
    expect(resolveAutonomyPreset(makeAxes("merge", "low"), NOW_MS)).toBe("safe_auto");
    expect(resolveAutonomyPreset(makeAxes("merge", "low", { leaseUntil: EXPIRED_LEASE }), NOW_MS)).toBe("safe_auto");

    expect(resolveAutonomyPreset(makeAxes("triage", "low"), NOW_MS)).toBe("custom");
    expect(resolveAutonomyPreset(makeAxes("review", "standard"), NOW_MS)).toBe("custom");
    expect(resolveAutonomyPreset(makeAxes("merge", "standard"), NOW_MS)).toBe("custom");
    expect(resolveAutonomyPreset(makeAxes("merge", "elevated"), NOW_MS)).toBe("custom");
    expect(resolveAutonomyPreset(makeAxes("merge", "all"), NOW_MS)).toBe("custom");
    expect(resolveAutonomyPreset(makeAxes("merge", "low", { mergeTargetMode: "shift_branch" }), NOW_MS)).toBe("custom");
    expect(resolveAutonomyPreset(makeAxes("merge", "low", { leaseUntil: ACTIVE_LEASE }), NOW_MS)).toBe("custom");
  });

  it("builds orthogonal ADR-0046 payloads and Russian preset/template copy without anglicisms", () => {
    expect(applyAutonomyPreset("manual")).toEqual({
      auto_stage: "manual",
      max_auto_risk: "low",
      merge_target_mode: "main",
      clear_lease: true,
    });
    expect(applyAutonomyPreset("desk")).toEqual({
      auto_stage: "review",
      max_auto_risk: "low",
      merge_target_mode: "main",
      clear_lease: true,
    });
    expect(applyAutonomyPreset("safe_auto")).toEqual({
      auto_stage: "merge",
      max_auto_risk: "low",
      merge_target_mode: "main",
      clear_lease: true,
    });

    const ruCards = buildHumanPresetCards("safe_auto", "ru");
    expect(ruCards.map((c) => [c.id, c.active, c.label])).toEqual([
      ["manual", false, "Ручной"],
      ["desk", false, "За столом"],
      ["safe_auto", true, "Авто для безопасных"],
    ]);

    const ruChips = buildShiftTemplateChips("night_shift", "ru");
    expect(ruChips).toHaveLength(2);
    const nightShift = ruChips.find((chip) => chip.id === "night_shift");
    expect(nightShift?.active).toBe(true);
    expect(nightShift?.label).toBe("Ночная смена");
    expect(nightShift?.summary).toBe("Автослияние (стандарт) в ветку смены на 8ч");

    const ruCopy = getAutonomyAxesCopy("ru");
    expect(ruCopy.stages.merge).toEqual({
      label: "Автослияние",
      desc: "Ревью и автослияние с окном вето и откатом",
    });
    expect(JSON.stringify(ruCopy)).not.toMatch(MERGE_ANGLICISM_RE);
  });
});

describe("formatHumanAutonomyLabel across stage x risk matrix", () => {
  const EXPECTED_RU: Record<AutoStage, Record<MaxAutoRisk, { label: string; preset: string }>> = {
    manual: {
      low: { label: "Ручной", preset: "manual" },
      standard: { label: "Ручной · Стандарт", preset: "custom" },
      elevated: { label: "Ручной · Повышенный", preset: "custom" },
      all: { label: "Ручной · Все", preset: "custom" },
    },
    triage: {
      low: { label: "Триаж · Низкий", preset: "custom" },
      standard: { label: "Триаж · Стандарт", preset: "custom" },
      elevated: { label: "Триаж · Повышенный", preset: "custom" },
      all: { label: "Триаж · Все", preset: "custom" },
    },
    review: {
      low: { label: "За столом", preset: "desk" },
      standard: { label: "За столом", preset: "custom" },
      elevated: { label: "Ревью · Повышенный", preset: "custom" },
      all: { label: "Ревью · Все", preset: "custom" },
    },
    merge: {
      low: { label: "Авто · безопасные", preset: "safe_auto" },
      standard: { label: "Авто · стандарт", preset: "custom" },
      elevated: { label: "Авто · повышенный", preset: "custom" },
      all: { label: "Авто · все", preset: "custom" },
    },
  };

  const EXPECTED_EN: Record<AutoStage, Record<MaxAutoRisk, { label: string; preset: string }>> = {
    manual: {
      low: { label: "Manual", preset: "manual" },
      standard: { label: "Manual · Standard", preset: "custom" },
      elevated: { label: "Manual · Elevated", preset: "custom" },
      all: { label: "Manual · All", preset: "custom" },
    },
    triage: {
      low: { label: "Triage · Low", preset: "custom" },
      standard: { label: "Triage · Standard", preset: "custom" },
      elevated: { label: "Triage · Elevated", preset: "custom" },
      all: { label: "Triage · All", preset: "custom" },
    },
    review: {
      low: { label: "At the desk", preset: "desk" },
      standard: { label: "At desk", preset: "custom" },
      elevated: { label: "Review · Elevated", preset: "custom" },
      all: { label: "Review · All", preset: "custom" },
    },
    merge: {
      low: { label: "Auto · low risk", preset: "safe_auto" },
      standard: { label: "Auto · standard", preset: "custom" },
      elevated: { label: "Auto · elevated", preset: "custom" },
      all: { label: "Auto · all", preset: "custom" },
    },
  };

  it("formats every stage x risk combination cleanly for RU and EN", () => {
    for (const stage of AUTO_STAGE_ORDER) {
      for (const risk of MAX_AUTO_RISK_ORDER) {
        const axes = makeAxes(stage, risk);
        const ru = formatHumanAutonomyLabel(axes, "ru", NOW_MS);
        const en = formatHumanAutonomyLabel(axes, "en", NOW_MS);
        expect({ label: ru.label, preset: ru.preset }).toEqual(EXPECTED_RU[stage][risk]);
        expect({ label: en.label, preset: en.preset }).toEqual(EXPECTED_EN[stage][risk]);
      }
    }
  });

  it("keeps Night shift preset label when shift_branch + active lease are set and uses natural Russian for custom merge", () => {
    const nightShift = makeAxes("merge", "standard", {
      mergeTargetMode: "shift_branch",
      leaseUntil: ACTIVE_LEASE,
    });
    const nightRu = formatHumanAutonomyLabel(nightShift, "ru", NOW_MS);
    expect({ label: nightRu.label, preset: nightRu.preset }).toEqual({
      label: "Ночная смена",
      preset: "custom",
    });
    const nightEn = formatHumanAutonomyLabel(nightShift, "en", NOW_MS);
    expect({ label: nightEn.label, preset: nightEn.preset }).toEqual({
      label: "Night shift",
      preset: "custom",
    });

    const leasedSafeAuto = makeAxes("merge", "low", {
      mergeTargetMode: "shift_branch",
      leaseUntil: ACTIVE_LEASE,
    });
    const leasedRu = formatHumanAutonomyLabel(leasedSafeAuto, "ru", NOW_MS);
    expect({ label: leasedRu.label, preset: leasedRu.preset }).toEqual({
      label: "Авто · безопасные",
      preset: "custom",
    });
    const leasedEn = formatHumanAutonomyLabel(leasedSafeAuto, "en", NOW_MS);
    expect({ label: leasedEn.label, preset: leasedEn.preset }).toEqual({
      label: "Auto · low risk",
      preset: "custom",
    });

    const compactA4 = formatAutonomyCompactLabel(makeAxes("merge", "all"), "ru", NOW_MS);
    expect(compactA4.label).toBe("Автослияние · Все");
  });

  it("never emits 'Мерж' or raw A0..A4 codes across all combinations, legacy control levels, and TopBar rendering", () => {
    for (const stage of AUTO_STAGE_ORDER) {
      for (const risk of MAX_AUTO_RISK_ORDER) {
        for (const mergeTargetMode of MERGE_TARGET_ORDER) {
          for (const leaseUntil of [null, ACTIVE_LEASE]) {
            const axes = makeAxes(stage, risk, { mergeTargetMode, leaseUntil });
            const ru = formatHumanAutonomyLabel(axes, "ru", NOW_MS);
            const en = formatHumanAutonomyLabel(axes, "en", NOW_MS);
            expect(ru.label).not.toMatch(MERGE_ANGLICISM_RE);
            expect(ru.label).not.toMatch(RAW_CODE_RE);
            expect(en.label).not.toMatch(RAW_CODE_RE);
          }
        }
      }
    }

    const legacyLevels: readonly ControlLevel[] = ["a0", "a1", "a2", "a3", "a4"];
    for (const level of legacyLevels) {
      const axes = buildFallbackAutonomyAxes(level);
      const ru = formatHumanAutonomyLabel(axes, "ru", NOW_MS);
      const en = formatHumanAutonomyLabel(axes, "en", NOW_MS);
      expect(ru.label).not.toMatch(MERGE_ANGLICISM_RE);
      expect(ru.label).not.toMatch(RAW_CODE_RE);
      expect(en.label).not.toMatch(RAW_CODE_RE);
    }
    expect(formatHumanAutonomyLabel(buildFallbackAutonomyAxes("a4"), "ru", NOW_MS).label).toBe("Авто · все");
    expect(formatHumanAutonomyLabel(buildFallbackAutonomyAxes("a4"), "en", NOW_MS).label).toBe("Auto · all");

    for (const loc of BUNDLED_LOCALES) {
      const mergeAll = formatHumanAutonomyLabel(makeAxes("merge", "all"), loc.code, NOW_MS);
      const safeAuto = formatHumanAutonomyLabel(makeAxes("merge", "low"), loc.code, NOW_MS);
      expect(mergeAll.label.length).toBeGreaterThan(0);
      expect(safeAuto.label.length).toBeGreaterThan(0);
      expect(mergeAll.label).not.toMatch(RAW_CODE_RE);
      expect(safeAuto.label).not.toMatch(RAW_CODE_RE);
    }

    setLocale("ru", { persist: false, notifyBridge: false });
    const a4Html = renderToStaticMarkup(
      React.createElement(
        TooltipProvider,
        null,
        React.createElement(ControlLevelSwitcherView, {
          autonomy: makeAutonomyStatus({
            control_level: "a4",
            auto_stage: "merge",
            max_auto_risk: "all",
            merge_target_mode: "main",
          }),
          enabled: true,
          busyAction: null,
          onSelectLevel: () => {},
          onUpdateAutonomy: () => {},
        }),
        React.createElement(ControlLevelInfoMenuBody, {
          currentLevel: "a4",
          autonomy: makeAutonomyStatus({
            control_level: "a4",
            auto_stage: "merge",
            max_auto_risk: "all",
            merge_target_mode: "main",
          }),
          disabled: false,
          onSelectLevel: () => {},
          onUpdateAutonomy: () => {},
        }),
      ),
    );
    const triggerHtml = a4Html.match(
      /<button[^>]*data-control-level-trigger="true"[^>]*>([\s\S]*?)<\/button>/,
    )?.[1];
    expect(triggerHtml).toContain("Авто · все");
    expect(triggerHtml).not.toMatch(MERGE_ANGLICISM_RE);
    expect(triggerHtml).not.toMatch(RAW_CODE_RE);
    expect(a4Html).toContain("Автослияние");
    expect(a4Html).not.toMatch(MERGE_ANGLICISM_RE);
  });
});
