import { afterEach, beforeEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import type { DeskCheckOutcome } from "@/api/desk/types";
import { ChatLiveAgentsDock } from "@/features/coordinator/chat-live-agents-dock";
import {
  type CoordinatorStatusResponse,
  type Dispatch,
  formatIdleDuration,
} from "@/features/coordinator/types";
import { UnifiedCheckRow } from "@/features/desk/sheets/result-checks-section";
import { formatDurationHuman } from "@/features/desk/sheets/result-summary-helpers";
import {
  formatArtifactBytes,
  type ReviewArtifact,
} from "@/features/desk/sheets/review-artifacts-model";
import { getLocale, INTL_LOCALE_BY_CODE, type Locale, setLocale, t } from "@/lib/i18n";

const BASE_ISO = "2026-03-01T01:15:00Z";
const BASE_MS = Date.parse(BASE_ISO);
const CYRILLIC_RE = /[а-яА-ЯёЁ]/;

let previousLocale: Locale;

beforeEach(() => {
  previousLocale = getLocale();
});

afterEach(() => {
  setLocale(previousLocale, { persist: false, notifyBridge: false });
});

function expectedIntlDuration(ms: number, locale: Locale): string {
  const intlTag = INTL_LOCALE_BY_CODE[locale];
  if (ms < 1000) {
    return new Intl.NumberFormat(intlTag, {
      style: "unit",
      unit: "millisecond",
      unitDisplay: "short",
      maximumFractionDigits: 0,
    }).format(Math.round(ms));
  }
  return new Intl.NumberFormat(intlTag, {
    style: "unit",
    unit: "second",
    unitDisplay: "short",
    minimumFractionDigits: 1,
    maximumFractionDigits: 1,
  }).format(ms / 1000);
}

function expectedIntlBytes(bytes: number, locale: Locale): string {
  const intlTag = INTL_LOCALE_BY_CODE[locale];
  if (bytes < 1024) {
    return new Intl.NumberFormat(intlTag, {
      style: "unit",
      unit: "byte",
      unitDisplay: "short",
      maximumFractionDigits: 0,
    }).format(Math.round(bytes));
  }
  if (bytes < 1024 * 1024) {
    return new Intl.NumberFormat(intlTag, {
      style: "unit",
      unit: "kilobyte",
      unitDisplay: "short",
      minimumFractionDigits: 1,
      maximumFractionDigits: 1,
    }).format(bytes / 1024);
  }
  return new Intl.NumberFormat(intlTag, {
    style: "unit",
    unit: "megabyte",
    unitDisplay: "short",
    minimumFractionDigits: 1,
    maximumFractionDigits: 1,
  }).format(bytes / (1024 * 1024));
}

describe("R6 C5 locale-aware duration, byte size, and decimal formatting", () => {
  it("formats 3660s idle duration using locale units for en, de, ja, and preserves ru", () => {
    const nowMs = BASE_MS + 3660 * 1000;

    expect(formatIdleDuration(BASE_ISO, nowMs, "en")).toBe("1h 1m");
    expect(formatIdleDuration(BASE_ISO, nowMs, "de")).toBe("1 Std. 1 Min.");
    expect(formatIdleDuration(BASE_ISO, nowMs, "ja")).toBe("1時間1分");
    expect(formatIdleDuration(BASE_ISO, nowMs, "ru")).toBe("1ч 1м");

    for (const locale of ["en", "de", "ja", "fr", "es", "ko", "pt-BR", "zh-CN"] as const) {
      setLocale(locale, { persist: false, notifyBridge: false });
      const hm = formatIdleDuration(BASE_ISO, nowMs);
      expect(hm).toBe(t("today.shift.durationHm", { hours: 1, minutes: 1 }, locale));
      expect(CYRILLIC_RE.test(hm)).toBe(false);

      const exactHour = formatIdleDuration(BASE_ISO, BASE_MS + 3600 * 1000);
      expect(CYRILLIC_RE.test(exactHour)).toBe(false);
      expect(exactHour).toContain("1");

      const minsOnly = formatIdleDuration(BASE_ISO, BASE_MS + 15 * 60 * 1000);
      expect(minsOnly).toBe(t("today.shift.durationM", { minutes: 15 }, locale));
      expect(CYRILLIC_RE.test(minsOnly)).toBe(false);

      const secsOnly = formatIdleDuration(BASE_ISO, BASE_MS + 45 * 1000);
      expect(secsOnly).toBe(t("today.shift.durationS", { seconds: 45 }, locale));
      expect(CYRILLIC_RE.test(secsOnly)).toBe(false);
    }
  });

  it("formats 1536 bytes with Intl units and locale decimal separator for non-ru, preserving ru", () => {
    expect(formatArtifactBytes(1536, "en")).toBe(expectedIntlBytes(1536, "en"));
    expect(formatArtifactBytes(1536, "de")).toBe(expectedIntlBytes(1536, "de"));
    expect(formatArtifactBytes(1536, "ja")).toBe(expectedIntlBytes(1536, "ja"));
    expect(formatArtifactBytes(1536, "ru")).toBe("1.5 КБ");

    expect(formatArtifactBytes(1536, "de")).toContain(",");
    expect(formatArtifactBytes(1536, "en")).toContain(".");
    expect(formatArtifactBytes(1536, "ja")).toContain(".");

    for (const locale of ["en", "de", "ja", "fr", "es", "ko", "pt-BR", "zh-CN"] as const) {
      setLocale(locale, { persist: false, notifyBridge: false });
      const kb = formatArtifactBytes(1536);
      const b = formatArtifactBytes(512);
      const mb = formatArtifactBytes(2 * 1024 * 1024);
      const neg = formatArtifactBytes(-1);
      expect(kb).toBe(expectedIntlBytes(1536, locale));
      expect(b).toBe(expectedIntlBytes(512, locale));
      expect(mb).toBe(expectedIntlBytes(2 * 1024 * 1024, locale));
      expect(neg).toBe(expectedIntlBytes(0, locale));
      expect(CYRILLIC_RE.test(kb)).toBe(false);
      expect(CYRILLIC_RE.test(b)).toBe(false);
      expect(CYRILLIC_RE.test(mb)).toBe(false);
    }
  });

  it("formats 1500 ms and sub-second durations via Intl.NumberFormat across en, ru, de, ja", () => {
    expect(formatDurationHuman(1500, "ru")).toBe("1,5 с");
    expect(formatDurationHuman(500, "ru")).toBe("500 мс");
    expect(formatDurationHuman(0, "ru")).toBe("");
    expect(formatDurationHuman(null, "en")).toBe("");

    for (const locale of ["en", "ru", "de", "ja", "fr", "es", "ko", "pt-BR", "zh-CN"] as const) {
      setLocale(locale, { persist: false, notifyBridge: false });
      const sec = formatDurationHuman(1500);
      const ms = formatDurationHuman(500);
      expect(sec).toBe(expectedIntlDuration(1500, locale));
      expect(ms).toBe(expectedIntlDuration(500, locale));
      if (locale !== "ru") {
        expect(CYRILLIC_RE.test(sec)).toBe(false);
        expect(CYRILLIC_RE.test(ms)).toBe(false);
      }
    }
  });

  it("renders localized elapsed time in ChatLiveAgentsDock for dispatches and manual runs", () => {
    const nowMs = BASE_MS + 3660 * 1000;
    const dispatch: Dispatch = {
      id: 501,
      task_key: "VRN-1014",
      part_key: "R2",
      task_title: "Localize units",
      plan_version: 1,
      status: "running",
      priority: 1,
      profile_id: "codex",
      started_at: BASE_ISO,
      created_at: BASE_ISO,
      updated_at: BASE_ISO,
      paths: ["web/src/features/coordinator/types.ts"],
    };
    const status: CoordinatorStatusResponse = {
      mode: "auto",
      max_parallel: 3,
      wave_budget: 10,
      wave_used: 1,
      default_profile: "codex",
      paused_by_breaker: false,
      rev: 1,
      active_count: 1,
      ready_count: 0,
      stalled_count: 0,
      total_active_runs: 2,
      runners: [],
      waiting: [],
      dispatches: [dispatch],
      manual_runs: [
        {
          run_id: 1400,
          task_key: "VRN-1014",
          part_key: "R2",
          title: "Manual check",
          holder: "worker-1",
          branch: "feat/vrn-1014-r2",
          started_at: BASE_ISO,
        },
      ],
    };

    const cases: Array<[Locale, string]> = [
      ["en", "1h 1m"],
      ["de", "1 Std. 1 Min."],
      ["ja", "1時間1分"],
      ["ru", "1ч 1м"],
    ];

    for (const [locale, expected] of cases) {
      setLocale(locale, { persist: false, notifyBridge: false });
      const html = renderToStaticMarkup(
        React.createElement(ChatLiveAgentsDock, {
          status,
          runners: [],
          enabled: true,
          busyAction: null,
          nowMs,
          initialExpanded: true,
        }),
      );
      expect(html.split(expected).length - 1).toBeGreaterThanOrEqual(2);
      if (locale !== "ru") {
        expect(html).not.toContain("1ч 1м");
      }
    }
  });

  it("renders localized check duration and artifact byte size in UnifiedCheckRow", () => {
    const outcome: DeskCheckOutcome = {
      source: "evaluate",
      check_key: "unit",
      passed: true,
      exit_code: 0,
      duration_ms: 1500,
    };
    const artifact: ReviewArtifact = {
      id: 99,
      request_id: 10,
      task_key: "VRN-1014",
      part_key: "R2",
      tree_sha: "abcdef12",
      kind: "command_log",
      provenance: "agent_uploaded",
      caption: "evaluate pass: unit",
      group_key: "",
      variant: "",
      media_type: "text/plain",
      size_bytes: 1536,
      blob_sha256: "0".repeat(64),
      content_url: "/api/review-artifacts/99/content",
      created_at: BASE_ISO,
    };

    for (const locale of ["en", "ru", "de", "ja"] as const) {
      setLocale(locale, { persist: false, notifyBridge: false });
      const html = renderToStaticMarkup(
        React.createElement(UnifiedCheckRow, {
          scenario: "unit",
          state: "passed",
          outcome,
          artifact,
        }),
      );
      expect(html).toContain(expectedIntlDuration(1500, locale));
      const expectedSize = locale === "ru" ? "1.5 КБ" : expectedIntlBytes(1536, locale);
      expect(html).toContain(expectedSize);
      if (locale !== "ru") {
        expect(html).not.toContain("1.5 КБ");
        expect(html).not.toContain("1.5 с");
      }
    }
  });
});
