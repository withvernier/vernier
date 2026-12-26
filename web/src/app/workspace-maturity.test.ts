import { afterEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  computeWorkspaceMaturity,
  resolveWorkspaceMaturityFromSignals,
  setShowAllPanelsPreference,
  useWorkspaceMaturity,
  WORKSPACE_MATURITY_SIGNAL_KEYS,
  type WorkspaceMaturityInput,
} from "./workspace-maturity";

afterEach(() => {
  setShowAllPanelsPreference(false);
});

describe("computeWorkspaceMaturity organic progressive disclosure", () => {
  it("starts in calm day1_pair layer with all secondary contours hidden on a fresh local project", () => {
    const state = computeWorkspaceMaturity({
      specDocsCount: 0,
      tasks: [{ parts: ["R1"] }],
      activeRunsCount: 1,
      coordinatorMode: "observe",
      mode: "local",
      humanActorsCount: 1,
      externalSignalsCount: 0,
    });

    expect(state.layer).toBe("day1_pair");
    expect(state.signals).toEqual({
      hasSpecs: false,
      hasWaves: false,
      isTeamMode: false,
      hasExternalSignals: false,
      showAllPanels: false,
    });
    expect(state.showBatchControls).toBe(false);
    expect(state.showTerritorySpecs).toBe(false);
    expect(state.showExternalSignals).toBe(false);
    expect(state.showTeamReview).toBe(false);
    expect(state.showAdvancedAutonomy).toBe(false);
  });

  it("transitions to parallel_waves on multi-part task, concurrent runs > 1, or coordinator suggest/armed", () => {
    const byMultiPart = computeWorkspaceMaturity({
      tasks: [{ parts: ["R1", "R2"] }],
    });
    expect(byMultiPart.layer).toBe("parallel_waves");
    expect(byMultiPart.signals.hasWaves).toBe(true);
    expect(byMultiPart.showBatchControls).toBe(true);
    expect(byMultiPart.showAdvancedAutonomy).toBe(true);
    expect(byMultiPart.showTerritorySpecs).toBe(false);
    expect(byMultiPart.showTeamReview).toBe(false);

    const byActiveRuns = computeWorkspaceMaturity({ activeRunsCount: 2 });
    expect(byActiveRuns.layer).toBe("parallel_waves");
    expect(byActiveRuns.signals.hasWaves).toBe(true);
    expect(byActiveRuns.showBatchControls).toBe(true);

    const bySuggest = computeWorkspaceMaturity({ coordinatorMode: "suggest" });
    expect(bySuggest.layer).toBe("parallel_waves");
    expect(bySuggest.signals.hasWaves).toBe(true);

    const byArmed = computeWorkspaceMaturity({ coordinatorMode: "ARMED" });
    expect(byArmed.layer).toBe("parallel_waves");
    expect(byArmed.signals.hasWaves).toBe(true);

    const byObserve = computeWorkspaceMaturity({ coordinatorMode: "observe" });
    expect(byObserve.layer).toBe("day1_pair");
    expect(byObserve.signals.hasWaves).toBe(false);
  });

  it("transitions to team_specs on OpenSpec/ADR/C4 docs, remote mode, or multiple human actors", () => {
    const bySpecCount = computeWorkspaceMaturity({ specDocsCount: 3 });
    expect(bySpecCount.layer).toBe("team_specs");
    expect(bySpecCount.signals.hasSpecs).toBe(true);
    expect(bySpecCount.showTerritorySpecs).toBe(true);
    expect(bySpecCount.showAdvancedAutonomy).toBe(true);
    expect(bySpecCount.showTeamReview).toBe(false);
    expect(bySpecCount.showBatchControls).toBe(false);

    const byOpenspecFlag = computeWorkspaceMaturity({ hasOpenspec: true });
    expect(byOpenspecFlag.layer).toBe("team_specs");
    expect(byOpenspecFlag.showTerritorySpecs).toBe(true);

    const byAdrFlag = computeWorkspaceMaturity({ hasAdrs: true });
    expect(byAdrFlag.layer).toBe("team_specs");
    expect(byAdrFlag.showTerritorySpecs).toBe(true);

    const byC4Flag = computeWorkspaceMaturity({ hasC4Architecture: true });
    expect(byC4Flag.layer).toBe("team_specs");
    expect(byC4Flag.showTerritorySpecs).toBe(true);

    const byRemote = computeWorkspaceMaturity({ mode: "remote" });
    expect(byRemote.layer).toBe("team_specs");
    expect(byRemote.signals.isTeamMode).toBe(true);
    expect(byRemote.showTeamReview).toBe(true);
    expect(byRemote.showTerritorySpecs).toBe(false);

    const byActors = computeWorkspaceMaturity({ humanActorsCount: 2 });
    expect(byActors.layer).toBe("team_specs");
    expect(byActors.signals.isTeamMode).toBe(true);
    expect(byActors.showTeamReview).toBe(true);

    const teamSpecsWithWaves = computeWorkspaceMaturity({
      specDocsCount: 2,
      activeRunsCount: 3,
      mode: "remote",
      externalSignalsCount: 4,
    });
    expect(teamSpecsWithWaves.layer).toBe("team_specs");
    expect(teamSpecsWithWaves.showBatchControls).toBe(true);
    expect(teamSpecsWithWaves.showTerritorySpecs).toBe(true);
    expect(teamSpecsWithWaves.showExternalSignals).toBe(true);
    expect(teamSpecsWithWaves.showTeamReview).toBe(true);
    expect(teamSpecsWithWaves.showAdvancedAutonomy).toBe(true);
  });

  it("reveals external signals contour independently without elevating day1_pair layer", () => {
    const state = computeWorkspaceMaturity({ externalSignalsCount: 2 });
    expect(state.layer).toBe("day1_pair");
    expect(state.signals.hasExternalSignals).toBe(true);
    expect(state.showExternalSignals).toBe(true);
    expect(state.showBatchControls).toBe(false);
    expect(state.showTerritorySpecs).toBe(false);
    expect(state.showTeamReview).toBe(false);
    expect(state.showAdvancedAutonomy).toBe(false);
  });

  it("reveals every secondary contour when showAllPanels is true even in day1_pair", () => {
    const state = computeWorkspaceMaturity({ showAllPanels: true });
    expect(state.layer).toBe("day1_pair");
    expect(state.signals.showAllPanels).toBe(true);
    expect(state.showBatchControls).toBe(true);
    expect(state.showTerritorySpecs).toBe(true);
    expect(state.showExternalSignals).toBe(true);
    expect(state.showTeamReview).toBe(true);
    expect(state.showAdvancedAutonomy).toBe(true);

    const fromSignals = resolveWorkspaceMaturityFromSignals({
      hasSpecs: false,
      hasWaves: false,
      isTeamMode: false,
      hasExternalSignals: false,
      showAllPanels: true,
    });
    expect(fromSignals.layer).toBe("day1_pair");
    expect(fromSignals.showBatchControls).toBe(true);
    expect(fromSignals.showTerritorySpecs).toBe(true);
    expect(fromSignals.showExternalSignals).toBe(true);
    expect(fromSignals.showTeamReview).toBe(true);
    expect(fromSignals.showAdvancedAutonomy).toBe(true);
  });

  it("enforces ADR-0048 zero-human-surveillance invariant (0 behavioral metrics)", () => {
    const forbiddenSurveillanceKeys = [
      "clickSpeed",
      "medianReviewSec",
      "fastStreakMax",
      "dwellMs",
      "sessionDurationMs",
      "rubberStampRisk",
      "reviewFatigue",
      "cooldownRecommended",
      "operatorScore",
      "humanClickRate",
    ];

    const baseline = computeWorkspaceMaturity({ mode: "local" });
    const withInjectedHumanMetrics = computeWorkspaceMaturity({
      mode: "local",
      ...Object.fromEntries(forbiddenSurveillanceKeys.map((k) => [k, 9999])),
    } as WorkspaceMaturityInput);

    expect(withInjectedHumanMetrics).toEqual(baseline);
    expect(Object.keys(baseline.signals).sort()).toEqual(
      [...WORKSPACE_MATURITY_SIGNAL_KEYS].sort(),
    );

    const allOutputKeys = [
      ...Object.keys(baseline),
      ...Object.keys(baseline.signals),
    ].map((k) => k.toLowerCase());
    for (const bad of [
      "rubber",
      "fatigue",
      "cooldown",
      "streak",
      "click",
      "dwell",
      "median",
      "surveillance",
    ]) {
      expect(allOutputKeys.some((k) => k.includes(bad))).toBe(false);
    }
  });

  it("exposes reactive useWorkspaceMaturity hook with showAllPanels preference and override", () => {
    function Probe({ input }: { input: WorkspaceMaturityInput }) {
      const m = useWorkspaceMaturity(input);
      return React.createElement("div", {
        "data-layer": m.layer,
        "data-show-all": String(m.showAllPanels),
        "data-batch": String(m.showBatchControls),
        "data-specs": String(m.showTerritorySpecs),
      });
    }

    const day1Html = renderToStaticMarkup(
      React.createElement(Probe, { input: { mode: "local" } }),
    );
    expect(day1Html).toContain('data-layer="day1_pair"');
    expect(day1Html).toContain('data-show-all="false"');
    expect(day1Html).toContain('data-batch="false"');
    expect(day1Html).toContain('data-specs="false"');

    setShowAllPanelsPreference(true);
    const showAllPrefHtml = renderToStaticMarkup(
      React.createElement(Probe, { input: { mode: "local" } }),
    );
    expect(showAllPrefHtml).toContain('data-layer="day1_pair"');
    expect(showAllPrefHtml).toContain('data-show-all="true"');
    expect(showAllPrefHtml).toContain('data-batch="true"');
    expect(showAllPrefHtml).toContain('data-specs="true"');

    const explicitFalseHtml = renderToStaticMarkup(
      React.createElement(Probe, {
        input: { mode: "local", showAllPanels: false },
      }),
    );
    expect(explicitFalseHtml).toContain('data-show-all="false"');
    expect(explicitFalseHtml).toContain('data-batch="false"');
  });
});
