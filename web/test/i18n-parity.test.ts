import { afterEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { LocaleMenu, LocaleMenuBody } from "@/app/locale-menu";
import { Menu } from "@/components/ui/menu";
import { TooltipProvider } from "@/components/ui/tooltip";
import {
  BUNDLED_LOCALES,
  detectInitialLocale,
  ensureLocaleLoaded,
  formatDateTime,
  formatShortDate,
  formatTime,
  getLoadedLocaleCatalog,
  getLocale,
  INTL_LOCALE_BY_CODE,
  isBundledLocale,
  isLocaleLoaded,
  LOCALE_CATALOGS,
  type Locale,
  type MessageKey,
  normalizeLocale,
  SUPPORTED_LOCALES,
  setLocale,
  subscribeLocale,
  t,
} from "@/lib/i18n";
import deMessages from "@/lib/i18n/locales/de.json";
import enMessages from "@/lib/i18n/locales/en.json";
import esMessages from "@/lib/i18n/locales/es.json";
import frMessages from "@/lib/i18n/locales/fr.json";
import jaMessages from "@/lib/i18n/locales/ja.json";
import koMessages from "@/lib/i18n/locales/ko.json";
import ptBRMessages from "@/lib/i18n/locales/pt-BR.json";
import ruMessages from "@/lib/i18n/locales/ru.json";
import zhCNMessages from "@/lib/i18n/locales/zh-CN.json";

const ALL_LOCALES: readonly Locale[] = [
  "en",
  "ru",
  "zh-CN",
  "ja",
  "de",
  "es",
  "fr",
  "ko",
  "pt-BR",
];

const TIER2_LOCALES: readonly Locale[] = [
  "zh-CN",
  "ja",
  "de",
  "es",
  "fr",
  "ko",
  "pt-BR",
];

const DIRECT_CATALOGS: Record<Locale, Record<string, string>> = {
  en: enMessages,
  ru: ruMessages,
  "zh-CN": zhCNMessages,
  ja: jaMessages,
  de: deMessages,
  es: esMessages,
  fr: frMessages,
  ko: koMessages,
  "pt-BR": ptBRMessages,
};

const PLACEHOLDER_RE = /\{([a-zA-Z0-9_.-]+)\}/g;

function extractPlaceholders(value: string): string[] {
  const found = new Set<string>();
  for (const match of value.matchAll(PLACEHOLDER_RE)) {
    if (match[1]) found.add(match[1]);
  }
  return Array.from(found).sort();
}

const INITIAL_TEST_LOCALE = getLocale();

afterEach(() => {
  setLocale(INITIAL_TEST_LOCALE, { persist: false, notifyBridge: false });
});

async function resetLazyLocaleForTest(locale: Exclude<Locale, "en">): Promise<void> {
  // Drain any background load triggered by an earlier test file in the shared Bun process.
  await ensureLocaleLoaded(locale);
  delete (LOCALE_CATALOGS as Partial<Record<Locale, unknown>>)[locale];
}

describe("dynamic lazy locale loading", () => {
  it("preloads only en synchronously and lazy-loads other locales with in-flight deduplication", async () => {
    await resetLazyLocaleForTest("ko");
    expect(isLocaleLoaded("en")).toBe(true);
    expect(LOCALE_CATALOGS.en).toBe(DIRECT_CATALOGS.en);
    expect(getLoadedLocaleCatalog("en")).toBe(DIRECT_CATALOGS.en);

    expect(isLocaleLoaded("ko")).toBe(false);
    expect(getLoadedLocaleCatalog("ko")).toBeUndefined();

    let notifications = 0;
    const unsubscribe = subscribeLocale(() => {
      notifications += 1;
    });

    try {
      const firstLoad = ensureLocaleLoaded("ko");
      const secondLoad = ensureLocaleLoaded("ko");
      expect(firstLoad).toBe(secondLoad);

      const loaded = await firstLoad;
      expect(loaded).toBe(DIRECT_CATALOGS.ko);
      expect(isLocaleLoaded("ko")).toBe(true);
      expect(LOCALE_CATALOGS.ko).toBe(DIRECT_CATALOGS.ko);
      expect(getLoadedLocaleCatalog("ko")).toBe(DIRECT_CATALOGS.ko);
      expect(notifications).toBe(1);

      const cachedAgain = await ensureLocaleLoaded("ko");
      expect(cachedAgain).toBe(DIRECT_CATALOGS.ko);
      expect(notifications).toBe(1);
    } finally {
      unsubscribe();
    }
  });

  it("triggers background loading and notifies subscribers when setLocale selects an unloaded locale", async () => {
    await resetLazyLocaleForTest("fr");
    expect(isLocaleLoaded("fr")).toBe(false);

    let notifications = 0;
    const unsubscribe = subscribeLocale(() => {
      notifications += 1;
    });

    try {
      const applied = setLocale("fr", { persist: false, notifyBridge: false });
      expect(applied).toBe("fr");
      expect(getLocale()).toBe("fr");
      expect(notifications).toBe(1);

      const loaded = await ensureLocaleLoaded("fr");
      expect(loaded).toBe(DIRECT_CATALOGS.fr);
      expect(isLocaleLoaded("fr")).toBe(true);
      expect(LOCALE_CATALOGS.fr).toBe(DIRECT_CATALOGS.fr);
      expect(notifications).toBe(2);
    } finally {
      unsubscribe();
    }
  });
});

describe("CI i18n parity gate across all 9 locales", () => {
  it("registers and bundles all 9 supported locales with Intl mappings", async () => {
    expect(SUPPORTED_LOCALES.map((item) => item.code)).toEqual([...ALL_LOCALES]);
    expect(BUNDLED_LOCALES.map((item) => item.code)).toEqual([...ALL_LOCALES]);

    for (const locale of ALL_LOCALES) {
      expect(isBundledLocale(locale)).toBe(true);
      const loaded = await ensureLocaleLoaded(locale);
      expect(loaded).toBe(DIRECT_CATALOGS[locale]);
      expect(isLocaleLoaded(locale)).toBe(true);
      expect(LOCALE_CATALOGS[locale]).toBe(DIRECT_CATALOGS[locale]);
      expect(INTL_LOCALE_BY_CODE[locale]).toBe(locale);
    }
  });

  it("enforces exact key parity with en.json (0 missing, 0 extra) across all 9 locales", () => {
    const enKeys = Object.keys(enMessages).sort();
    expect(enKeys.length).toBeGreaterThan(1000);

    for (const locale of ALL_LOCALES) {
      const catalog = DIRECT_CATALOGS[locale];
      const keys = Object.keys(catalog).sort();
      const missing = enKeys.filter((k) => !Object.hasOwn(catalog, k));
      const extra = keys.filter((k) => !Object.hasOwn(enMessages, k));

      expect({ locale, missing }).toEqual({ locale, missing: [] });
      expect({ locale, extra }).toEqual({ locale, extra: [] });
      expect(keys.length).toBe(enKeys.length);
    }
  });

  it("enforces exact {placeholder} parity for every key across all 9 locales", () => {
    const enKeys = Object.keys(enMessages) as MessageKey[];

    for (const locale of ALL_LOCALES) {
      const catalog = DIRECT_CATALOGS[locale];
      const mismatches: Array<{ key: string; en: string[]; actual: string[] }> = [];

      for (const key of enKeys) {
        const enPh = extractPlaceholders(enMessages[key]);
        const actualPh = extractPlaceholders(catalog[key] ?? "");
        if (JSON.stringify(enPh) !== JSON.stringify(actualPh)) {
          mismatches.push({ key, en: enPh, actual: actualPh });
        }
      }

      expect({ locale, mismatches }).toEqual({ locale, mismatches: [] });
    }
  });

  it("forbids empty or whitespace-only values across all 9 locales", () => {
    for (const locale of ALL_LOCALES) {
      const catalog = DIRECT_CATALOGS[locale];
      const emptyKeys = Object.entries(catalog)
        .filter(([, value]) => typeof value !== "string" || value.trim().length === 0)
        .map(([key]) => key);

      expect({ locale, emptyKeys }).toEqual({ locale, emptyKeys: [] });
    }
  });

  it("provides genuine localized strings for Tier-2 locales (not copied English)", () => {
    const probeKeys: readonly MessageKey[] = [
      "nav.knowledgeBase",
      "header.newTask",
      "header.fallbackTitle",
      "locale.menuAriaLabel",
      "theme.menuAriaLabel",
      "sheet.approvePlan",
      "sheet.returnForRevision",
      "stream.sectionWaiting",
      "coordinator.tabSettings",
      "today.contextZones",
      "onboarding.title",
      "onboarding.repoModeLocalTitle",
      "onboarding.controlLevelA3Title",
      "nav.compassAria",
      "nav.deskTooltip",
      "nav.territory",
      "header.utilitiesTooltip",
      "header.statusConnected",
      "coordinator.sessionDetails.turns",
      "coordinator.sessionDetails.cliSession",
      "coordinator.settings.showAllPanelsLabel",
      "coordinator.settings.showAllPanelsDescription",
      "coordinator.chatExpandLayout",
      "coordinator.chatCollapseLayout",
      "sheet.escalationNeedsConfirmation",
      "sheet.escalationAgentQuestion",
      "sheet.passport.testGuardLabel",
      "sheet.passport.checksPartial",
      "rail.showMoreGroup",
    ];

    for (const locale of TIER2_LOCALES) {
      for (const key of probeKeys) {
        expect({ locale, key, sameAsEn: t(key, undefined, locale) === enMessages[key] }).toEqual({
          locale,
          key,
          sameAsEn: false,
        });
      }
    }
  });

  it("forbids internal plumbing jargon across all 9 locales and A3/A4 codes in primary labels", () => {
    const forbiddenJargon =
      /\bMWIS\b|\bBLRD\b|\bCP[12]\b|\bbreaker\b|\bstalled\b|\bwaivers?\b|operator_note|Quarantined Intake|IntakeBrief|\bIFC\b|\bBFS\b|r\{rev\}/i;
    const primaryNoGateCodeKeys: readonly MessageKey[] = [
      "state.criticalL3",
      "state.criticalRenew",
      "state.criticalUnauthorized",
      "state.criticalReturned",
      "footer.criticalDecisionAbove",
      "footer.jumpToL3",
      "sheet.criticalL3Title",
      "sheet.criticalL3PartTitle",
      "sheet.planMergeWarningsTitle",
      "sheet.caliperReturnMergeErrorPayload",
      "sheet.resultA4CheckFailed",
      "sheet.resultA4PreMergeTitle",
      "sheet.resultA4RowTitle",
      "diff.commentReturnA3",
      "coordinator.vetoSuccess",
      "coordinator.undoSuccess",
      "coordinator.undoError",
      "coordinator.cardKind.escalation_l3",
      "coordinator.cardKind.escalation_a3",
      "coordinator.journalFactRollbacks",
      "coordinator.gateUndoBtn",
      "coordinator.vetoWindowA4Label",
    ];

    for (const locale of ALL_LOCALES) {
      const catalog = DIRECT_CATALOGS[locale];
      const jargonHits = Object.entries(catalog)
        .filter(([, value]) => forbiddenJargon.test(value))
        .map(([key, value]) => `${key}=${value}`);
      expect({ locale, jargonHits }).toEqual({ locale, jargonHits: [] });

      const gateCodeHits = primaryNoGateCodeKeys
        .filter((key) => /\bA[34]\b/.test(catalog[key] ?? ""))
        .map((key) => `${key}=${catalog[key]}`);
      expect({ locale, gateCodeHits }).toEqual({ locale, gateCodeHits: [] });
    }
  });
});

describe("Tier-2 locale detection, switching, formatting, and LocaleMenu", () => {
  it("detects all 9 browser locales cleanly via navigator.language", () => {
    const emptyStorage = { getItem: () => null };
    const cases: Array<[string, Locale]> = [
      ["en-US", "en"],
      ["ru-RU", "ru"],
      ["zh-CN", "zh-CN"],
      ["zh-Hans-SG", "zh-CN"],
      ["zh", "zh-CN"],
      ["ja-JP", "ja"],
      ["de-DE", "de"],
      ["es-MX", "es"],
      ["fr-FR", "fr"],
      ["ko-KR", "ko"],
      ["pt-BR", "pt-BR"],
      ["pt-PT", "pt-BR"],
      ["it-IT", "en"],
    ];

    for (const [navigatorLanguage, expected] of cases) {
      expect(
        detectInitialLocale({
          storage: emptyStorage,
          nativeLocale: undefined,
          navigatorLanguage,
        }),
      ).toBe(expected);
      expect(normalizeLocale(navigatorLanguage)).toBe(expected);
    }
  });

  it("switches cleanly and formats dates and times for all 9 locales", () => {
    const sample = new Date("2026-04-15T14:30:00Z");

    for (const locale of ALL_LOCALES) {
      const applied = setLocale(locale, { persist: false, notifyBridge: false });
      expect(applied).toBe(locale);
      expect(getLocale()).toBe(locale);

      expect(formatShortDate(sample, locale).trim().length).toBeGreaterThan(0);
      expect(formatTime(sample, locale).trim().length).toBeGreaterThan(0);
      expect(formatDateTime(sample, locale).trim().length).toBeGreaterThan(0);

      const triggerHtml = renderToStaticMarkup(
        React.createElement(TooltipProvider, null, React.createElement(LocaleMenu)),
      );
      expect(triggerHtml).toContain(`data-active-locale="${locale}"`);
    }

    const menuBodyHtml = renderToStaticMarkup(
      React.createElement(
        Menu,
        { open: true },
        React.createElement(LocaleMenuBody, { activeLocale: "ja", onSelect: () => {} }),
      ),
    );
    for (const meta of SUPPORTED_LOCALES) {
      expect(menuBodyHtml).toContain(`data-locale-option="${meta.code}"`);
      expect(menuBodyHtml).toContain(meta.nativeName);
    }
    expect(menuBodyHtml).toContain('data-locale-option="ja" data-selected="true"');
  });
});
