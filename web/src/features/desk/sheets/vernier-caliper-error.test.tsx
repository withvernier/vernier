import { afterEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { getLocale, setLocale } from "@/lib/i18n";
import {
  CaliperMergeErrorBanner,
  isExternalMergeDependencyBlock,
  isTransientMergeQueueError,
} from "./vernier-caliper-error";

const INITIAL_LOCALE = getLocale();
const noop = () => {};

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

describe("isTransientMergeQueueError", () => {
  it("detects queue-shift, DB overload/timeout, and l4_interrupted errors case-insensitively", () => {
    const transientErrors = [
      "Состав пакетного слияния изменился до старта проверки",
      "Очередь изменилась: перепроверьте список веток",
      "База данных временно перегружена — повторите позже",
      "pq: canceling statement due to statement timeout (SQLSTATE 57014)",
      "Query failed: Statement Timeout exceeded",
      "merge aborted: L4_INTERRUPTED by newer merge",
      "Проверка слияния прервана из-за обновления main",
      "Batch queue changed before merge started",
      "Database temporarily overloaded; retry shortly",
    ];
    for (const msg of transientErrors) {
      expect(isTransientMergeQueueError(msg)).toBe(true);
    }
  });

  it("returns false for genuine code, test, and merge conflict failures", () => {
    const genuineErrors = [
      "",
      "   ",
      "l4_check_failed: go test ./internal/desk/... failed",
      "CONFLICT (content): Merge conflict in internal/desk/merge/batch.go",
      "cannot merge: working tree has conflicting changes",
      "unit tests failed in web/src/features/desk/batch-merge-dialog.test.tsx",
    ];
    for (const msg of genuineErrors) {
      expect(isTransientMergeQueueError(msg)).toBe(false);
    }
  });
});

describe("CaliperMergeErrorBanner", () => {
  it("hides 'Вернуть с этой ошибкой' on transient queue-shift, SQLSTATE 57014, and l4_interrupted errors while keeping 'Повторить слияние'", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const transientSamples = [
      "Состав пакетного слияния изменился (main ушёл вперёд)",
      "Ошибка БД: SQLSTATE 57014 statement timeout",
      "l4_interrupted: проверка слияния прервана",
    ];

    for (const mergeError of transientSamples) {
      const html = renderToStaticMarkup(
        React.createElement(CaliperMergeErrorBanner, {
          mergeError,
          onRetryMerge: noop,
          onReturnWithError: noop,
          onDismissMergeError: noop,
        }),
      );
      expect(html).toContain('data-merge-error-banner="true"');
      expect(html).toContain('data-merge-error-transient="true"');
      expect(html).toContain("Повторить слияние");
      expect(html).not.toContain("Вернуть с этой ошибкой");
    }
  });

  it("shows both 'Вернуть с этой ошибкой' and 'Повторить слияние' on genuine l4_check_failed and conflict errors", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const genuineSamples = [
      "l4_check_failed: go test failed in internal/desk/merge",
      "CONFLICT (content): Merge conflict in web/src/features/desk/batch-merge-dialog.tsx",
    ];

    for (const mergeError of genuineSamples) {
      const html = renderToStaticMarkup(
        React.createElement(CaliperMergeErrorBanner, {
          mergeError,
          onRetryMerge: noop,
          onReturnWithError: noop,
          onDismissMergeError: noop,
        }),
      );
      expect(html).toContain('data-merge-error-banner="true"');
      expect(html).toContain('data-merge-error-transient="false"');
      expect(html).toContain('data-merge-error-external-block="false"');
      expect(html).toContain("Вернуть с этой ошибкой");
      expect(html).toContain("Повторить слияние");
    }
  });

  it("hides 'Вернуть с этой ошибкой' on external parent dependency blocks while keeping 'Повторить слияние'", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const externalBlockSamples = [
      "VRN-1330 (R1), проверка задачи ещё не завершена.",
      "VRN-1330 (R1), проверка задачи еще не завершена.",
      "VRN-1330 (R1), результат вернули на доработку.",
      "Upstream dependency VRN-1330 is incomplete",
    ];

    for (const mergeError of externalBlockSamples) {
      expect(isExternalMergeDependencyBlock(mergeError)).toBe(true);
      const html = renderToStaticMarkup(
        React.createElement(CaliperMergeErrorBanner, {
          mergeError,
          onRetryMerge: noop,
          onReturnWithError: noop,
          onDismissMergeError: noop,
        }),
      );
      expect(html).toContain('data-merge-error-banner="true"');
      expect(html).toContain('data-merge-error-external-block="true"');
      expect(html).toContain("Повторить слияние");
      expect(html).not.toContain("Вернуть с этой ошибкой");
    }
  });
});

describe("isExternalMergeDependencyBlock", () => {
  it("returns false for empty strings and genuine code/test/conflict failures", () => {
    const nonExternalErrors = [
      "",
      "   ",
      "l4_check_failed: go test ./internal/desk/... failed",
      "CONFLICT (content): Merge conflict in internal/desk/merge/batch.go",
      "unit tests failed in web/src/features/desk/batch-merge-dialog.test.tsx",
    ];
    for (const msg of nonExternalErrors) {
      expect(isExternalMergeDependencyBlock(msg)).toBe(false);
    }
  });
});
