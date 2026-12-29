import { afterEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { TooltipProvider } from "@/components/ui/tooltip";
import { getLocale, setLocale } from "@/lib/i18n";
import type { CoordinatorAutonomyStatus } from "./autonomy-api";
import { ChatLiveAgentsDock } from "./chat-live-agents-dock";
import { countRecentFailures, sortRecentDispatches } from "./chat-live-agents-history";
import type { CoordinatorStatusResponse, DetectedRunner, Dispatch } from "./types";

const INITIAL_LOCALE = getLocale();

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

function makeRunner(): DetectedRunner {
  return {
    id: "agy-medium",
    label: "Antigravity Medium",
    binary: "agy",
    available: true,
    hook_supported: true,
    hook_status: "ready",
    default: true,
    builtin: true,
    profile: {
      label: "Antigravity Medium",
      binary: "agy",
      args: ["--output-format", "stream-json"],
      parser: "claude_jsonl",
      prompt_mode: "arg",
      enabled: true,
    },
  };
}

function makeDispatch(overrides: Partial<Dispatch> = {}): Dispatch {
  return {
    id: 201,
    task_key: "VRN-1394",
    part_key: "R1",
    task_title: "Поддержка репозиториев без openspec",
    plan_version: 1,
    profile_id: "agy-medium",
    status: "failed",
    priority: 1,
    work_run_id: 2996,
    branch: "coord/vrn-1394-r1",
    created_at: "2026-12-29T08:50:00Z",
    started_at: "2026-12-29T08:51:00Z",
    ended_at: "2026-12-29T08:53:00Z",
    updated_at: "2026-12-29T08:53:00Z",
    error_message: "exit status 1: Eligibility check failed",
    paths: ["internal/agentcli/codecheck/catalog.go"],
    ...overrides,
  };
}

function makeStatus(overrides: Partial<CoordinatorStatusResponse> = {}): CoordinatorStatusResponse {
  return {
    mode: "armed",
    max_parallel: 2,
    wave_budget: 10,
    wave_used: 2,
    default_profile: "agy-medium",
    paused_by_breaker: false,
    rev: 15055,
    active_count: 0,
    ready_count: 0,
    stalled_count: 0,
    total_active_runs: 0,
    dispatches: [],
    manual_runs: [],
    waiting: [],
    runners: [makeRunner()],
    ...overrides,
  };
}

function makeAutonomy(): CoordinatorAutonomyStatus {
  return {
    autonomy_mode: "semi_auto",
    control_level: "a4",
    audit_sample_pct: 10,
    merge_veto_seconds: 15,
    pending_merges: [],
    recent_merges: [],
    audit_log: [],
    rev: 15055,
  };
}

function renderDock(props: Partial<React.ComponentProps<typeof ChatLiveAgentsDock>> = {}): string {
  return renderToStaticMarkup(
    React.createElement(
      TooltipProvider,
      null,
      React.createElement(ChatLiveAgentsDock, {
        status: makeStatus(),
        runners: [makeRunner()],
        defaultProfile: "agy-medium",
        autonomy: makeAutonomy(),
        enabled: true,
        busyAction: null,
        nowMs: Date.parse("2026-12-29T09:00:00Z"),
        onOpenTask: () => {},
        onRetryDispatch: () => {},
        onResumeDispatch: () => {},
        onStopDispatch: () => {},
        onRefreshPlan: () => {},
        onOpenSettings: () => {},
        ...props,
      }),
    ),
  );
}

describe("VRN-1403 R3: ChatLiveAgentsDock recent & failed agents viewer", () => {
  it("sorts recent dispatches newest-first and counts failed runs accurately", () => {
    const older = makeDispatch({ id: 10, status: "completed", ended_at: "2026-12-29T08:10:00Z" });
    const newerFail = makeDispatch({ id: 11, status: "failed", ended_at: "2026-12-29T08:40:00Z" });
    const stopped = makeDispatch({ id: 12, status: "stopped", ended_at: "2026-12-29T08:30:00Z" });

    const sorted = sortRecentDispatches([older, stopped, newerFail]);
    expect(sorted.map((d) => d.id)).toEqual([11, 12, 10]);
    expect(countRecentFailures(sorted)).toBe(1);
  });

  it("exposes recent/failed dispatches with error previews, logs, retry, and status chips even at 0 active runs", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const failed = makeDispatch({
      id: 301,
      status: "failed",
      task_key: "VRN-1394",
      part_key: "R1",
      error_message: "exit status 1: pre-launch failed",
    });
    const stopped = makeDispatch({
      id: 302,
      status: "stopped",
      task_key: "VRN-1395",
      part_key: "R2",
      interrupted_by_restart: true,
      provider_session_id: "sess-302",
      worktree_path: "/tmp/wt-1395",
      error_message: "",
    });
    const completed = makeDispatch({
      id: 303,
      status: "completed",
      task_key: "VRN-1393",
      part_key: "R1",
      error_message: "",
      ended_at: "2026-12-29T08:58:00Z",
    });

    const collapsedHtml = renderDock({
      status: makeStatus({ dispatches: [failed, stopped, completed] }),
      initialExpanded: false,
    });
    expect(collapsedHtml).toContain('data-chat-live-dock="true"');
    expect(collapsedHtml).toContain('data-chat-dock-idle="true"');
    expect(collapsedHtml).toContain('data-chat-dock-expanded="false"');
    expect(collapsedHtml).toContain('data-chat-dock-failed-count="1"');
    expect(collapsedHtml).toContain('data-chat-dock-recent-count="3"');
    // Toggle button must NOT be disabled when recent history exists.
    expect(collapsedHtml).toMatch(/data-chat-dock-toggle="true"[^>]*aria-expanded="false"/);
    expect(collapsedHtml).not.toMatch(/data-chat-dock-toggle="true"[^>]*disabled/);

    const expandedHtml = renderDock({
      status: makeStatus({ dispatches: [failed, stopped, completed] }),
      initialExpanded: true,
      initialLogDispatchId: 301,
      initialLogs: {
        dispatch_id: 301,
        status: "failed",
        lines: '{"type":"result","result":"Failed run log line"}',
      },
    });
    expect(expandedHtml).toContain('data-chat-dock-expanded="true"');
    expect(expandedHtml).toContain('data-dock-recent-section="true"');
    expect(expandedHtml).toContain('data-dock-recent-filters="true"');
    expect(expandedHtml).toContain('data-dock-recent-dispatch="301"');
    expect(expandedHtml).toContain('data-dock-recent-dispatch="302"');
    expect(expandedHtml).toContain('data-dock-recent-dispatch="303"');
    expect(expandedHtml).toContain('data-dock-dispatch-error="301"');
    expect(expandedHtml).toContain("exit status 1: pre-launch failed");
    expect(expandedHtml).toContain('data-dock-dispatch-retry="301"');
    expect(expandedHtml).toContain('data-dock-dispatch-resume="302"');
    expect(expandedHtml).toContain('data-dock-inline-logs="301"');
    expect(expandedHtml).toContain("Failed run log line");
  });

  it("keeps compact idle dock and preserves data-chat-dock-* contracts when there are no dispatches or history", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const html = renderDock({
      status: makeStatus({ dispatches: [], manual_runs: [], waiting: [] }),
      initialExpanded: false,
    });

    expect(html).toContain('data-chat-live-dock="true"');
    expect(html).toContain('data-chat-dock-placement="bottom"');
    expect(html).toContain('data-chat-dock-idle="true"');
    expect(html).toContain('data-chat-dock-expanded="false"');
    expect(html).toContain('data-chat-dock-active-count="0"');
    expect(html).toContain("Агенты не запущены");
    expect(html).not.toContain('data-dock-recent-section="true"');
    expect(html).not.toContain('data-chat-dock-failed-count=');
    expect(html).not.toContain('data-chat-dock-recent-count=');
  });

  it("shows a show-more toggle when more than 6 recent dispatches are present", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const dispatches = Array.from({ length: 8 }, (_, idx) =>
      makeDispatch({
        id: 400 + idx,
        task_key: `VRN-${1400 + idx}`,
        status: idx % 2 === 0 ? "failed" : "completed",
        ended_at: `2026-12-29T08:${String(10 + idx).padStart(2, "0")}:00Z`,
      }),
    );

    const html = renderDock({
      status: makeStatus({ dispatches }),
      initialExpanded: true,
    });
    expect(html).toContain('data-dock-recent-toggle-more="true"');
    expect(html).toContain("Показать все (+2)");
  });
});
