import { afterEach, describe, expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
import { type ActivityTimelineInput, buildActivityTimeline } from "@/lib/activity-timeline";
import { getLocale, setLocale } from "@/lib/i18n";
import { TodayShiftChart } from "./today-shift-chart";

const INITIAL_LOCALE = getLocale();

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

describe("TodayShiftChart SegmentedTrack preset switcher", () => {
  it("renders time range presets via SegmentedTrack and SegmentedItem with semantic tokens", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const base = 1_700_000_000;
    const input: ActivityTimelineInput = {
      window: "6h",
      from: base,
      to: base + 3600,
      now: base + 3600,
      runs: [],
      commits: [],
      friction: {
        returns: 0,
        failed_runs: 0,
        test_guard_fails: 0,
        pending_reviews: 0,
        waivers: 0,
        total_events: 0,
        items: [],
      },
    };
    const model = buildActivityTimeline(input, 300);
    const html = renderToStaticMarkup(
      <TodayShiftChart
        data={input}
        model={model}
        preset="6h"
        onSelectPreset={() => {}}
        onSelectTask={() => {}}
      />,
    );

    expect(html).toContain('data-slot="segmented-track"');
    expect(html).toContain('data-slot="segmented-item"');
    expect(html).toContain('data-active="true"');
    expect(html).toContain('aria-pressed="true"');
    expect(html).toContain('data-today-window-preset="1h"');
    expect(html).toContain('data-today-window-preset="6h"');
    expect(html).toContain('data-today-window-preset="12h"');
    expect(html).toContain('data-today-window-preset="24h"');
    expect(html).toContain('data-today-window-preset="peak"');
    expect(html).toMatch(/data-today-window-preset="peak"[^>]*disabled=""|disabled=""[^>]*data-today-window-preset="peak"/);

    const trackHtml = renderToStaticMarkup(
      <SegmentedTrack>
        <SegmentedItem active>1 ч</SegmentedItem>
        <SegmentedItem active={false}>6 ч</SegmentedItem>
      </SegmentedTrack>,
    );
    expect(trackHtml).not.toContain("dark:bg-black/24");
    expect(trackHtml).not.toContain("white/[0.11]");
    expect(trackHtml).not.toContain("white/[0.08]");
    expect(trackHtml).toContain("color-mix(");
  });
});
