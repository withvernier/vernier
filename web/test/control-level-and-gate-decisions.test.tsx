import { afterEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { TooltipProvider } from "@/components/ui/tooltip";
import { AgentChatOverlayView } from "@/features/coordinator/agent-chat-overlay";
import {
  axesToControlLevel,
  controlLevelToAxes,
  countRecentAutoGateDecisions,
  normalizeControlLevel,
  overrideCoordinatorAutonomy,
  resolveEffectiveAutonomyAxes,
  undoCoordinatorAutoMerge,
  updateCoordinatorAutonomy,
  vetoCoordinatorAutoMerge,
  type AutonomyAuditEntry,
  type CoordinatorAutonomyStatus,
} from "@/features/coordinator/autonomy-api";
import {
  buildPresetUpdateRequest,
  getAutonomyAxesCopy,
} from "@/features/coordinator/autonomy-axes-copy";
import { applyAutonomyPreset, formatHumanAutonomyLabel, resolveAutonomyPreset } from "@/features/coordinator/autonomy-presets";
import {
  AutonomyCalibrationBanner,
  resolveCalibrationSuggestion,
} from "@/features/coordinator/autonomy-calibration-banner";
import { ChatActionCardMessage } from "@/features/coordinator/chat-action-card-message";
import {
  AutonomyAxesControl,
  ControlLevelInfoMenuBody,
  ControlLevelSelector,
  ControlLevelSwitcherView,
} from "@/features/coordinator/control-level-switcher";
import { ChatActionCardList } from "@/features/coordinator/chat-action-card-message";
import {
  GateDecisionActionBar,
  parseGateDecisionPayload,
} from "@/features/coordinator/gate-decision-card";
import type { CoordinatorActionCardView } from "@/features/coordinator/types";
import { BUNDLED_LOCALES, getLocale, setLocale } from "@/lib/i18n";

const originalFetch = globalThis.fetch;
const initialLocale = getLocale();
const CYRILLIC_RE = /[А-Яа-яЁё]/;

afterEach(() => {
  globalThis.fetch = originalFetch;
  setLocale(initialLocale, { persist: false, notifyBridge: false });
});

function findElementProps(
  node: React.ReactNode,
  predicate: (props: Record<string, unknown>) => boolean,
): Record<string, unknown> | null {
  if (!node || typeof node !== "object") return null;
  if (Array.isArray(node)) {
    for (const item of node) {
      const found = findElementProps(item, predicate);
      if (found) return found;
    }
    return null;
  }
  if (React.isValidElement(node)) {
    const props = (node.props ?? {}) as Record<string, unknown>;
    if (predicate(props)) return props;
    if ("children" in props) {
      const found = findElementProps(props.children as React.ReactNode, predicate);
      if (found) return found;
    }
  }
  return null;
}

function makeAuditEntry(overrides: Partial<AutonomyAuditEntry> = {}): AutonomyAuditEntry {
  return {
    id: 401,
    task_key: "VRN-562",
    part_key: "R1",
    plan_version: 1,
    request_id: 910,
    stage: "A1",
    action: "answer_question",
    actor_id: "coordinator:chief",
    autonomy_mode: "strict",
    risk_tier: "low",
    audit_sampled: false,
    commit_sha: "",
    source_branch: "",
    target_branch: "",
    pre_merge_sha: "",
    merged_sha: "",
    reverted_sha: "",
    status: "recorded",
    veto_until: null,
    reason: "Answered from OpenSpec contract",
    created_at: "2026-12-19T01:00:00Z",
    updated_at: "2026-12-19T01:00:00Z",
    card_id: 501,
    claim_token: null,
    claim_until: null,
    task_id: null,
    followed_recommendation: null,
    gate_snapshot: null,
    overridden_at: null,
    override_actor: "",
    override_reason: "",
    ...overrides,
  };
}

function makeAutonomy(overrides: Partial<CoordinatorAutonomyStatus> = {}): CoordinatorAutonomyStatus {
  return {
    control_level: "a1",
    autonomy_mode: "strict",
    audit_sample_pct: 10,
    merge_veto_seconds: 15,
    calibration: {
      delegated_count: 10,
      override_count: 0,
      override_rate: 0,
      a1_followed_count: 8,
      a1_total_count: 10,
      suggested_level: "a2",
      suggestion_reason: "10 delegated decisions with 0 overrides: consider upgrading to A2.",
    },
    pending_merges: [],
    recent_merges: [],
    audit_log: [],
    rev: 12,
    ...overrides,
  };
}

function makeGateCard(overrides: Partial<CoordinatorActionCardView> = {}): CoordinatorActionCardView {
  return {
    id: 501,
    turn_id: 7,
    kind: "gate_decision",
    priority: 1,
    risk_level: "low",
    status: "auto_executed",
    confidentiality: "public",
    dedupe_key: "gate:501",
    state_digest: "sha256:abc",
    task_key: "VRN-562",
    part_key: "R1",
    title: "Answered A1 clarification on OpenAPI format",
    summary: "Selected JSON output matching ADR-0029 schema contract.",
    rationale: ["ADR-0029 specifies canonical A0-A4 enums", "Matches VRN-562 plan"],
    proposed_action: {
      gate: "A1",
      action: "answer_question",
      letter_id: 77,
      answer: "JSON",
      followed_recommendation: true,
    },
    decided_by: "coordinator:chief",
    created_at: "2026-12-19T01:05:00Z",
    updated_at: "2026-12-19T01:05:00Z",
    ...overrides,
  };
}

describe("Control Level Switcher (A0/A1/A2/A4) and A3 operator-only invariant", () => {
  it("renders A0/A1/A2/A4 options, omits A3 from selector, shows A3 human-only note, and mutates control_level", async () => {
    setLocale("en", { persist: false, notifyBridge: false });
    expect(normalizeControlLevel("a3")).toBe("a3");
    expect(normalizeControlLevel("invalid")).toBe("a0");
    expect(controlLevelToAxes("a0")).toEqual({ autoStage: "manual", maxAutoRisk: "low" });
    expect(controlLevelToAxes("a1")).toEqual({ autoStage: "triage", maxAutoRisk: "low" });
    expect(controlLevelToAxes("a2")).toEqual({ autoStage: "review", maxAutoRisk: "standard" });
    expect(controlLevelToAxes("a3")).toEqual({ autoStage: "review", maxAutoRisk: "all" });
    expect(controlLevelToAxes("a4")).toEqual({ autoStage: "merge", maxAutoRisk: "all" });
    expect(axesToControlLevel("manual", "low")).toBe("a0");
    expect(axesToControlLevel("triage", "low")).toBe("a1");
    expect(axesToControlLevel("review", "standard")).toBe("a2");
    expect(axesToControlLevel("review", "all")).toBe("a3");
    expect(axesToControlLevel("merge", "standard")).toBe("a4");
    for (const loc of BUNDLED_LOCALES) {
      const c = getAutonomyAxesCopy(loc.code);
      expect(c.presets.night_shift.label.length).toBeGreaterThan(0);
      expect(c.guardLabel.toLowerCase()).not.toContain("rubber");
      expect(c.guardLabel.toLowerCase()).not.toContain("усталост");
    }

    const calls: Array<{ url: string; method: string; header: string | null; body?: string }> = [];
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      calls.push({
        url: String(input),
        method: init?.method || "GET",
        header: new Headers(init?.headers).get("X-VRN-Desk"),
        body: typeof init?.body === "string" ? init.body : undefined,
      });
      return new Response(
        JSON.stringify(
          makeAutonomy({
            control_level: "a4",
            auto_stage: "merge",
            max_auto_risk: "standard",
            merge_target_mode: "shift_branch",
            hedwig_policy: "warn",
          }),
        ),
        { status: 200 },
      );
    }) as typeof fetch;

    const futureLease = new Date(Date.now() + 2 * 3_600_000).toISOString();
    const shiftAutonomy = makeAutonomy({
      control_level: "a4",
      auto_stage: "merge",
      max_auto_risk: "standard",
      merge_target_mode: "shift_branch",
      hedwig_policy: "pause",
      lease_until: futureLease,
    });
    const html = renderToStaticMarkup(
      React.createElement(
        TooltipProvider,
        null,
        React.createElement(ControlLevelSwitcherView, {
          autonomy: shiftAutonomy,
          enabled: true,
          busyAction: null,
          autoDecisionsCount: 3,
          onSelectLevel: () => {},
          onUpdateAutonomy: () => {},
        }),
        React.createElement(ControlLevelInfoMenuBody, {
          currentLevel: "a4",
          autonomy: shiftAutonomy,
          disabled: false,
          onSelectLevel: () => {},
          onUpdateAutonomy: () => {},
        }),
      ),
    );

    expect(html).toContain('data-control-level-switcher="true"'); expect(html).toContain('data-control-level-current="a4"');
    expect(html).toContain('data-control-level-trigger="true"'); expect(html).toContain('data-autonomy-lease-badge="true"');
    expect(html).toContain('data-autonomy-preset="manual"'); expect(html).toContain('data-autonomy-preset="at_desk"');
    expect(html).toContain('data-autonomy-preset="night_shift"'); expect(html).toContain('data-auto-stage="manual"');
    expect(html).toContain('data-auto-stage="triage"'); expect(html).toContain('data-auto-stage="review"');
    expect(html).toContain('data-auto-stage="merge"'); expect(html).toContain('data-max-auto-risk="low"');
    expect(html).toContain('data-max-auto-risk="standard"'); expect(html).toContain('data-max-auto-risk="elevated"');
    expect(html).toContain('data-max-auto-risk="all"'); expect(html).toContain('data-merge-target="main"');
    expect(html).toContain('data-merge-target="shift_branch"'); expect(html).toContain('data-lease-option="off"');
    expect(html).toContain('data-lease-option="2h"'); expect(html).toContain('data-lease-option="8h"');
    expect(html).toContain('data-hedwig-policy="off"'); expect(html).toContain('data-hedwig-policy="warn"');
    expect(html).toContain('data-hedwig-policy="pause"'); expect(html).toContain('data-control-level-a0-mandatory="true"');
    expect(html).toContain('data-control-level-auto-badge="3"'); expect(html).toContain("Night shift");
    expect(html).toContain("Agent reliability guard"); expect(html).toContain("A0 machine checks");
    expect(html).toContain("3 auto"); expect(html.toLowerCase()).not.toContain("rubber-stamp");
    expect(html).not.toContain("data-hedwig-indicator"); expect(html).not.toMatch(CYRILLIC_RE);

    let chatOpened = 0;
    let switcherTree: React.ReactNode = null;
    function CaptureSwitcher() {
      switcherTree = ControlLevelSwitcherView({
        autonomy: makeAutonomy({ control_level: "a1" }),
        enabled: true, busyAction: null, autoDecisionsCount: 2,
        onSelectLevel: () => {}, onOpenChat: () => { chatOpened += 1; },
      });
      return switcherTree;
    }
    renderToStaticMarkup(React.createElement(TooltipProvider, null, React.createElement(CaptureSwitcher)));
    (findElementProps(switcherTree, (p) => p["data-control-level-auto-badge"] === 2)!.onClick as () => void)();
    expect(chatOpened).toBe(1);

    let axesTree: React.ReactNode = null;
    function CaptureAxes() {
      axesTree = AutonomyAxesControl({
        axes: resolveEffectiveAutonomyAxes(makeAutonomy({ control_level: "a0" })),
        disabled: false, onUpdateAutonomy: (req) => updateCoordinatorAutonomy(req),
      });
      return axesTree;
    }
    renderToStaticMarkup(React.createElement(TooltipProvider, null, React.createElement(CaptureAxes)));
    (findElementProps(axesTree, (p) => p["data-auto-stage"] === "merge")!.onClick as () => void)();
    (findElementProps(axesTree, (p) => p["data-max-auto-risk"] === "all")!.onClick as () => void)();
    (findElementProps(axesTree, (p) => p["data-merge-target"] === "shift_branch")!.onClick as () => void)();
    (findElementProps(axesTree, (p) => p["data-hedwig-policy"] === "warn")!.onClick as () => void)();
    const selectorTree = ControlLevelSelector({
      currentLevel: "a0", disabled: false, compact: true,
      onSelectLevel: (level) => updateCoordinatorAutonomy({ control_level: level }),
    });
    (findElementProps(selectorTree, (p) => p["data-control-level"] === "a3")!.onClick as () => void)();
    await Promise.resolve();

    expect(calls).toEqual([
      { url: "/api/coordinator/autonomy", method: "PUT", header: "1", body: '{"auto_stage":"merge"}' },
      { url: "/api/coordinator/autonomy", method: "PUT", header: "1", body: '{"max_auto_risk":"all"}' },
      { url: "/api/coordinator/autonomy", method: "PUT", header: "1", body: '{"merge_target_mode":"shift_branch"}' },
      { url: "/api/coordinator/autonomy", method: "PUT", header: "1", body: '{"hedwig_policy":"warn"}' },
      { url: "/api/coordinator/autonomy", method: "PUT", header: "1", body: '{"control_level":"a3"}' },
    ]);
    const nsReq = buildPresetUpdateRequest("night_shift", Date.parse("2026-12-21T00:00:00Z"));
    expect(nsReq).toEqual({
      auto_stage: "merge", max_auto_risk: "standard",
      merge_target_mode: "shift_branch", lease_until: "2026-12-21T08:00:00.000Z",
    });
  });

  it("counts auto-executed gate_decision cards and audit entries for the top-bar badge", () => {
    const cards = [
      makeGateCard({ id: 1, status: "auto_executed" }),
      makeGateCard({ id: 2, status: "veto_pending" }),
      makeGateCard({ id: 3, status: "overridden" }),
      makeGateCard({ id: 4, kind: "plan_proposal", status: "executed" }),
    ];
    expect(countRecentAutoGateDecisions(cards, null)).toBe(2);
    expect(
      countRecentAutoGateDecisions(
        [],
        makeAutonomy({ audit_log: [makeAuditEntry({ id: 11 }), makeAuditEntry({ id: 12, status: "overridden" })] }),
      ),
    ).toBe(1);
  });
});

describe("Visible gate_decision cards and Override / Veto / Undo actions", () => {
  it("renders auto_executed gate_decision cards in Chat and HQ Cards with gate badge, rationale, and 1-click Override", async () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const calls: Array<{ url: string; method: string; header: string | null; body?: string }> = [];
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      calls.push({
        url: String(input),
        method: init?.method || "GET",
        header: new Headers(init?.headers).get("X-VRN-Desk"),
        body: typeof init?.body === "string" ? init.body : undefined,
      });
      return new Response(JSON.stringify(makeAuditEntry({ status: "overridden" })), { status: 200 });
    }) as typeof fetch;

    const card = makeGateCard();
    expect(parseGateDecisionPayload(card.proposed_action)).toEqual({
      gate: "A1",
      action: "answer_question",
      letterId: 77,
      requestId: undefined,
      taskKey: undefined,
      partKey: undefined,
      answer: "JSON",
      followedRecommendation: true,
      sha: undefined,
      reason: undefined,
    });

    const chatHtml = renderToStaticMarkup(
      React.createElement(ChatActionCardMessage, {
        card,
        enabled: true,
        busyAction: null,
        onDecide: () => {},
        onOverrideGateDecision: () => {},
      }),
    );
    expect(chatHtml).toContain('data-action-card-kind="gate_decision"');
    expect(chatHtml).toContain('data-action-card-status="auto_executed"');
    expect(chatHtml).toContain('data-gate-decision-gate="A1"');
    expect(chatHtml).toContain("Auto-executed");
    expect(chatHtml).toContain("Answer clarification");
    expect(chatHtml).toContain("Selected answer: JSON");
    expect(chatHtml).toContain("Agreed with recommendation");
    expect(chatHtml).toContain("ADR-0029 specifies canonical A0-A4 enums");
    expect(chatHtml).toContain('data-gate-decision-override="501"');
    expect(chatHtml).toContain("Override");
    expect(chatHtml).not.toMatch(CYRILLIC_RE);

    const hqHtml = renderToStaticMarkup(
      React.createElement(ChatActionCardList, {
        cards: [card],
        enabled: true,
        busyAction: null,
        onDecide: () => {},
        onOverrideGateDecision: () => {},
      }),
    );
    expect(hqHtml).toContain('data-gate-decision-gate="A1"');
    expect(hqHtml).toContain('data-gate-decision-override="501"');

    const barTree = GateDecisionActionBar({
      card,
      enabled: true,
      busyAction: null,
      onOverride: (req) => overrideCoordinatorAutonomy(req),
    });
    const overrideBtn = findElementProps(barTree, (p) => p["data-gate-decision-override"] === 501);
    expect(overrideBtn).not.toBeNull();
    (overrideBtn!.onClick as () => void)();
    await Promise.resolve();

    expect(calls).toEqual([
      {
        url: "/api/coordinator/autonomy/override",
        method: "POST",
        header: "1",
        body: '{"card_id":501}',
      },
    ]);
  });

  it("wires Veto for veto_pending A4 cards, Undo for merged A4 cards, and hides buttons once overridden", async () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const calls: Array<{ url: string; method: string; body?: string }> = [];
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      calls.push({
        url: String(input),
        method: init?.method || "GET",
        body: typeof init?.body === "string" ? init.body : undefined,
      });
      return new Response(JSON.stringify(makeAuditEntry()), { status: 200 });
    }) as typeof fetch;

    const a4VetoCard = makeGateCard({
      id: 601,
      status: "veto_pending",
      proposed_action: { gate: "A4", action: "merge_result", request_id: 910, sha: "abc1234" },
    });
    const a4MergedCard = makeGateCard({
      id: 602,
      status: "auto_executed",
      proposed_action: { gate: "A4", action: "merge_result", request_id: 911, sha: "def5678" },
    });
    const autonomy = makeAutonomy({
      control_level: "a4",
      autonomy_mode: "green_autopilot",
      pending_merges: [makeAuditEntry({ id: 701, card_id: 601, stage: "A4", status: "veto_pending" })],
      recent_merges: [makeAuditEntry({ id: 702, card_id: 602, stage: "A4", status: "merged", merged_sha: "def5678" })],
    });

    const vetoTree = GateDecisionActionBar({
      card: a4VetoCard,
      enabled: true,
      busyAction: null,
      autonomy,
      onVetoMerge: (id) => vetoCoordinatorAutoMerge(id),
    });
    const vetoBtn = findElementProps(vetoTree, (p) => p["data-gate-decision-veto"] === 601);
    expect(vetoBtn).not.toBeNull();
    (vetoBtn!.onClick as () => void)();

    const undoTree = GateDecisionActionBar({
      card: a4MergedCard,
      enabled: true,
      busyAction: null,
      autonomy,
      onUndoMerge: (id) => undoCoordinatorAutoMerge(id),
    });
    const undoBtn = findElementProps(undoTree, (p) => p["data-gate-decision-undo"] === 602);
    expect(undoBtn).not.toBeNull();
    (undoBtn!.onClick as () => void)();
    await Promise.resolve();

    expect(calls).toEqual([
      { url: "/api/coordinator/autonomy/veto", method: "POST", body: '{"id":701}' },
      { url: "/api/coordinator/autonomy/undo", method: "POST", body: '{"id":702}' },
    ]);

    const overriddenHtml = renderToStaticMarkup(
      React.createElement(ChatActionCardMessage, {
        card: makeGateCard({ id: 603, status: "overridden", decision_note: "Operator selected YAML" }),
        enabled: true,
        busyAction: null,
        initialExpanded: true,
        onDecide: () => {},
        onOverrideGateDecision: () => {},
      }),
    );
    expect(overriddenHtml).toContain("Overridden");
    expect(overriddenHtml).toContain("Operator selected YAML");
    expect(overriddenHtml).not.toContain('data-gate-decision-override="603"');
  });
});

describe("Autonomy Calibration Hint Banner", () => {
  it("renders upgrade suggestion inside Coordinator chat, triggers control_level PUT on click, and rejects A3 suggestions", async () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const a3Suggestion = resolveCalibrationSuggestion(
      makeAutonomy({
        control_level: "a2",
        calibration: {
          delegated_count: 10,
          override_count: 0,
          override_rate: 0,
          a1_followed_count: 5,
          a1_total_count: 5,
          suggested_level: "a3",
        },
      }),
    );
    expect(a3Suggestion?.suggestedLevel).toBe("a3");
    expect(a3Suggestion?.isUpgrade).toBe(true);
    expect(
      resolveCalibrationSuggestion(
        makeAutonomy({
          control_level: "a2",
          calibration: {
            delegated_count: 10,
            override_count: 0,
            override_rate: 0,
            a1_followed_count: 5,
            a1_total_count: 5,
            suggested_level: "a5",
          },
        }),
      ),
    ).toBeNull();
    expect(
      resolveCalibrationSuggestion(
        makeAutonomy({
          control_level: "a1",
          calibration: {
            delegated_count: 3,
            override_count: 0,
            override_rate: 0,
            a1_followed_count: 3,
            a1_total_count: 3,
            suggested_level: "a1",
          },
        }),
      ),
    ).toBeNull();

    const appliedLevels: string[] = [];
    const autonomy = makeAutonomy({ control_level: "a1" });
    const chatOverlayHtml = renderToStaticMarkup(
      React.createElement(AgentChatOverlayView, {
        chiefStatus: null,
        sessions: [],
        selectedSessionId: null,
        onSelectSession: () => {},
        cards: [makeGateCard()],
        chatEntries: [],
        runners: [],
        chiefProfile: "",
        onChangeChiefProfile: () => {},
        enabled: true,
        busyAction: null,
        autonomy,
        onSetControlLevel: (lvl) => {
          appliedLevels.push(lvl);
        },
        onOverrideGateDecision: () => {},
        onWake: () => {},
        onResetSession: () => {},
        onDecideCard: () => {},
        onClose: () => {},
      }),
    );

    expect(chatOverlayHtml).toContain('data-calibration-banner="true"');
    expect(chatOverlayHtml).toContain('data-calibration-direction="upgrade"');
    expect(chatOverlayHtml).toContain('data-calibration-suggested="a2"');
    expect(chatOverlayHtml).toContain("10 delegated");
    expect(chatOverlayHtml).toContain("100% agreement");
    expect(chatOverlayHtml).toContain("Switch to A2");
    expect(chatOverlayHtml).toContain('data-calibration-dismiss="true"');
    expect(chatOverlayHtml).toContain('data-gate-decision-override="501"');
    expect(chatOverlayHtml).not.toMatch(CYRILLIC_RE);

    const calls: Array<{ url: string; method: string; body?: string }> = [];
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      calls.push({
        url: String(input),
        method: init?.method || "GET",
        body: typeof init?.body === "string" ? init.body : undefined,
      });
      return new Response(JSON.stringify(makeAutonomy({ control_level: "a2" })), { status: 200 });
    }) as typeof fetch;

    const bannerHtml = renderToStaticMarkup(
      React.createElement(AutonomyCalibrationBanner, {
        autonomy,
        enabled: true,
        busyAction: null,
        onApplyLevel: (lvl) => updateCoordinatorAutonomy({ control_level: lvl }),
      }),
    );
    expect(bannerHtml).toContain('data-calibration-apply="a2"');

    const suggestion = resolveCalibrationSuggestion(autonomy);
    expect(suggestion?.suggestedLevel).toBe("a2");
    await updateCoordinatorAutonomy({ control_level: suggestion!.suggestedLevel });
    expect(calls).toEqual([
      { url: "/api/coordinator/autonomy", method: "PUT", body: '{"control_level":"a2"}' },
    ]);
  });
  it("resolves 3 human presets, collapses/expands Fine-tune rules, hides A0..A4 on trigger, and emits orthogonal payloads (VRN-1234 R1)", () => {
    expect([resolveAutonomyPreset(null), resolveAutonomyPreset({ auto_stage: "manual", max_auto_risk: "low" }), resolveAutonomyPreset({ auto_stage: "review", max_auto_risk: "low" }), resolveAutonomyPreset({ auto_stage: "accept", max_auto_risk: "low" }), resolveAutonomyPreset({ auto_stage: "merge", max_auto_risk: "low" }), resolveAutonomyPreset({ auto_stage: "review", max_auto_risk: "standard" })]).toEqual(["manual", "manual", "desk", "desk", "safe_auto", "custom"]);
    expect([applyAutonomyPreset("manual"), applyAutonomyPreset("desk"), applyAutonomyPreset("safe_auto")]).toEqual([{ auto_stage: "manual", max_auto_risk: "low", merge_target_mode: "main", clear_lease: true }, { auto_stage: "review", max_auto_risk: "low", merge_target_mode: "main", clear_lease: true }, { auto_stage: "merge", max_auto_risk: "low", merge_target_mode: "main", clear_lease: true }]);
    setLocale("ru", { persist: false, notifyBridge: false }); const desk = makeAutonomy({ control_level: "a2", auto_stage: "review", max_auto_risk: "low", merge_target_mode: "main" }); const deskHtml = renderToStaticMarkup(React.createElement(TooltipProvider, null, React.createElement(ControlLevelSwitcherView, { autonomy: desk, enabled: true, busyAction: null, onSelectLevel: () => {}, onUpdateAutonomy: () => {} }), React.createElement(ControlLevelInfoMenuBody, { currentLevel: "a2", autonomy: desk, disabled: false, onSelectLevel: () => {}, onUpdateAutonomy: () => {} })));
    for (const tok of ['data-autonomy-preset="manual"', 'data-autonomy-preset="desk"', 'data-autonomy-preset="safe_auto"', 'data-autonomy-preset-active="desk"', 'data-autonomy-advanced-toggle="true"', 'data-autonomy-advanced-open="false"', "За столом", "Авто для безопасных", "Тонкая настройка"]) expect(deskHtml).toContain(tok);
    expect([formatHumanAutonomyLabel(resolveEffectiveAutonomyAxes(desk), "ru").label, formatHumanAutonomyLabel(resolveEffectiveAutonomyAxes(desk), "en").label]).toEqual(["За столом", "At the desk"]); expect(deskHtml.match(/<button[^>]*data-control-level-trigger="true"[^>]*>([\s\S]*?)<\/button>/)?.[1]).not.toMatch(/\bA[0-4]\b/);
    setLocale("en", { persist: false, notifyBridge: false }); const customHtml = renderToStaticMarkup(React.createElement(TooltipProvider, null, React.createElement(ControlLevelInfoMenuBody, { currentLevel: "a4", autonomy: makeAutonomy({ control_level: "a4", auto_stage: "merge", max_auto_risk: "elevated" }), disabled: false, onSelectLevel: () => {}, onUpdateAutonomy: () => {} }))); expect(customHtml).toContain('data-autonomy-advanced-open="true"'); expect(customHtml).toContain("Fine-tune rules"); expect(customHtml).not.toMatch(CYRILLIC_RE);
    const submitted: unknown[] = []; let tree: React.ReactNode = null; function Capture() { tree = AutonomyAxesControl({ axes: resolveEffectiveAutonomyAxes(makeAutonomy({ control_level: "a0" })), disabled: false, onUpdateAutonomy: (req) => { submitted.push(req); } }); return tree; } renderToStaticMarkup(React.createElement(TooltipProvider, null, React.createElement(Capture))); (findElementProps(tree, (p) => p["data-autonomy-preset"] === "desk")!.onClick as () => void)(); (findElementProps(tree, (p) => p["data-autonomy-preset"] === "safe_auto")!.onClick as () => void)(); expect(submitted).toEqual([applyAutonomyPreset("desk"), applyAutonomyPreset("safe_auto")]);
  });
});
