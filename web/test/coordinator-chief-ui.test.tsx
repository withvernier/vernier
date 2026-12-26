import { afterEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import type { DeskEventSourceLike } from "@/api/desk/sse";
import {
  postCoordinatorCardDecide,
  postCoordinatorChiefSessionReset,
  postCoordinatorChiefWake,
  postCoordinatorDispatchResume,
  postCoordinatorIntakeEnqueue,
} from "@/api/generated/desk";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { DeskCommands } from "@/app/desk-commands";
import { TooltipProvider } from "@/components/ui/tooltip";
import { AgentChatOverlayView } from "@/features/coordinator/agent-chat-overlay";
import { ChatActionCardList } from "@/features/coordinator/chat-action-card-message";
import { ChatLiveAgentsDock } from "@/features/coordinator/chat-live-agents-dock";
import {
  SettingsJournalSection,
  SettingsRunnersSection,
} from "@/features/coordinator/chat-settings-drawer";
import { CoordinatorIntakePanel } from "@/features/coordinator/coordinator-intake-panel";
import {
  CoordinatorLogViewerView,
  parseStreamJsonLogEntry,
} from "@/features/coordinator/coordinator-log-viewer";
import { CoordinatorRunnersPanel } from "@/features/coordinator/coordinator-runners-panel";
import { canResumeDispatch } from "@/features/coordinator/types";
import {
  attachChiefCoordinatorSSE,
  getChiefUnreadCount,
  incrementChiefUnread,
  isConflict409Error,
  markChiefRead,
  type ChiefSSEEvent,
} from "@/features/coordinator/use-chief-coordinator";
import {
  buildChatEntriesFromTurns,
  fetchChiefSessions,
  fetchChiefTurnsHistory,
} from "@/features/coordinator/use-chief-chat-history";

import { makeRunners, makeChiefStatus, makeCard, makeIntakeJob, makeResumableDispatch, makeCoordStatus } from "./coordinator-ui-fixtures";

const originalFetch = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = originalFetch;
  markChiefRead();
});

function makeEntries(instruction: string, summary: string) {
  return buildChatEntriesFromTurns([
    {
      id: 3,
      session_id: 7,
      trigger_batch_id: "b1",
      trigger_kinds: ["operator"],
      trigger_rev: 42,
      input_digest: "d1",
      packet_bytes: 512,
      status: "completed",
      started_at: "2026-12-16T18:00:00Z",
      ended_at: "2026-12-16T18:01:00Z",
      operator_instruction: instruction,
      turn_summary: summary,
      raw_output_blob_sha256: "abcdef1234567890",
    },
  ]);
}

describe("Chief Coordinator Chat, Action Cards, and SSE", () => {
  it("renders Chief chat session status, reset button, inline Action Cards with foil, and zero LLM percentages", () => {
    const entries = makeEntries("Проверь очередь задач", "Подготовлена карточка запуска VRN-389.");
    const html = renderToStaticMarkup(
      React.createElement(AgentChatOverlayView, {
        sessions: [makeChiefStatus().session!],
        selectedSessionId: null,
        onSelectSession: () => {},
        runners: [],
        onChangeChiefProfile: () => {},
        onClose: () => {},
        chiefStatus: makeChiefStatus(),
        cards: [makeCard()],
        cardsStateDigest: "digest-sha-v1",
        chatEntries: entries,
        chiefProfile: "claude",
        enabled: true,
        busyAction: null,
        onWake: () => {},
        onResetSession: () => {},
        onDecideCard: () => {},
        onOpenTask: () => {},
      }),
    );

    expect(html).toContain('data-agent-chat-overlay="true"');
    expect(html).toContain("cli:cli-sess-chief");
    expect(html).toContain('data-agent-chat-new-session="true"');
    expect(html).toContain("Новая сессия");
    expect(html).toContain("Сессия активна");
    expect(html).toContain("3/12");
    expect(html).toContain("Проверены 2 активные ветки, конфликтов нет.");
    expect(html).toContain("Проверь очередь задач");
    expect(html).toContain('data-agent-chat-inline-cards="3"');
    expect(html).not.toContain('data-agent-chat-standalone-card="11"');
    expect(html).toContain('data-action-card="11"');
    expect(html).toContain('data-action-card-accept="11"');
    expect(html).toContain('data-action-card-reject="11"');
    expect(html).toContain('data-action-card-foil="11"');
    expect(html).toContain("На что обратить внимание");
    expect(html).toContain('data-action-card-source="VRN-389"');
    const visibleText = html.replace(/<[^>]+>/g, " ");
    expect(visibleText).not.toMatch(/\b\d{1,3}\s*%/);
  });

  it("renders 409 expired state with rebuild button and detects conflict errors", () => {
    expect(isConflict409Error({ status: 409, message: "conflict" })).toBe(true);
    expect(isConflict409Error(new Error("state_digest устарел"))).toBe(true);
    expect(isConflict409Error(new Error("network timeout"))).toBe(false);

    const html = renderToStaticMarkup(
      React.createElement(ChatActionCardList, {
        cards: [makeCard()],
        expiredCardIds: { 11: "Состояние изменилось (409)" },
        enabled: true,
        busyAction: null,
        onDecide: () => {},
        onRebuildExpired: () => {},
      }),
    );

    expect(html).toContain('data-action-card-expired="11"');
    expect(html).toContain('data-action-card-rebuild="11"');
    expect(html).toContain("Пересобрать");
    expect(html).not.toContain('data-action-card-accept="11"');
    expect(html).not.toContain('data-action-card-reject="11"');
  });

  it("filters archived cards only when active cards exist outside compact mode", () => {
    const archived = makeCard({ id: 12, status: "accepted" });
    const pending = makeCard();
    const pendingHtml = renderToStaticMarkup(
      <ChatActionCardList cards={[pending]} enabled busyAction={null} onDecide={() => {}} />,
    );
    const archivedHtml = renderToStaticMarkup(
      <ChatActionCardList cards={[archived]} enabled busyAction={null} onDecide={() => {}} />,
    );
    const mixedHtml = renderToStaticMarkup(
      <ChatActionCardList cards={[pending, archived]} enabled busyAction={null} onDecide={() => {}} />,
    );

    expect(pendingHtml).toContain('data-action-card-accept="11"');
    expect(pendingHtml).not.toContain('data-action-card="12"');
    expect(archivedHtml).toContain('data-action-card="12"');
    expect(archivedHtml).not.toContain('data-action-card-accept="12"');
    expect(mixedHtml).toContain('data-action-card-status="pending"');
    expect(mixedHtml).toContain('data-action-card-status="accepted"');
  });

  it("subscribes to coordinator_turn, coordinator_card, coordinator_intake SSE events and tracks unread pill indicator", () => {
    const listeners = new Map<string, Set<(ev: Event) => void>>();
    let closed = false;
    const fakeSource: DeskEventSourceLike = {
      onopen: null,
      onmessage: null,
      onerror: null,
      addEventListener(type, listener) {
        const set = listeners.get(type) ?? new Set();
        set.add(listener as (ev: Event) => void);
        listeners.set(type, set);
      },
      removeEventListener(type, listener) {
        listeners.get(type)?.delete(listener as (ev: Event) => void);
      },
      close() {
        closed = true;
      },
    };

    const received: ChiefSSEEvent[] = [];
    let reconnects = 0;
    const detach = attachChiefCoordinatorSSE(fakeSource, (ev) => received.push(ev), 0, () => {
      reconnects += 1;
    });

    const emit = (type: string, payload: unknown) => {
      const ev = { data: JSON.stringify(payload) } as unknown as Event;
      listeners.get(type)?.forEach((fn) => fn(ev));
    };

    fakeSource.onopen?.(new Event("open"));
    emit("update", { kind: "connected" });
    emit("update", { kind: "coordinator_turn", rev: 43, request: 4 });
    emit("update", { kind: "coordinator_card", rev: 44, task: "VRN-389", request: 11 });
    emit("update", { kind: "coordinator_intake", rev: 45 });
    expect(reconnects).toBe(0);

    fakeSource.onerror?.(new Event("error"));
    fakeSource.onopen?.(new Event("open"));
    expect(reconnects).toBe(1);

    expect(received.map((e) => e.kind)).toEqual([
      "coordinator_turn",
      "coordinator_card",
      "coordinator_intake",
    ]);

    detach();
    expect(closed).toBe(true);

    incrementChiefUnread(2);
    expect(getChiefUnreadCount()).toBe(2);
    const qc = new QueryClient();
    const commandsHtml = renderToStaticMarkup(
      React.createElement(
        QueryClientProvider,
        { client: qc },
        React.createElement(
          TooltipProvider,
          null,
          React.createElement(DeskCommands, {
            activeOverlay: null,
            toggleOverlay: () => {},
            openOverlay: () => {},
            activeRunsCount: 0,
            dark: false,
            setDark: () => {},
            notifyEnabled: false,
            toggleNotifications: async () => {},
            setNewTaskOpen: () => {},
            setShortcutsOpen: () => {},
          }),
        ),
      ),
    );
    expect(commandsHtml).toContain('data-desk-chat-trigger="true"');
    expect(commandsHtml).toContain("2");
    markChiefRead();
    expect(getChiefUnreadCount()).toBe(0);
  });

  it("calls wake, reset, decide, intake enqueue, and dispatch resume API endpoints", async () => {
    const calls: Array<{ url: string; method: string; body: string }> = [];
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      calls.push({
        url: String(input),
        method: String(init?.method ?? "GET"),
        body: typeof init?.body === "string" ? init.body : "",
      });
      return new Response(JSON.stringify({ ok: true }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;

    await postCoordinatorChiefWake({ instruction: "проверь", profile_id: "claude", include_intake: true });
    await postCoordinatorChiefSessionReset({ reason: "reset" });
    await postCoordinatorCardDecide(11, { decision: "accept", expected_state_digest: "digest-sha-v1" });
    await postCoordinatorIntakeEnqueue({ source_kind: "eml", source_ref: "m1", body: "hello", confidentiality: "private" });
    await postCoordinatorDispatchResume(301, { profile_id: "agy" });

    expect(calls.map((c) => `${c.method} ${c.url}`)).toEqual([
      "POST /api/coordinator/chief/wake",
      "POST /api/coordinator/chief/session/reset",
      "POST /api/coordinator/cards/11/decide",
      "POST /api/coordinator/intake/enqueue",
      "POST /api/coordinator/dispatches/301/resume",
    ]);
    expect(calls[2].body).toContain('"expected_state_digest":"digest-sha-v1"');
  });
});

describe("Quarantined Intake, Resume Dispatch, Readable stream-json, and 3 Runner Selectors", () => {
  it("renders Quarantined Intake enqueue form, IFC labels, and validated IntakeBrief", () => {
    const collapsedHtml = renderToStaticMarkup(
      React.createElement(CoordinatorIntakePanel, {
        jobs: [makeIntakeJob()],
        enabled: true,
        busyAction: null,
        onEnqueue: () => {},
        onOpenTask: () => {},
      }),
    );
    expect(collapsedHtml).toContain('data-intake-form-toggle="true"');
    expect(collapsedHtml).not.toContain('data-intake-enqueue-form="true"');

    const html = renderToStaticMarkup(
      React.createElement(CoordinatorIntakePanel, {
        jobs: [makeIntakeJob()],
        enabled: true,
        busyAction: null,
        initialFormOpen: true,
        onEnqueue: () => {},
        onOpenTask: () => {},
      }),
    );

    expect(html).toContain('data-coordinator-intake-panel="true"');
    expect(html).toContain('data-intake-enqueue-form="true"');
    expect(html).toContain('data-intake-job="55"');
    expect(html).toContain("integrity:sanitized");
    expect(html).toContain("private");
    expect(html).toContain('data-intake-brief="true"');
    expect(html).toContain("Прерванные запуски должны восстанавливаться в 1 клик");
    expect(html).toContain("coordinator-dispatch-list.tsx");
  });

  it("renders Resume button on interrupted dispatches with provider_session_id and group Resume bar", () => {
    const resumable = makeResumableDispatch();
    const nonResumable = makeResumableDispatch({ id: 302, provider_session_id: "", status: "failed" });
    expect(canResumeDispatch(resumable)).toBe(true);
    expect(canResumeDispatch(nonResumable)).toBe(false);

    const dockHtml = renderToStaticMarkup(
      React.createElement(ChatLiveAgentsDock, {
        status: makeCoordStatus([makeResumableDispatch({ id: 301, status: "stalled" })]),
        runners: makeRunners(),
        defaultProfile: "agy",
        busyAction: null,
        enabled: true,
        initialExpanded: true,
        nowMs: Date.parse("2026-12-16T18:00:00Z"),
        onResumeDispatch: () => {},
        onStopDispatch: () => {},
        onRetryDispatch: () => {},
      }),
    );
    expect(dockHtml).toContain('data-dock-dispatch-resume="301"');
    expect(dockHtml).toContain("Продолжить");

    const drawerHtml = renderToStaticMarkup(
      React.createElement(SettingsJournalSection, {
        section: "journal",
        onSectionChange: () => {},
        status: makeCoordStatus([resumable, nonResumable]),
        runners: makeRunners(),
        enabled: true,
        busyAction: null,
        onResumeDispatch: () => {},
        onRetryDispatch: () => {},
        onClose: () => {},
      }),
    );
    expect(drawerHtml).toContain('data-chat-settings-recent-dispatch="301"');
    expect(drawerHtml).toContain('aria-label="Продолжить"');
  });

  it("parses agy step_update, claude_jsonl, and codex_jsonl into readable log entries and supports Raw JSON toggle", () => {
    const agyEv = parseStreamJsonLogEntry('{"step_update":{"conversation_id":"conv-1","step":"edit","message":"Обновлён файл"}}');
    expect(agyEv?.provider).toBe("agy");
    expect(agyEv?.badge).toBe("Шаг");
    expect(agyEv?.summary).toBe("edit");

    const claudeTool = parseStreamJsonLogEntry('{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"bun test"}}]}}');
    expect(claudeTool?.provider).toBe("claude");
    expect(claudeTool?.badge).toBe("Инструмент");
    expect(claudeTool?.summary).toBe("Bash");
    expect(claudeTool?.detail).toBe("bun test");

    const codexFail = parseStreamJsonLogEntry('{"type":"item.completed","item":{"type":"command_execution","command":"go test ./...","exit_code":1}}');
    expect(codexFail?.provider).toBe("codex");
    expect(codexFail?.tone).toBe("error");
    expect(codexFail?.summary).toContain("exit=1");

    const streamLines = [
      '{"type":"step_update","status":"planning"}',
      '{"type":"result","result":"Все тесты зелёные"}',
    ].join("\n");

    const readableHtml = renderToStaticMarkup(
      React.createElement(CoordinatorLogViewerView, {
        dispatch: makeResumableDispatch(),
        logData: { dispatch_id: 301, status: "stopped", lines: streamLines },
        loading: false,
        error: null,
        initialViewMode: "readable",
        onReload: () => {},
        onResumeDispatch: () => {},
      }),
    );
    expect(readableHtml).toContain('data-log-view-mode="readable"');
    expect(readableHtml).toContain('data-log-view-mode="raw"');
    expect(readableHtml).toContain('data-log-stream-json="true"');
    expect(readableHtml).toContain("Все тесты зелёные");
    expect(readableHtml).toContain('data-log-resume="301"');

    const rawHtml = renderToStaticMarkup(
      React.createElement(CoordinatorLogViewerView, {
        dispatch: makeResumableDispatch(),
        logData: { dispatch_id: 301, status: "stopped", lines: streamLines },
        loading: false,
        error: null,
        initialViewMode: "raw",
        onReload: () => {},
      }),
    );
    expect(rawHtml).toContain('data-log-active-mode="raw"');
    expect(rawHtml).not.toContain('data-log-stream-json="true"');

    const agyToolPrefixed = parseStreamJsonLogEntry(
      '[out] {"event":"step_update","step_update":{"step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"bun test"}}}}',
    );
    expect(agyToolPrefixed?.provider).toBe("agy");
    expect(agyToolPrefixed?.badge).toBe("Инструмент");
    expect(agyToolPrefixed?.summary).toBe("run_command");
    expect(agyToolPrefixed?.detail).toContain("bun test");

    const agyRespPrefixed = parseStreamJsonLogEntry(
      '[out] {"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"agent_response","duration_seconds":6.46,"usage":{"input_tokens":10077,"output_tokens":640,"thinking_tokens":225}}}',
    );
    expect(agyRespPrefixed?.provider).toBe("agy");
    expect(agyRespPrefixed?.badge).toBe("Ответ");
    expect(agyRespPrefixed?.detail).toContain("6.46с");
    expect(agyRespPrefixed?.detail).toContain("10077↑/640↓");

    const agyResultErr = parseStreamJsonLogEntry(
      '[err] {"event":"result","result":{"status":"ERROR","error":"interrupted","num_turns":1,"usage":{"input_tokens":500,"output_tokens":42}}}',
    );
    expect(agyResultErr?.provider).toBe("agy");
    expect(agyResultErr?.tone).toBe("error");
    expect(agyResultErr?.badge).toBe("Ошибка");
    expect(agyResultErr?.summary).toBe("interrupted");
  });

  it("renders fullscreen AgentChatOverlayView with MarkdownProse, code copy header, inline Action Cards, and fetches persistent history", async () => {
    const entries = makeEntries("Проверь готовность VRN-389", "Всё готово.\n\n```ts\nconst ok = true;\n```");
    expect(entries.map((e) => e.role)).toEqual(["operator", "chief"]);

    const chatHtml = renderToStaticMarkup(
      React.createElement(AgentChatOverlayView, {
        chiefStatus: makeChiefStatus(),
        sessions: [makeChiefStatus().session!],
        selectedSessionId: null,
        onSelectSession: () => {},
        cards: [makeCard({ kind: "plan_proposal", turn_id: 3 })],
        cardsStateDigest: "digest-sha-v1",
        chatEntries: entries,
        runners: makeRunners(),
        chiefProfile: "agy",
        onChangeChiefProfile: () => {},
        enabled: true,
        busyAction: null,
        draft: "черновик",
        onDraftChange: () => {},
        onWake: () => {},
        onResetSession: () => {},
        onDecideCard: () => {},
        onOpenTask: () => {},
        onClose: () => {},
      }),
    );
    expect(chatHtml).toContain('data-agent-chat-overlay="true"');
    expect(chatHtml).toContain("Чат с агентом");
    expect(chatHtml).toContain('data-agent-chat-entry="operator"');
    expect(chatHtml).toContain("Проверь готовность VRN-389");
    expect(chatHtml).toContain('data-agent-chat-entry="chief"');
    expect(chatHtml).toContain('data-slot="markdown-prose"');
    expect(chatHtml).toContain('data-slot="markdown-code-block"');
    expect(chatHtml).toContain('data-markdown-code-copy="true"');
    expect(chatHtml).toContain('data-agent-chat-inline-cards="3"');
    expect(chatHtml).toContain("Предложение плана");
    expect(chatHtml).toContain('data-agent-chat-raw-toggle="abcdef1234567890"');
    expect(chatHtml).toContain('data-slot="agent-chat-composer"');
    expect(chatHtml).toContain("черновик");

    const calls: string[] = [];
    globalThis.fetch = (async (input: RequestInfo | URL) => {
      const url = String(input);
      calls.push(url);
      if (url.includes("/turns")) {
        return new Response(JSON.stringify({ turns: [], cards: [] }), { status: 200 });
      }
      return new Response(JSON.stringify({ sessions: [], active_session_id: 7 }), { status: 200 });
    }) as typeof fetch;

    const turnsRes = await fetchChiefTurnsHistory({ sessionId: 7, limit: 50 });
    const olderRes = await fetchChiefTurnsHistory({ sessionId: 7, beforeId: 40 });
    const afterRes = await fetchChiefTurnsHistory({ sessionId: 7, afterId: 99 });
    const sessRes = await fetchChiefSessions(10);
    expect(turnsRes?.turns).toEqual([]);
    expect(olderRes?.turns).toEqual([]);
    expect(afterRes?.turns).toEqual([]);
    expect(sessRes?.active_session_id).toBe(7);
    expect(calls).toEqual([
      "/api/coordinator/chief/turns?session_id=7&limit=50",
      "/api/coordinator/chief/turns?session_id=7&before_id=40&limit=30",
      "/api/coordinator/chief/turns?session_id=7&after_id=99&limit=30",
      "/api/coordinator/chief/sessions?limit=10",
    ]);
  });

  it("renders 3 independent runner selectors and all 4 CoordinatorOverlay tabs", () => {
    const runnersHtml = renderToStaticMarkup(
      React.createElement(CoordinatorRunnersPanel, {
        runners: makeRunners(),
        defaultProfile: "codex",
        chiefProfile: "claude",
        intakeProfile: "agy",
        enabled: true,
        busyAction: null,
        onSaveRunners: () => {},
        onChangeChiefProfile: () => {},
        onChangeIntakeProfile: () => {},
        onDryRun: async () => null,
      }),
    );
    expect(runnersHtml).toContain('data-coordinator-chief-profile="true"');
    expect(runnersHtml).toContain('data-coordinator-intake-profile="true"');
    expect(runnersHtml).toContain('data-coordinator-default-profile="true"');
    expect(runnersHtml).toContain("Шеф-Координатор");
    expect(runnersHtml).toContain("Intake Spoke");
    expect(runnersHtml).toContain("Воркеры");

    const overlayHtml = renderToStaticMarkup(
      React.createElement(AgentChatOverlayView, {
        coordStatus: makeCoordStatus([makeResumableDispatch()]),
        runners: makeRunners(),
        defaultProfile: "codex",
        chiefProfile: "claude",
        intakeProfile: "agy",
        onChangeChiefProfile: () => {},
        chiefStatus: makeChiefStatus(),
        sessions: [],
        selectedSessionId: null,
        onSelectSession: () => {},
        cards: [makeCard()],
        chatEntries: [],
        intakeJobs: [makeIntakeJob()],
        enabled: true,
        busyAction: null,
        initialSettingsOpen: true,
        initialSettingsSection: "runners",
        onClose: () => {},
        onWake: () => {},
        onResetSession: () => {},
        onDecideCard: () => {},
        onEnqueueIntake: () => {},
        onSetMode: () => {},
        onRefreshPlan: () => {},
        onStopAll: () => {},
        onApproveDispatches: () => {},
        onSkipDispatches: () => {},
        onStopDispatch: () => {},
        onRetryDispatch: () => {},
        onResumeDispatch: () => {},
        onSaveRunners: () => {},
        onDryRun: async () => null,
      }),
    );
    expect(overlayHtml).toContain('data-agent-chat-overlay="true"');
    expect(overlayHtml).toContain('data-chat-dock-open-settings="true"');
    expect(overlayHtml).not.toContain('data-chat-settings-drawer="true"');

    const runnersSectionHtml = renderToStaticMarkup(
      React.createElement(SettingsRunnersSection, {
        section: "runners",
        onSectionChange: () => {},
        status: makeCoordStatus(),
        runners: makeRunners(),
        defaultProfile: "codex",
        chiefProfile: "claude",
        intakeProfile: "agy",
        enabled: true,
        busyAction: null,
        onSaveRunners: () => {},
        onChangeChiefProfile: () => {},
        onChangeIntakeProfile: () => {},
        onDryRun: async () => null,
        onClose: () => {},
      }),
    );
    expect(runnersSectionHtml).toContain('data-chat-settings-panel="runners"');
    expect(runnersSectionHtml).toContain('data-chat-settings-wave-preview="true"');
  });

  it("renders compact single-row CoordinatorLogViewer toolbar with collapsible metadata block", () => {
    const dispatch = makeResumableDispatch({ branch: "feat/vrn-1251-r1", worktree_path: "/tmp/wt/1251", log_path: "/tmp/1251.log", work_run_id: 99, pid: 4321 });
    const collapsedHtml = renderToStaticMarkup(
      React.createElement(CoordinatorLogViewerView, { dispatch, logData: { dispatch_id: 301, status: "running", lines: "hello" }, loading: false, error: null, onReload: () => {} }),
    );
    expect(collapsedHtml).toContain('data-log-toolbar-row="true"');
    expect(collapsedHtml).toContain("flex-nowrap");
    expect(collapsedHtml).toContain('data-log-meta-toggle="true"');
    expect(collapsedHtml).toContain('aria-expanded="false"');
    expect(collapsedHtml).toContain('data-log-meta-open="false"');
    expect(collapsedHtml).toMatch(/data-log-meta-panel="true"[^>]*hidden/);
    const expandedHtml = renderToStaticMarkup(
      React.createElement(CoordinatorLogViewerView, { dispatch, logData: { dispatch_id: 301, status: "running", lines: "hello" }, loading: false, error: null, initialMetaOpen: true, onReload: () => {} }),
    );
    expect(expandedHtml).toContain('aria-expanded="true"');
    expect(expandedHtml).toContain('data-log-meta-open="true"');
    expect(expandedHtml).not.toMatch(/data-log-meta-panel="true"[^>]*hidden/);
    expect(expandedHtml).toContain("feat/vrn-1251-r1");
    expect(expandedHtml).toContain("PID 4321");
  });
});
