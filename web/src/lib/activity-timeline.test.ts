import { describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { TodayShiftOverlay } from "@/features/desk/today-shift-overlay";
import { mapPointerToTimelineTs } from "@/features/desk/today-shift-chart";
import {
  buildActivityTimeline,
  formatClockHM,
  formatClockHMS,
  sampleAtTimestamp,
  type ActivityTimelineInput,
} from "./activity-timeline";

function makeBaseInput(overrides: Partial<ActivityTimelineInput> = {}): ActivityTimelineInput {
  return {
    window: "6h",
    from: 1_700_000_000,
    to: 1_700_003_600,
    now: 1_700_003_600,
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
    ...overrides,
  };
}

describe("activity-timeline pure calculations", () => {
  it("handles an empty shift cleanly with zero KPIs and valid grid buckets", () => {
    const model = buildActivityTimeline(makeBaseInput(), 300);
    expect(model.buckets.length).toBeGreaterThan(0);
    expect(model.maxAgents).toBe(0);
    expect(model.maxCommits10m).toBe(0);
    expect(model.kpi.wallMinutes).toBe(0);
    expect(model.kpi.agentMinutes).toBe(0);
    expect(model.kpi.effectiveParallelism).toBe(0);
    expect(model.kpi.peakConcurrency).toBe(0);
    expect(model.kpi.peakTs).toBeNull();
    expect(model.kpi.totalCommits).toBe(0);
    expect(model.hourlyRows).toEqual([]);

    const sample = sampleAtTimestamp(makeBaseInput(), 1_700_001_000);
    expect(sample.concurrentAgents).toBe(0);
    expect(sample.activeRuns).toEqual([]);
    expect(sample.commitsWindow10m).toBe(0);
  });

  it("computes overlapping runs, active open runs (end_ts=null), peak concurrency, and effective parallelism", () => {
    const base = 1_700_000_000;
    const input = makeBaseInput({
      from: base,
      to: base + 3600,
      now: base + 3600,
      runs: [
        // Run 1: 0..1800 (30m)
        { id: "run-1", task: "VRN-768", part: "R1", holder: "codex-1", status: "submitted", start_ts: base, end_ts: base + 1800 },
        // Run 2: 600..2400 (30m) -> overlaps Run 1 during 600..1800
        { id: "run-2", task: "VRN-769", part: "R1", holder: "claude-1", status: "submitted", start_ts: base + 600, end_ts: base + 2400 },
        // Run 3: 1200..null (open, 40m until now=3600) -> 3-way peak during 1200..1800
        { id: "run-3", task: "VRN-775", part: "R1", holder: "agy-1", status: "running", start_ts: base + 1200, end_ts: null },
      ],
    });

    const model = buildActivityTimeline(input, 300);
    expect(model.kpi.peakConcurrency).toBe(3);
    expect(model.kpi.peakTs).toBe(base + 1200);
    expect(Math.round(model.kpi.agentMinutes)).toBe(100);
    expect(Math.round(model.kpi.wallMinutes)).toBe(60);
    expect(Math.abs(model.kpi.effectiveParallelism - 100 / 60) < 0.001).toBe(true);
    expect(model.kpi.activeNowCount).toBe(1);
    expect(model.maxAgents).toBe(3);

    // At peak moment (base + 1500), all 3 runs are active.
    const peakSample = sampleAtTimestamp(input, base + 1500);
    expect(peakSample.concurrentAgents).toBe(3);
    expect(peakSample.activeRuns.map((r) => r.task)).toEqual(["VRN-768", "VRN-769", "VRN-775"]);

    // At base + 3600 (now), only open run-3 is active.
    const endSample = sampleAtTimestamp(input, base + 3600);
    expect(endSample.concurrentAgents).toBe(1);
    expect(endSample.activeRuns[0]?.task).toBe("VRN-775");
  });

  it("does not double-count back-to-back runs sharing the exact boundary timestamp", () => {
    const base = 1_700_000_000;
    const input = makeBaseInput({
      from: base,
      to: base + 1200,
      now: base + 1200,
      runs: [
        { id: "run-1", task: "VRN-101", part: "R1", holder: "a", status: "submitted", start_ts: base, end_ts: base + 600 },
        { id: "run-2", task: "VRN-102", part: "R1", holder: "a", status: "submitted", start_ts: base + 600, end_ts: base + 1200 },
      ],
    });

    const model = buildActivityTimeline(input, 300);
    expect(model.kpi.peakConcurrency).toBe(1);
    expect(Math.abs(model.kpi.effectiveParallelism - 1) < 0.0001).toBe(true);
    expect(sampleAtTimestamp(input, base + 600).activeRuns.map((r) => r.task)).toEqual(["VRN-102"]);
  });

  it("computes rolling +-5 minute commit window and hourly delivery rows with merge vs non-merge counts", () => {
    // Align to exact UTC hour boundary so hourly buckets are deterministic.
    const hour0 = Math.floor(1_700_000_000 / 3600) * 3600;
    const hour1 = hour0 + 3600;
    const input = makeBaseInput({
      from: hour0,
      to: hour1 + 3599,
      now: hour1 + 3599,
      commits: [
        { sha: "1111111aaaa", short_sha: "1111111", ts: hour0 + 600, is_merge: false, subject: "feat: VRN-701 part A", task: "VRN-701" },
        { sha: "2222222bbbb", short_sha: "2222222", ts: hour0 + 800, is_merge: true, subject: "Merge VRN-701 into main", task: "VRN-701" },
        { sha: "3333333cccc", short_sha: "3333333", ts: hour0 + 1400, is_merge: false, subject: "fix: VRN-702 hotfix", task: "VRN-702" },
        { sha: "4444444dddd", short_sha: "4444444", ts: hour1 + 120, is_merge: false, subject: "feat: VRN-703 wave 2", task: "VRN-703" },
      ],
    });

    const model = buildActivityTimeline(input, 300);
    expect(model.kpi.totalCommits).toBe(4);
    expect(model.kpi.nonMergeCommits).toBe(3);
    expect(model.kpi.mergeCommits).toBe(1);
    expect(model.hourlyRows.length).toBe(2);
    expect({
      total: model.hourlyRows[0].total,
      nonMerge: model.hourlyRows[0].nonMerge,
      merge: model.hourlyRows[0].merge,
      tasks: model.hourlyRows[0].tasks,
    }).toEqual({
      total: 3,
      nonMerge: 2,
      merge: 1,
      tasks: ["VRN-701", "VRN-702"],
    });
    expect({
      total: model.hourlyRows[1].total,
      nonMerge: model.hourlyRows[1].nonMerge,
      merge: model.hourlyRows[1].merge,
      tasks: model.hourlyRows[1].tasks,
    }).toEqual({
      total: 1,
      nonMerge: 1,
      merge: 0,
      tasks: ["VRN-703"],
    });

    // At hour0 + 700, +-300s covers [400, 1000] -> first two commits only.
    const sample = sampleAtTimestamp(input, hour0 + 700);
    expect(sample.commitsWindow10m).toBe(2);
    expect(sample.commits.map((c) => c.short_sha)).toEqual(["1111111", "2222222"]);
  });

  it("formats clock labels consistently", () => {
    const sampleTs = 1_700_000_000;
    expect(formatClockHMS(sampleTs)).toMatch(/^\d{2}:\d{2}:\d{2}$/);
    expect(formatClockHM(sampleTs)).toMatch(/^\d{2}:\d{2}$/);
  });

  it("renders TodayShiftOverlay with chart, scrubber, hourly delivery table, and shift friction card", () => {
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
    expect(html).toContain('data-today-shift-chart="true"');
    expect(html).toContain('data-today-scrubber="true"');
    expect(html).toContain('data-today-scrubber-card="true"');
    expect(html).toContain('data-today-hourly-table="true"');
    expect(html).toContain('data-today-friction-card="true"');
    expect(html).toContain('data-today-window-preset="peak"');
    expect(html).toContain("VRN-775");
    expect(html).toContain("var(--l4-bar)");
    expect(html).toContain("var(--l3-bar)");
    expect(html).not.toContain("#10b981");
    expect(html).not.toContain("#d97706");
    expect(html).not.toContain('id="todayAgentsFill"');
    expect(html).not.toContain('id="todayCommitsFill"');
  });

  it("maps pointer clientX accurately with plot padding and SVG letterboxing", () => {
    // 1:1 container matching viewBox (1080x228, PAD_L=40, PAD_R=40 => plot width 1000)
    expect(mapPointerToTimelineTs({
      clientX: 140,
      rect: { left: 100, width: 1080, height: 228 },
      svgWidth: 1080,
      svgHeight: 228,
      from: 1000,
      to: 2000,
    })).toBe(1000);
    expect(mapPointerToTimelineTs({
      clientX: 640,
      rect: { left: 100, width: 1080, height: 228 },
      svgWidth: 1080,
      svgHeight: 228,
      from: 1000,
      to: 2000,
    })).toBe(1500);
    // Wide container letterboxing (rect 1200x228, viewBox 880x228 => 160px margin each side + 40px padLeft = 200px)
    expect(mapPointerToTimelineTs({
      clientX: 200,
      rect: { left: 0, width: 1200, height: 228 },
      svgWidth: 880,
      svgHeight: 228,
      from: 1000,
      to: 1800,
    })).toBe(1000);
    expect(mapPointerToTimelineTs({
      clientX: 600,
      rect: { left: 0, width: 1200, height: 228 },
      svgWidth: 880,
      svgHeight: 228,
      from: 1000,
      to: 1800,
    })).toBe(1400);
  });
});
