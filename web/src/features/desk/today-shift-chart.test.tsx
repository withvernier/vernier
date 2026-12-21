import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import type { ActivityTimelineOversight } from "@/api/generated/model/activityTimelineOversight";
import { getLocale, setLocale } from "@/lib/i18n";
import { TodayShiftOverlay } from "./today-shift-overlay";
import { TodayShiftOversight } from "./today-shift-oversight";

const INITIAL_LOCALE = getLocale();

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

describe("TodayShiftOversight", () => {
  it("renders nothing when oversight payload is absent", () => {
    expect(renderToStaticMarkup(<TodayShiftOversight oversight={undefined} />)).toBe("");
    expect(renderToStaticMarkup(<TodayShiftOversight oversight={null} />)).toBe("");
  });

  it("renders calm empty state when decisions_total is zero", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const empty: ActivityTimelineOversight = {
      decisions_total: 0,
      approved_count: 0,
      interventions_count: 0,
      intervention_rate: 0,
      median_review_sec: 0,
      fast_streak_max: 0,
      rubber_stamp_risk: "low",
      cooldown_recommended: false,
    };
    const html = renderToStaticMarkup(<TodayShiftOversight oversight={empty} />);
    expect(html).toContain('data-today-oversight-card="true"');
    expect(html).toContain('data-oversight-empty="true"');
    expect(html).toContain("No operator decisions recorded in this window.");
    expect(html).not.toContain('data-oversight-cooldown="true"');
  });

  it("renders healthy low-risk oversight metrics without cooldown banner", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const healthy: ActivityTimelineOversight = {
      decisions_total: 8,
      approved_count: 6,
      interventions_count: 2,
      intervention_rate: 0.25,
      median_review_sec: 72,
      fast_streak_max: 1,
      rubber_stamp_risk: "low",
      cooldown_recommended: false,
    };
    const html = renderToStaticMarkup(<TodayShiftOversight oversight={healthy} />);
    expect(html).toContain('data-today-oversight-card="true"');
    expect(html).toContain('data-oversight-risk="low"');
    expect(html).toContain("1m 12s");
    expect(html).toContain("25%");
    expect(html).toContain("Low");
    expect(html).not.toContain('data-oversight-cooldown="true"');
    // Strictly semantic theme tokens: no hardcoded Tailwind palette or hex colors.
    expect(html).not.toMatch(/emerald-|amber-|red-|#[0-9a-fA-F]{3,6}/);
  });

  it("renders high-risk rubber-stamp indicator and cooldown notice", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const fatigued: ActivityTimelineOversight = {
      decisions_total: 9,
      approved_count: 9,
      interventions_count: 0,
      intervention_rate: 0,
      median_review_sec: 9,
      fast_streak_max: 6,
      rubber_stamp_risk: "high",
      cooldown_recommended: true,
    };
    const html = renderToStaticMarkup(<TodayShiftOversight oversight={fatigued} />);
    expect(html).toContain('data-oversight-risk="high"');
    expect(html).toContain('data-oversight-cooldown="true"');
    expect(html).toContain("9s");
    expect(html).toContain("0%");
    expect(html).toContain("High");
    expect(html).toContain("Review Cooldown");
    expect(html).toContain("text-danger-fg");
    expect(html).toContain("border-warning-border");
    expect(html).not.toMatch(/emerald-|amber-|red-|#[0-9a-fA-F]{3,6}/);
  });

  it("renders elevated risk with semantic warning tone", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const elevated: ActivityTimelineOversight = {
      decisions_total: 5,
      approved_count: 4,
      interventions_count: 1,
      intervention_rate: 0.2,
      median_review_sec: 19,
      fast_streak_max: 3,
      rubber_stamp_risk: "elevated",
      cooldown_recommended: false,
    };
    const html = renderToStaticMarkup(<TodayShiftOversight oversight={elevated} />);
    expect(html).toContain('data-oversight-risk="elevated"');
    expect(html).toContain("Elevated");
    expect(html).toContain("text-warning-fg");
    expect(html).not.toContain('data-oversight-cooldown="true"');
  });

  it("integrates TodayShiftOversight into TodayShiftOverlay demo mode", () => {
    const qc = new QueryClient();
    const html = renderToStaticMarkup(
      React.createElement(
        QueryClientProvider,
        { client: qc },
        React.createElement(TodayShiftOverlay, {
          isLive: false,
          onClose: () => {},
          onOpenEntity: () => {},
        }),
      ),
    );
    expect(html).toContain('data-today-shift-overlay="true"');
    expect(html).toContain('data-today-oversight-card="true"');
    expect(html).toContain('data-oversight-risk="low"');
  });
});
