import type enMessages from "./locales/en.json";

export type Locale =
  | "en"
  | "ru"
  | "zh-CN"
  | "ja"
  | "de"
  | "es"
  | "fr"
  | "ko"
  | "pt-BR";

export type BundledLocale = "en" | "ru";

export interface LocaleMetadata {
  code: Locale;
  nativeName: string;
  englishName: string;
  shortLabel: string;
  tier: 1 | 2;
  bundled: boolean;
}

export const SUPPORTED_LOCALES: readonly LocaleMetadata[] = [
  {
    code: "en",
    nativeName: "English",
    englishName: "English",
    shortLabel: "EN",
    tier: 1,
    bundled: true,
  },
  {
    code: "ru",
    nativeName: "Русский",
    englishName: "Russian",
    shortLabel: "RU",
    tier: 1,
    bundled: true,
  },
  {
    code: "zh-CN",
    nativeName: "简体中文",
    englishName: "Chinese (Simplified)",
    shortLabel: "ZH",
    tier: 2,
    bundled: false,
  },
  {
    code: "ja",
    nativeName: "日本語",
    englishName: "Japanese",
    shortLabel: "JA",
    tier: 2,
    bundled: false,
  },
  {
    code: "de",
    nativeName: "Deutsch",
    englishName: "German",
    shortLabel: "DE",
    tier: 2,
    bundled: false,
  },
  {
    code: "es",
    nativeName: "Español",
    englishName: "Spanish",
    shortLabel: "ES",
    tier: 2,
    bundled: false,
  },
  {
    code: "fr",
    nativeName: "Français",
    englishName: "French",
    shortLabel: "FR",
    tier: 2,
    bundled: false,
  },
  {
    code: "ko",
    nativeName: "한국어",
    englishName: "Korean",
    shortLabel: "KO",
    tier: 2,
    bundled: false,
  },
  {
    code: "pt-BR",
    nativeName: "Português (Brasil)",
    englishName: "Portuguese (Brazil)",
    shortLabel: "PT",
    tier: 2,
    bundled: false,
  },
] as const;

export const BUNDLED_LOCALES: readonly LocaleMetadata[] =
  SUPPORTED_LOCALES.filter((item) => item.bundled);

export const LOCALE_METADATA_BY_CODE: Record<Locale, LocaleMetadata> =
  Object.fromEntries(
    SUPPORTED_LOCALES.map((item) => [item.code, item]),
  ) as Record<Locale, LocaleMetadata>;

export type MessageKey = keyof typeof enMessages;

export type Messages = Record<MessageKey, string>;

export type TranslateParams = Record<
  string,
  string | number | boolean | null | undefined
>;

export interface PluralForms {
  zero?: string;
  one: string;
  two?: string;
  few?: string;
  many?: string;
  other: string;
}
