import { afterEach, describe, expect, it } from "bun:test";
import { formatHonestScopeCount } from "@/features/desk/sheets/result-summary-helpers";
import {
  getLocale,
  type Locale,
  type MessageKey,
  plural,
  setLocale,
  t,
  type TranslateParams,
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

type Tier2Locale = "de" | "es" | "fr" | "ja" | "ko" | "pt-BR" | "zh-CN";

const TIER2_LOCALES: readonly Tier2Locale[] = [
  "de",
  "es",
  "fr",
  "ja",
  "ko",
  "pt-BR",
  "zh-CN",
];

const CATALOGS: Record<Locale, Record<string, string>> = {
  en: enMessages,
  ru: ruMessages,
  de: deMessages,
  es: esMessages,
  fr: frMessages,
  ja: jaMessages,
  ko: koMessages,
  "pt-BR": ptBRMessages,
  "zh-CN": zhCNMessages,
};

const BLOCK_KEYS: readonly MessageKey[] = [
  "nav.result",
  "sheet.partWaiting",
  "sheet.planSectionTitle",
  "sheet.planChecks",
  "sheet.planMorePaths",
  "sheet.resultNoSummary",
  "sheet.diffUnified",
  "sheet.diffSplit",
  "sheet.diffViewedCount",
  "sheet.criteriaCountOne",
  "sheet.criteriaCountFew",
  "sheet.criteriaCountMany",
  "sheet.filesCountOne",
  "sheet.filesCountFew",
  "sheet.filesCountMany",
  "rail.archiveClosedCountOne",
  "rail.archiveClosedCountFew",
  "rail.archiveClosedCountMany",
  "stream.statusIdle",
  "timeline.reviewPlanVersionApproved",
  "timeline.reviewPlanVersionReturned",
  "timeline.reviewPlanVersionRejected",
  "sheet.boundariesLabel",
  "sheet.taskDescriptionHeading",
  "sheet.planPathsCountOne",
  "sheet.planPathsCountFew",
  "sheet.planPathsCountMany",
  "sheet.planChecksCountOne",
  "sheet.planChecksCountFew",
  "sheet.planChecksCountMany",
  "sheet.planExpandPart",
  "sheet.resultChangedFiles",
  "sheet.resultAllFilesInDiff",
  "stream.mergeReadyBtn",
];

// True native cognates identical to English spelling in German/Spanish/French.
const COGNATE_KEYS: Partial<Record<Tier2Locale, ReadonlySet<MessageKey>>> = {
  de: new Set(["sheet.planSectionTitle"]),
  es: new Set(["sheet.planSectionTitle"]),
  fr: new Set(["sheet.planSectionTitle"]),
};

const PLACEHOLDER_RE = /\{([a-zA-Z0-9_.-]+)\}/g;

function extractPlaceholders(template: string): string[] {
  return Array.from(
    new Set(Array.from(template.matchAll(PLACEHOLDER_RE), (m) => m[1] ?? "")),
  )
    .filter(Boolean)
    .sort();
}

function makeTr(locale: Locale) {
  return (key: MessageKey, params?: TranslateParams) => t(key, params, locale);
}

function formatPluralKey(
  count: number,
  prefix:
    | "sheet.filesCount"
    | "sheet.dirsCount"
    | "sheet.criteriaCount"
    | "sheet.planPathsCount"
    | "sheet.planChecksCount"
    | "rail.archiveClosedCount",
  locale: Locale,
): string {
  return plural(
    count,
    {
      one: t(`${prefix}One` as MessageKey, undefined, locale),
      few: t(`${prefix}Few` as MessageKey, undefined, locale),
      many: t(`${prefix}Many` as MessageKey, undefined, locale),
      other: t(`${prefix}Many` as MessageKey, undefined, locale),
    },
    locale,
  );
}

const INITIAL_LOCALE = getLocale();

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

describe("Challenge R6 C11: translated task/merge block and plural forms in 7 locales", () => {
  it("translates every key in the block and preserves exact keys and placeholders against en/ru", () => {
    const enKeys = Object.keys(enMessages).sort();
    const ruKeys = Object.keys(ruMessages).sort();
    expect(ruKeys).toEqual(enKeys);

    for (const locale of TIER2_LOCALES) {
      const catalog = CATALOGS[locale];
      expect(Object.keys(catalog).sort()).toEqual(enKeys);

      const cognates = COGNATE_KEYS[locale] ?? new Set<MessageKey>();
      for (const key of BLOCK_KEYS) {
        const value = catalog[key];
        const enValue = enMessages[key];
        const ruValue = ruMessages[key];

        expect(typeof value).toBe("string");
        expect(value.trim().length).toBeGreaterThan(0);
        expect(extractPlaceholders(value)).toEqual(extractPlaceholders(enValue));
        expect(extractPlaceholders(value)).toEqual(extractPlaceholders(ruValue));

        if (!cognates.has(key)) {
          expect({ locale, key, value }).not.toEqual({
            locale,
            key,
            value: enValue,
          });
        }
      }
    }
  });

  it("renders localized Task description and Merge ready (2) labels in all 7 locales", () => {
    const expectedLabels: Record<
      Tier2Locale,
      { taskDescription: string; mergeReadyTwo: string }
    > = {
      de: {
        taskDescription: "Aufgabenbeschreibung",
        mergeReadyTwo: "Bereite mergen (2)",
      },
      es: {
        taskDescription: "Descripción de la tarea",
        mergeReadyTwo: "Fusionar listos (2)",
      },
      fr: {
        taskDescription: "Description de la tâche",
        mergeReadyTwo: "Fusionner les prêts (2)",
      },
      ja: {
        taskDescription: "タスクの説明",
        mergeReadyTwo: "準備完了をマージ (2)",
      },
      ko: {
        taskDescription: "작업 설명",
        mergeReadyTwo: "준비된 항목 병합 (2)",
      },
      "pt-BR": {
        taskDescription: "Descrição da tarefa",
        mergeReadyTwo: "Mesclar prontas (2)",
      },
      "zh-CN": {
        taskDescription: "任务说明",
        mergeReadyTwo: "合并就绪项 (2)",
      },
    };

    for (const locale of TIER2_LOCALES) {
      const heading = t("sheet.taskDescriptionHeading", undefined, locale);
      const mergeBtn = t("stream.mergeReadyBtn", { count: 2 }, locale);

      expect(heading).toBe(expectedLabels[locale].taskDescription);
      expect(heading).not.toBe("Task description");

      expect(mergeBtn).toBe(expectedLabels[locale].mergeReadyTwo);
      expect(mergeBtn).not.toBe("Merge ready (2)");
    }
  });

  it("renders 1 and 2 files, directories, and criteria properly in all 7 locales including CLDR other-only locales (ja, ko, zh-CN)", () => {
    const expected: Record<
      Tier2Locale,
      {
        files: [string, string];
        dirs: [string, string];
        criteria: [string, string];
        paths: [string, string];
        checks: [string, string];
      }
    > = {
      de: {
        files: ["1 Datei", "2 Dateien"],
        dirs: ["1 Verzeichnis", "2 Verzeichnisse"],
        criteria: ["1 Kriterium", "2 Kriterien"],
        paths: ["1 Pfad", "2 Pfade"],
        checks: ["1 Prüfung", "2 Prüfungen"],
      },
      es: {
        files: ["1 archivo", "2 archivos"],
        dirs: ["1 directorio", "2 directorios"],
        criteria: ["1 criterio", "2 criterios"],
        paths: ["1 ruta", "2 rutas"],
        checks: ["1 comprobación", "2 comprobaciones"],
      },
      fr: {
        files: ["1 fichier", "2 fichiers"],
        dirs: ["1 répertoire", "2 répertoires"],
        criteria: ["1 critère", "2 critères"],
        paths: ["1 chemin", "2 chemins"],
        checks: ["1 vérification", "2 vérifications"],
      },
      ja: {
        files: ["1 ファイル", "2 ファイル"],
        dirs: ["1 ディレクトリ", "2 ディレクトリ"],
        criteria: ["1 件の基準", "2 件の基準"],
        paths: ["1 パス", "2 パス"],
        checks: ["1 件のチェック", "2 件のチェック"],
      },
      ko: {
        files: ["1개 파일", "2개 파일"],
        dirs: ["1개 디렉터리", "2개 디렉터리"],
        criteria: ["1개 기준", "2개 기준"],
        paths: ["1개 경로", "2개 경로"],
        checks: ["1개 검사", "2개 검사"],
      },
      "pt-BR": {
        files: ["1 arquivo", "2 arquivos"],
        dirs: ["1 diretório", "2 diretórios"],
        criteria: ["1 critério", "2 critérios"],
        paths: ["1 caminho", "2 caminhos"],
        checks: ["1 verificação", "2 verificações"],
      },
      "zh-CN": {
        files: ["1 个文件", "2 个文件"],
        dirs: ["1 个目录", "2 个目录"],
        criteria: ["1 项标准", "2 项标准"],
        paths: ["1 条路径", "2 条路径"],
        checks: ["1 项检查", "2 项检查"],
      },
    };

    // Avoid preloading "ko" and "fr" via setLocale() before i18n-parity.test.ts
    // asserts their initial lazy-unloaded state; plural(..., locale) exercises
    // Intl.PluralRules(locale) directly for all 7 locales.
    const scopeHelperLocales = new Set<Tier2Locale>([
      "de",
      "es",
      "ja",
      "pt-BR",
      "zh-CN",
    ]);

    for (const locale of TIER2_LOCALES) {
      if (scopeHelperLocales.has(locale)) {
        setLocale(locale, { persist: false, notifyBridge: false });
        const tr = makeTr(locale);

        expect(formatHonestScopeCount(1, [], tr)).toBe(expected[locale].files[0]);
        expect(formatHonestScopeCount(2, [], tr)).toBe(expected[locale].files[1]);
        expect(formatHonestScopeCount(0, ["web/"], tr)).toBe(
          expected[locale].dirs[0],
        );
        expect(formatHonestScopeCount(0, ["web/", "internal/"], tr)).toBe(
          expected[locale].dirs[1],
        );
        expect(formatHonestScopeCount(0, ["web/a.ts"], tr)).toBe(
          expected[locale].paths[0],
        );
        expect(formatHonestScopeCount(0, ["web/a.ts", "web/b.ts"], tr)).toBe(
          expected[locale].paths[1],
        );
      }

      // Direct plural() checks for files, dirs, criteria, paths, checks, archive closed.
      expect(formatPluralKey(1, "sheet.filesCount", locale)).toBe(
        expected[locale].files[0],
      );
      expect(formatPluralKey(2, "sheet.filesCount", locale)).toBe(
        expected[locale].files[1],
      );
      expect(formatPluralKey(1, "sheet.dirsCount", locale)).toBe(
        expected[locale].dirs[0],
      );
      expect(formatPluralKey(2, "sheet.dirsCount", locale)).toBe(
        expected[locale].dirs[1],
      );
      expect(formatPluralKey(1, "sheet.criteriaCount", locale)).toBe(
        expected[locale].criteria[0],
      );
      expect(formatPluralKey(2, "sheet.criteriaCount", locale)).toBe(
        expected[locale].criteria[1],
      );
      expect(formatPluralKey(1, "sheet.planPathsCount", locale)).toBe(
        expected[locale].paths[0],
      );
      expect(formatPluralKey(2, "sheet.planPathsCount", locale)).toBe(
        expected[locale].paths[1],
      );
      expect(formatPluralKey(1, "sheet.planChecksCount", locale)).toBe(
        expected[locale].checks[0],
      );
      expect(formatPluralKey(2, "sheet.planChecksCount", locale)).toBe(
        expected[locale].checks[1],
      );

      // Guard against the C11 English leak ("1 files" on CLDR other-only locales).
      expect(formatPluralKey(1, "sheet.filesCount", locale)).not.toMatch(/\bfiles?\b/i);
      expect(formatPluralKey(1, "sheet.criteriaCount", locale)).not.toMatch(
        /\bcriteri(on|a)\b/i,
      );
      expect(formatPluralKey(1, "rail.archiveClosedCount", locale)).not.toContain(
        "closed task",
      );
      expect(formatPluralKey(2, "rail.archiveClosedCount", locale)).not.toContain(
        "closed tasks",
      );
    }
  });
});
