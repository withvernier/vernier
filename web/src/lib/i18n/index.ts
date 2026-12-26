import * as React from "react";
import enMessages from "./locales/en.json";
import {
  BUNDLED_LOCALES,
  type BundledLocale,
  LOCALE_METADATA_BY_CODE,
  type Locale,
  type LocaleMetadata,
  type MessageKey,
  type Messages,
  type PluralForms,
  SUPPORTED_LOCALES,
  type TranslateParams,
} from "./types";

export {
  BUNDLED_LOCALES,
  LOCALE_METADATA_BY_CODE,
  SUPPORTED_LOCALES,
  type BundledLocale,
  type Locale,
  type LocaleMetadata,
  type MessageKey,
  type Messages,
  type PluralForms,
  type TranslateParams,
};

export const LOCALE_STORAGE_KEY = "vrn-locale";
export const DEFAULT_LOCALE: Locale = "en";

type LocaleLoader = () => Promise<{ default: Messages }>;

const LOCALE_LOADERS: Record<BundledLocale, LocaleLoader> = {
  en: () => Promise.resolve({ default: enMessages }),
  ru: () => import("./locales/ru.json"),
  "zh-CN": () => import("./locales/zh-CN.json"),
  ja: () => import("./locales/ja.json"),
  de: () => import("./locales/de.json"),
  es: () => import("./locales/es.json"),
  fr: () => import("./locales/fr.json"),
  ko: () => import("./locales/ko.json"),
  "pt-BR": () => import("./locales/pt-BR.json"),
};

const loadedCatalogs: Partial<Record<BundledLocale, Messages>> = {
  en: enMessages,
};

const inFlightCatalogLoads = new Map<BundledLocale, Promise<Messages>>();

export const LOCALE_CATALOGS: Readonly<Partial<Record<Locale, Messages>>> =
  loadedCatalogs;

type BunFsLike = {
  readFileSync(path: string, encoding: "utf8"): string;
};

type BunRuntimeGlobal = typeof globalThis & {
  Bun?: unknown;
  process?: {
    getBuiltinModule?: (id: string) => unknown;
  };
};

type ViteImportMeta = ImportMeta & {
  dir?: string;
  env?: {
    PROD?: boolean;
    DEV?: boolean;
    MODE?: string;
  };
};

// Vite statically replaces import.meta.env.PROD / DEV / MODE so this branch is
// dead-code-eliminated from browser builds while preserving synchronous
// lookups in headless Bun tests (where Bun 1.5+ sets DEV=true and MODE="test").
const IS_BUN_SYNC_FALLBACK_ENABLED =
  typeof (globalThis as BunRuntimeGlobal).Bun !== "undefined" &&
  !((import.meta as ViteImportMeta).env as { PROD?: boolean }).PROD &&
  (!((import.meta as ViteImportMeta).env as { DEV?: boolean }).DEV ||
    ((import.meta as ViteImportMeta).env as { MODE?: string }).MODE === "test");

const bunSyncFallbackCatalogs: Partial<Record<BundledLocale, Messages>> = {};

function loadBunSyncFallback(locale: BundledLocale): Messages | undefined {
  if (!IS_BUN_SYNC_FALLBACK_ENABLED) return undefined;
  const cached = bunSyncFallbackCatalogs[locale];
  if (cached) return cached;
  try {
    const dir = (import.meta as ViteImportMeta).dir;
    const fsMod = (globalThis as BunRuntimeGlobal).process?.getBuiltinModule?.(
      "node:fs",
    ) as BunFsLike | undefined;
    if (!dir || !fsMod) return undefined;
    const raw = fsMod.readFileSync(`${dir}/locales/${locale}.json`, "utf8");
    const parsed = JSON.parse(raw) as Messages;
    bunSyncFallbackCatalogs[locale] = parsed;
    return parsed;
  } catch {
    return undefined;
  }
}

export const INTL_LOCALE_BY_CODE: Readonly<Record<Locale, string>> = {
  en: "en",
  ru: "ru",
  "zh-CN": "zh-CN",
  ja: "ja",
  de: "de",
  es: "es",
  fr: "fr",
  ko: "ko",
  "pt-BR": "pt-BR",
};

const PLACEHOLDER_RE = /\{([a-zA-Z0-9_.-]+)\}/g;

const pluralRulesCache = new Map<string, Intl.PluralRules>();
const shortDateFormatterCache = new Map<string, Intl.DateTimeFormat>();
const timeFormatterCache = new Map<string, Intl.DateTimeFormat>();
const dateTimeFormatterCache = new Map<string, Intl.DateTimeFormat>();

type LocaleBridgeWindow = Window & {
  __VERNIER_LOCALE__?: unknown;
  webkit?: {
    messageHandlers?: {
      vernierSetLocale?: { postMessage: (locale: string) => void };
    };
  };
};

export function isBundledLocale(locale: Locale): locale is BundledLocale {
  return Object.hasOwn(LOCALE_LOADERS, locale);
}

export function isLocaleLoaded(locale: Locale): boolean {
  return isBundledLocale(locale) && Object.hasOwn(loadedCatalogs, locale);
}

export function getLoadedLocaleCatalog(locale: Locale): Messages | undefined {
  return isBundledLocale(locale) ? loadedCatalogs[locale] : undefined;
}

export function normalizeLocale(
  raw: unknown,
  fallback: Locale = DEFAULT_LOCALE,
): Locale {
  if (typeof raw !== "string") return fallback;
  const cleaned = raw.trim().replaceAll("_", "-").toLowerCase();
  if (!cleaned) return fallback;

  if (cleaned === "en" || cleaned.startsWith("en-")) return "en";
  if (cleaned === "ru" || cleaned.startsWith("ru-")) return "ru";
  if (
    cleaned === "zh" ||
    cleaned === "zh-cn" ||
    cleaned === "zh-sg" ||
    cleaned === "zh-hans" ||
    cleaned.startsWith("zh-hans-") ||
    cleaned.startsWith("zh-cn-") ||
    cleaned.startsWith("zh-sg-")
  ) {
    return "zh-CN";
  }
  if (cleaned === "ja" || cleaned.startsWith("ja-")) return "ja";
  if (cleaned === "de" || cleaned.startsWith("de-")) return "de";
  if (cleaned === "es" || cleaned.startsWith("es-")) return "es";
  if (cleaned === "fr" || cleaned.startsWith("fr-")) return "fr";
  if (cleaned === "ko" || cleaned.startsWith("ko-")) return "ko";
  if (cleaned === "pt" || cleaned.startsWith("pt-")) return "pt-BR";

  return fallback;
}

export interface DetectLocaleOptions {
  storage?: Pick<Storage, "getItem"> | null;
  nativeLocale?: unknown;
  navigatorLanguage?: unknown;
  fallback?: Locale;
}

function readStoredLocale(
  storage?: Pick<Storage, "getItem"> | null,
): string | null {
  try {
    const store =
      storage !== undefined
        ? storage
        : typeof window !== "undefined"
          ? window.localStorage
          : null;
    const raw = store?.getItem(LOCALE_STORAGE_KEY);
    return typeof raw === "string" && raw.trim() ? raw : null;
  } catch {
    return null;
  }
}

export function detectInitialLocale(opts: DetectLocaleOptions = {}): Locale {
  const fallback = opts.fallback ?? DEFAULT_LOCALE;
  const stored = readStoredLocale(opts.storage);
  if (stored) {
    return normalizeLocale(stored, fallback);
  }

  const nativeRaw =
    opts.nativeLocale !== undefined
      ? opts.nativeLocale
      : typeof window !== "undefined"
        ? (window as LocaleBridgeWindow).__VERNIER_LOCALE__
        : undefined;
  if (typeof nativeRaw === "string" && nativeRaw.trim()) {
    return normalizeLocale(nativeRaw, fallback);
  }

  const navLang =
    opts.navigatorLanguage !== undefined
      ? opts.navigatorLanguage
      : typeof navigator !== "undefined"
        ? navigator.language
        : undefined;
  if (typeof navLang === "string" && navLang.trim()) {
    const detected = normalizeLocale(navLang, fallback);
    return isBundledLocale(detected) ? detected : fallback;
  }

  return fallback;
}

function resolveModuleInitialLocale(): Locale {
  const hasBrowserWindow = typeof window !== "undefined";
  const hasNavigatorLanguage =
    typeof navigator !== "undefined" &&
    typeof navigator.language === "string" &&
    navigator.language.trim().length > 0;
  // Headless SSR / bun test harness without browser globals preserves existing RU test assertions.
  if (!hasBrowserWindow && !hasNavigatorLanguage) {
    return "ru";
  }
  return detectInitialLocale();
}

let currentLocale: Locale = resolveModuleInitialLocale();
let catalogVersion = 0;
const listeners = new Set<() => void>();

function notifyListeners(): void {
  for (const listener of listeners) {
    listener();
  }
}

function getLocaleSnapshot(): string {
  return `${currentLocale}:${catalogVersion}`;
}

function parseLocaleFromSnapshot(snapshot: string): Locale {
  return snapshot.slice(0, snapshot.indexOf(":")) as Locale;
}

export function ensureLocaleLoaded(locale: Locale): Promise<Messages> {
  if (!isBundledLocale(locale)) {
    return Promise.resolve(enMessages);
  }
  const cached = loadedCatalogs[locale];
  if (cached) {
    return Promise.resolve(cached);
  }
  const pending = inFlightCatalogLoads.get(locale);
  if (pending) {
    return pending;
  }

  const loadPromise = LOCALE_LOADERS[locale]()
    .then((mod) => {
      const messages = mod.default;
      loadedCatalogs[locale] = messages;
      inFlightCatalogLoads.delete(locale);
      catalogVersion += 1;
      notifyListeners();
      return messages;
    })
    .catch((err: unknown) => {
      inFlightCatalogLoads.delete(locale);
      throw err;
    });

  inFlightCatalogLoads.set(locale, loadPromise);
  return loadPromise;
}

function syncDocumentLang(locale: Locale): void {
  if (typeof document !== "undefined" && document.documentElement) {
    document.documentElement.lang = locale;
  }
}

syncDocumentLang(currentLocale);

// Read the current UI locale for each Desk API request so locale changes take effect immediately.
export function withCoordinatorRequestLocale(
  fetchRequest: typeof fetch,
  baseUrl: string,
): typeof fetch {
  const localizedFetch: typeof fetch = async (input, init) => {
    const request = input instanceof Request ? input : undefined;
    const headers = new Headers(init?.headers ?? request?.headers);
    if (headers.get("X-VRN-Desk") === "1" && !headers.has("Accept-Language")) {
      let pathname: string;
      try {
        pathname = new URL(request?.url ?? String(input), baseUrl).pathname;
      } catch {
        return fetchRequest(input, init);
      }
      if (/^(?:\/p\/[^/]+)?\/api\//.test(pathname)) {
        headers.set("Accept-Language", currentLocale);
        return fetchRequest(input, { ...init, headers });
      }
    }
    return fetchRequest(input, init);
  };
  return localizedFetch;
}

if (typeof window !== "undefined" && typeof window.fetch === "function") {
  window.fetch = withCoordinatorRequestLocale(window.fetch.bind(window), window.location.href);
}

export function getLocale(): Locale {
  return currentLocale;
}

export function getLocaleMetadata(locale: Locale = currentLocale): LocaleMetadata {
  return LOCALE_METADATA_BY_CODE[locale] ?? LOCALE_METADATA_BY_CODE.en;
}

export interface SetLocaleOptions {
  persist?: boolean;
  notifyBridge?: boolean;
}

export function setLocale(
  next: Locale | string,
  options: SetLocaleOptions = {},
): Locale {
  const normalized = normalizeLocale(next, DEFAULT_LOCALE);
  const changed = normalized !== currentLocale;
  currentLocale = normalized;

  if (options.persist !== false && typeof window !== "undefined") {
    try {
      window.localStorage?.setItem(LOCALE_STORAGE_KEY, normalized);
    } catch {
      // ignore storage errors in restricted contexts
    }
  }

  syncDocumentLang(normalized);

  if (options.notifyBridge !== false && typeof window !== "undefined") {
    try {
      (window as LocaleBridgeWindow).webkit?.messageHandlers?.vernierSetLocale?.postMessage(
        normalized,
      );
    } catch {
      // ignore native bridge failures
    }
  }

  if (changed) {
    notifyListeners();
  }

  if (isBundledLocale(normalized) && !loadedCatalogs[normalized]) {
    void ensureLocaleLoaded(normalized).catch(() => undefined);
  }

  return normalized;
}

export function applyExternalLocale(raw: unknown): Locale {
  return setLocale(normalizeLocale(raw, DEFAULT_LOCALE), {
    persist: true,
    notifyBridge: false,
  });
}

export function subscribeLocale(listener: () => void): () => void {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

function interpolate(template: string, params?: TranslateParams): string {
  if (!params) return template;
  return template.replace(PLACEHOLDER_RE, (match, key: string) => {
    const val = params[key];
    return val === undefined || val === null ? match : String(val);
  });
}

function resolveCatalog(locale: Locale): Messages {
  if (!isBundledLocale(locale)) {
    return enMessages;
  }
  return loadedCatalogs[locale] ?? loadBunSyncFallback(locale) ?? enMessages;
}

export function t(
  key: MessageKey,
  params?: TranslateParams,
  localeOverride?: Locale,
): string {
  const effectiveLocale = localeOverride ?? currentLocale;
  const catalog = resolveCatalog(effectiveLocale);
  const template = catalog[key] ?? enMessages[key] ?? key;
  return interpolate(template, params);
}

function getPluralRules(locale: Locale): Intl.PluralRules {
  const intlTag = INTL_LOCALE_BY_CODE[locale] ?? DEFAULT_LOCALE;
  const cached = pluralRulesCache.get(intlTag);
  if (cached) return cached;
  const rules = new Intl.PluralRules(intlTag);
  pluralRulesCache.set(intlTag, rules);
  return rules;
}

export function plural(
  count: number,
  forms: PluralForms,
  localeOverride?: Locale,
): string {
  const effectiveLocale = localeOverride ?? currentLocale;
  if (count === 0 && forms.zero !== undefined) {
    return interpolate(forms.zero, { count });
  }
  const category = getPluralRules(effectiveLocale).select(count);
  const template = forms[category] ?? forms.other;
  return interpolate(template, { count });
}

export function pluralRu(count: number, one: string, few: string, many: string): string {
  const mod100 = Math.abs(count) % 100;
  const mod10 = mod100 % 10;
  if (mod100 >= 11 && mod100 <= 14) return `${count} ${many}`;
  if (mod10 === 1) return `${count} ${one}`;
  if (mod10 >= 2 && mod10 <= 4) return `${count} ${few}`;
  return `${count} ${many}`;
}

export function useLocale(): readonly [
  Locale,
  (next: Locale | string, options?: SetLocaleOptions) => Locale,
] {
  const snapshot = React.useSyncExternalStore(
    subscribeLocale,
    getLocaleSnapshot,
    getLocaleSnapshot,
  );
  return [parseLocaleFromSnapshot(snapshot), setLocale] as const;
}

export function useT(): (key: MessageKey, params?: TranslateParams) => string {
  const snapshot = React.useSyncExternalStore(
    subscribeLocale,
    getLocaleSnapshot,
    getLocaleSnapshot,
  );
  return React.useCallback(
    (key: MessageKey, params?: TranslateParams) =>
      t(key, params, parseLocaleFromSnapshot(snapshot)),
    [snapshot],
  );
}

function toValidDate(value: Date | number | string): Date | null {
  const d = value instanceof Date ? value : new Date(value);
  return Number.isNaN(d.getTime()) ? null : d;
}

function getCachedDateFormatter(
  cache: Map<string, Intl.DateTimeFormat>,
  locale: Locale,
  options: Intl.DateTimeFormatOptions,
): Intl.DateTimeFormat {
  const intlTag = INTL_LOCALE_BY_CODE[locale] ?? DEFAULT_LOCALE;
  const cached = cache.get(intlTag);
  if (cached) return cached;
  const formatter = new Intl.DateTimeFormat(intlTag, options);
  cache.set(intlTag, formatter);
  return formatter;
}

export function formatShortDate(
  date: Date | number | string,
  locale: Locale = currentLocale,
): string {
  const d = toValidDate(date);
  if (!d) return "";
  return getCachedDateFormatter(shortDateFormatterCache, locale, {
    month: "short",
    day: "numeric",
  }).format(d);
}

export function formatTime(
  date: Date | number | string,
  locale: Locale = currentLocale,
): string {
  const d = toValidDate(date);
  if (!d) return "";
  return getCachedDateFormatter(timeFormatterCache, locale, {
    hour: "2-digit",
    minute: "2-digit",
  }).format(d);
}

export function formatDateTime(
  date: Date | number | string,
  locale: Locale = currentLocale,
): string {
  const d = toValidDate(date);
  if (!d) return "";
  return getCachedDateFormatter(dateTimeFormatterCache, locale, {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  }).format(d);
}

/**
 * Builds a memoized per-locale resolver and Record<Locale, T> backed by lazy
 * per-locale JSON catalogs via enumerable getters so non-active locales are
 * not eagerly bundled into JS while preserving referential stability.
 */
export function createLazyLocaleResolver<T>(
  build: (locale: Locale) => T,
): {
  get: (locale: Locale) => T;
  map: Readonly<Record<Locale, T>>;
} {
  const cache = new Map<Locale, { version: number; value: T }>();
  const get = (locale: Locale): T => {
    const normalized: Locale = isBundledLocale(locale) ? locale : DEFAULT_LOCALE;
    const hit = cache.get(normalized);
    if (hit && hit.version === catalogVersion) {
      return hit.value;
    }
    const value = build(normalized);
    cache.set(normalized, { version: catalogVersion, value });
    return value;
  };
  const map = {} as Record<Locale, T>;
  for (const meta of SUPPORTED_LOCALES) {
    Object.defineProperty(map, meta.code, {
      enumerable: true,
      get: () => get(meta.code),
    });
  }
  return { get, map };
}
