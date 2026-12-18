import { afterEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { BinaryStaleToastCard } from "@/app/binary-stale-banner";
import { LiveConnectionFallback } from "@/app/live-connection-fallback";
import { LocaleMenu, LocaleMenuBody } from "@/app/locale-menu";
import { THEME_PRESET_BY_ID } from "@/app/theme";
import { ThemeMenu } from "@/app/theme-menu";
import { extractLocaleFromBridgeEvent } from "@/app/use-macos-bridge";
import { Menu } from "@/components/ui/menu";
import { TooltipProvider } from "@/components/ui/tooltip";
import {
  applyExternalLocale,
  BUNDLED_LOCALES,
  DEFAULT_LOCALE,
  detectInitialLocale,
  formatDateTime,
  formatShortDate,
  formatTime,
  getLocale,
  LOCALE_STORAGE_KEY,
  normalizeLocale,
  plural,
  SUPPORTED_LOCALES,
  setLocale,
  subscribeLocale,
  t,
} from "@/lib/i18n";
import enMessages from "@/lib/i18n/locales/en.json";
import ruMessages from "@/lib/i18n/locales/ru.json";
import { withWindow } from "./with-window";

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

describe("i18n dictionary completeness and parity", () => {
  it("has 100% key parity between en.json and ru.json with zero empty values", () => {
    const enKeys = Object.keys(enMessages).sort();
    const ruKeys = Object.keys(ruMessages).sort();

    const missingInRu = enKeys.filter((k) => !Object.hasOwn(ruMessages, k));
    const extraInRu = ruKeys.filter((k) => !Object.hasOwn(enMessages, k));

    expect(enKeys.length).toBeGreaterThan(100);
    expect(missingInRu).toEqual([]);
    expect(extraInRu).toEqual([]);

    const emptyEn = Object.entries(enMessages)
      .filter(([, val]) => typeof val !== "string" || val.trim().length === 0)
      .map(([key]) => key);
    const emptyRu = Object.entries(ruMessages)
      .filter(([, val]) => typeof val !== "string" || val.trim().length === 0)
      .map(([key]) => key);
    expect(emptyEn).toEqual([]);
    expect(emptyRu).toEqual([]);
  });

  it("keeps identical {placeholder} sets across en.json and ru.json for every key", () => {
    const mismatches: Array<{ key: string; en: string[]; ru: string[] }> = [];
    for (const key of Object.keys(enMessages) as Array<keyof typeof enMessages>) {
      const enPh = extractPlaceholders(enMessages[key]);
      const ruPh = extractPlaceholders(ruMessages[key]);
      if (JSON.stringify(enPh) !== JSON.stringify(ruPh)) {
        mismatches.push({ key, en: enPh, ru: ruPh });
      }
    }
    expect(mismatches).toEqual([]);
  });

  it("exposes supported locale metadata with en/ru bundled in tier 1", () => {
    expect(SUPPORTED_LOCALES.length).toBe(9);
    expect(BUNDLED_LOCALES.map((l) => l.code)).toEqual(["en", "ru"]);
    expect(DEFAULT_LOCALE).toBe("en");
  });
});

describe("normalizeLocale and detectInitialLocale", () => {
  it("normalizes BCP-47 tags, underscores, script tags, and unknown values", () => {
    expect(normalizeLocale("en")).toBe("en");
    expect(normalizeLocale("en-US")).toBe("en");
    expect(normalizeLocale("en_GB")).toBe("en");
    expect(normalizeLocale("ru-RU")).toBe("ru");
    expect(normalizeLocale("ru_RU")).toBe("ru");
    expect(normalizeLocale("zh_CN")).toBe("zh-CN");
    expect(normalizeLocale("zh-Hans")).toBe("zh-CN");
    expect(normalizeLocale("zh-Hans-CN")).toBe("zh-CN");
    expect(normalizeLocale("zh")).toBe("zh-CN");
    expect(normalizeLocale("ja-JP")).toBe("ja");
    expect(normalizeLocale("de-AT")).toBe("de");
    expect(normalizeLocale("es-419")).toBe("es");
    expect(normalizeLocale("fr-CA")).toBe("fr");
    expect(normalizeLocale("ko-KR")).toBe("ko");
    expect(normalizeLocale("pt_BR")).toBe("pt-BR");
    expect(normalizeLocale("pt-PT")).toBe("pt-BR");
    expect(normalizeLocale("xx-YY")).toBe("en");
    expect(normalizeLocale("")).toBe("en");
    expect(normalizeLocale(null)).toBe("en");
    expect(normalizeLocale(undefined, "ru")).toBe("ru");
  });

  it("resolves locale in strict priority: localStorage -> __VERNIER_LOCALE__ -> navigator.language -> en", () => {
    const storageWithRu = { getItem: (k: string) => (k === LOCALE_STORAGE_KEY ? "ru" : null) };
    const emptyStorage = { getItem: () => null };

    expect(
      detectInitialLocale({
        storage: storageWithRu,
        nativeLocale: "en",
        navigatorLanguage: "en-US",
      }),
    ).toBe("ru");

    expect(
      detectInitialLocale({
        storage: emptyStorage,
        nativeLocale: "ru-RU",
        navigatorLanguage: "en-US",
      }),
    ).toBe("ru");

    expect(
      detectInitialLocale({
        storage: emptyStorage,
        nativeLocale: undefined,
        navigatorLanguage: "ru-RU",
      }),
    ).toBe("ru");

    expect(
      detectInitialLocale({
        storage: emptyStorage,
        nativeLocale: undefined,
        navigatorLanguage: "en-GB",
      }),
    ).toBe("en");

    // Unbundled browser locale falls back to English
    expect(
      detectInitialLocale({
        storage: emptyStorage,
        nativeLocale: undefined,
        navigatorLanguage: "de-DE",
      }),
    ).toBe("en");

    expect(
      detectInitialLocale({
        storage: emptyStorage,
        nativeLocale: undefined,
        navigatorLanguage: "",
      }),
    ).toBe("en");
  });
});

describe("translation interpolation, pluralization, and Intl formatters", () => {
  it("interpolates placeholders and falls back to en for tier-2 locales", () => {
    expect(t("header.project", { name: "Vernier" }, "en")).toBe("Project: Vernier");
    expect(t("header.project", { name: "Vernier" }, "ru")).toBe("Проект: Vernier");
    expect(t("header.project", { name: "Vernier" }, "zh-CN")).toBe("Project: Vernier");
    expect(t("header.project", {}, "en")).toBe("Project: {name}");
  });

  it("formats plural forms with Intl.PluralRules for en and ru", () => {
    const enForms = { one: "{count} task", other: "{count} tasks" };
    const ruForms = {
      one: "{count} задача",
      few: "{count} задачи",
      many: "{count} задач",
      other: "{count} задачи",
    };

    expect(plural(1, enForms, "en")).toBe("1 task");
    expect(plural(3, enForms, "en")).toBe("3 tasks");
    expect(plural(1, ruForms, "ru")).toBe("1 задача");
    expect(plural(2, ruForms, "ru")).toBe("2 задачи");
    expect(plural(5, ruForms, "ru")).toBe("5 задач");
    expect(plural(21, ruForms, "ru")).toBe("21 задача");
  });

  it("formats dates and times cleanly via Intl and rejects invalid dates", () => {
    const sample = new Date("2026-04-15T14:30:00Z");
    const enDate = formatShortDate(sample, "en");
    const ruDate = formatShortDate(sample, "ru");
    const enTime = formatTime(sample, "en");
    const enDateTime = formatDateTime(sample, "en");

    expect(enDate.length).toBeGreaterThan(0);
    expect(ruDate.length).toBeGreaterThan(0);
    expect(enTime.length).toBeGreaterThan(0);
    expect(enDateTime.length).toBeGreaterThan(0);
    expect(formatShortDate("not-a-date", "en")).toBe("");
    expect(formatTime("not-a-date", "en")).toBe("");
    expect(formatDateTime("not-a-date", "en")).toBe("");
  });
});

describe("setLocale persistence, document lang, subscribers, and macOS bridge", () => {
  it("persists to localStorage, updates document.documentElement.lang, notifies listeners and posts vernierSetLocale", () => {
    const prevDocument = Object.getOwnPropertyDescriptor(globalThis, "document");
    const docRoot = { lang: "" };
    Object.defineProperty(globalThis, "document", {
      value: { documentElement: docRoot },
      configurable: true,
    });

    const storageMap = new Map<string, string>();
    const posted: string[] = [];
    let notifyCount = 0;
    const unsubscribe = subscribeLocale(() => {
      notifyCount += 1;
    });

    try {
      withWindow(
        {
          localStorage: {
            getItem: (k: string) => storageMap.get(k) ?? null,
            setItem: (k: string, v: string) => {
              storageMap.set(k, v);
            },
          },
          webkit: {
            messageHandlers: {
              vernierSetLocale: {
                postMessage: (loc: string) => {
                  posted.push(loc);
                },
              },
            },
          },
        },
        () => {
          setLocale("en");
          expect(getLocale()).toBe("en");
          expect(storageMap.get(LOCALE_STORAGE_KEY)).toBe("en");
          expect(docRoot.lang).toBe("en");
          expect(posted).toEqual(["en"]);

          // Inbound native locale applies without echoing back to vernierSetLocale
          applyExternalLocale("ru-RU");
          expect(getLocale()).toBe("ru");
          expect(storageMap.get(LOCALE_STORAGE_KEY)).toBe("ru");
          expect(docRoot.lang).toBe("ru");
          expect(posted).toEqual(["en"]);
          expect(notifyCount).toBeGreaterThanOrEqual(1);
        },
      );
    } finally {
      unsubscribe();
      if (prevDocument) Object.defineProperty(globalThis, "document", prevDocument);
      else Reflect.deleteProperty(globalThis, "document");
    }
  });

  it("extracts locale payloads from bridge strings, objects, and CustomEvents", () => {
    expect(extractLocaleFromBridgeEvent("en")).toBe("en");
    expect(extractLocaleFromBridgeEvent({ locale: "ru-RU" })).toBe("ru-RU");
    expect(extractLocaleFromBridgeEvent({ detail: "en-US" })).toBe("en-US");
    expect(extractLocaleFromBridgeEvent({ detail: { locale: "ru" } })).toBe("ru");
    expect(extractLocaleFromBridgeEvent({})).toBeNull();
    expect(extractLocaleFromBridgeEvent(null)).toBeNull();
  });
});

describe("LocaleMenu and localized shell components", () => {
  it("renders LocaleMenu trigger and options cleanly in English and Russian", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const triggerEn = renderToStaticMarkup(
      React.createElement(TooltipProvider, null, React.createElement(LocaleMenu)),
    );
    expect(triggerEn).toContain('data-locale-menu-trigger="true"');
    expect(triggerEn).toContain('data-active-locale="en"');
    expect(triggerEn).toContain('aria-label="Choose language"');
    expect(triggerEn).toContain(">EN<");

    const bodyEn = renderToStaticMarkup(
      React.createElement(
        Menu,
        { open: true },
        React.createElement(LocaleMenuBody, { activeLocale: "en", onSelect: () => {} }),
      ),
    );
    expect(bodyEn).toContain("Available languages");
    expect(bodyEn).toContain('data-locale-option="en" data-selected="true"');
    expect(bodyEn).toContain('data-locale-option="ru" data-selected="false"');
    expect(bodyEn).toContain("English");
    expect(bodyEn).toContain("Русский");

    setLocale("ru", { persist: false, notifyBridge: false });
    const triggerRu = renderToStaticMarkup(
      React.createElement(TooltipProvider, null, React.createElement(LocaleMenu)),
    );
    expect(triggerRu).toContain('data-active-locale="ru"');
    expect(triggerRu).toContain('aria-label="Выбор языка"');
    expect(triggerRu).toContain(">RU<");
  });

  it("renders shell components in English when locale is en", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const themeHtml = renderToStaticMarkup(
      React.createElement(
        TooltipProvider,
        null,
        React.createElement(ThemeMenu, {
          preference: "midnight",
          activePreset: THEME_PRESET_BY_ID.midnight,
          systemPreset: THEME_PRESET_BY_ID.graphite,
          onSelect: () => {},
        }),
      ),
    );
    expect(themeHtml).toContain('aria-label="Choose theme"');

    const fallbackHtml = renderToStaticMarkup(
      React.createElement(LiveConnectionFallback, {
        onRetry: () => {},
        onOpenDemo: () => {},
      }),
    );
    expect(fallbackHtml).toContain("Cannot connect to vrn-desk");
    expect(fallbackHtml).toContain("Retry");
    expect(fallbackHtml).toContain("Open Demo");

    const staleHtml = renderToStaticMarkup(
      React.createElement(BinaryStaleToastCard, {
        onDismiss: () => {},
      }),
    );
    expect(staleHtml).toContain("Update binary");
    expect(staleHtml).toContain("Dismiss notification");
  });
});
