import { afterEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  CoordinatorJournalPanelView,
  createCoordinatorJournalNote,
  extractJournalFactChips,
  extractJournalRefs,
  fetchCoordinatorJournal,
  filterJournalEntries,
  groupJournalEntriesByDate,
  toggleCoordinatorJournalPin,
  triggerCoordinatorJournalDigest,
  type CoordinatorJournalEntry,
} from "@/features/coordinator/coordinator-journal-panel";
import { CoordinatorOverlayView } from "@/features/coordinator/coordinator-overlay";
import type { CoordinatorStatusResponse, DetectedRunner } from "@/features/coordinator/types";

const originalFetch = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = originalFetch;
});

function makeEntries(): CoordinatorJournalEntry[] {
  return [
    {
      id: 101,
      entry_date: "2026-12-16",
      kind: "daily_digest",
      title: "Итог смены: 3 задачи влиты без откатов",
      body_markdown: "Все волны прошли чисто. **FailFastBreaker** не срабатывал.",
      facts_json: { merged_tasks: ["VRN-379", "VRN-408"], l4_rollbacks: 0, tokens_total: 12400 },
      refs_json: ["VRN-379", "VRN-408"],
      skill_sha: "abcdef1234567890",
      confidentiality: "public",
      pinned: false,
      created_at: "2026-12-16T21:00:00Z",
    },
    {
      id: 102,
      entry_date: "2026-12-17",
      kind: "operator_note",
      title: "Правило для миграций PG17",
      body_markdown: "Всегда проверять `TestNoInlineSQLInDeskGoFiles` до merge.",
      refs_json: { tasks: ["VRN-398"], cards: [14] },
      confidentiality: "public",
      pinned: true,
      created_at: "2026-12-17T01:10:00Z",
    },
    {
      id: 103,
      entry_date: "2026-12-17",
      kind: "note",
      title: "Попутная заметка Шефа",
      body_markdown: "Очередь MWIS сбалансирована, конфликтов веток нет.",
      confidentiality: "public",
      pinned: false,
      created_at: "2026-12-17T01:25:00Z",
    },
  ];
}

function makeMinimalStatus(): CoordinatorStatusResponse {
  return {
    mode: "suggest",
    max_parallel: 2,
    wave_budget: 4,
    wave_used: 1,
    active_count: 0,
    ready_count: 1,
    stalled_count: 0,
    paused_by_breaker: false,
    default_profile: "codex",
    dispatches: [],
    waiting: [],
    runners: makeRunners(),
    rev: 1,
  };
}

function makeRunners(): DetectedRunner[] {
  return [
    {
      id: "codex", label: "Codex CLI", binary: "codex", available: true,
      hook_supported: true, hook_status: "ready", default: true, builtin: true,
      profile: { label: "Codex CLI", binary: "codex", args: ["exec", "--json"], parser: "codex_jsonl", prompt_mode: "stdin", enabled: true },
    },
  ];
}

describe("Coordinator Journal helpers and panel UI", () => {
  it("groups entries by day descending and filters pinned lessons and search queries", () => {
    const entries = makeEntries();
    const groups = groupJournalEntriesByDate(entries);
    expect(groups.map((g) => g.date)).toEqual(["2026-12-17", "2026-12-16"]);
    expect(groups[0].entries.map((e) => e.id)).toEqual([103, 102]);

    const pinned = filterJournalEntries(entries, { pinnedOnly: true });
    expect(pinned.map((e) => e.id)).toEqual([102]);

    const searched = filterJournalEntries(entries, { searchQuery: "VRN-408" });
    expect(searched.map((e) => e.id)).toEqual([101]);

    expect(extractJournalRefs(entries[1].refs_json)).toEqual(["VRN-398", "#14"]);
    expect(extractJournalFactChips(entries[0].facts_json)).toEqual([
      { label: "Влито", value: "2" },
      { label: "Откаты A4", value: "0" },
      { label: "Токены", value: "12400" },
    ]);
  });

  it("renders entries grouped by day, pin toggles, operator_note form, and daily digest trigger", () => {
    const collapsedHtml = renderToStaticMarkup(
      React.createElement(CoordinatorJournalPanelView, {
        entries: makeEntries(),
        enabled: true,
        onCreateNote: () => {},
        onTogglePin: () => {},
        onTriggerDigest: () => {},
        onRefresh: () => {},
        onOpenTask: () => {},
      }),
    );

    expect(collapsedHtml).toContain('data-coordinator-journal="true"');
    expect(collapsedHtml).toContain('data-journal-note-toggle="true"');
    expect(collapsedHtml).not.toContain('data-journal-note-form="true"');

    const html = renderToStaticMarkup(
      React.createElement(CoordinatorJournalPanelView, {
        entries: makeEntries(),
        enabled: true,
        initialFormOpen: true,
        onCreateNote: () => {},
        onTogglePin: () => {},
        onTriggerDigest: () => {},
        onRefresh: () => {},
        onOpenTask: () => {},
      }),
    );

    expect(html).toContain('data-coordinator-journal="true"');
    expect(html).toContain('data-journal-day-group="2026-12-17"');
    expect(html).toContain('data-journal-day-group="2026-12-16"');
    expect(html).toContain('data-journal-entry="102"');
    expect(html).toContain('data-journal-pinned="true"');
    expect(html).toContain('data-journal-pin-toggle="102"');
    expect(html).toContain("Открепить");
    expect(html).toContain("Закрепить");
    expect(html).toContain('data-journal-filter-pinned="true"');
    expect(html).toContain("Закреплённые уроки");
    expect(html).toContain('data-journal-note-form="true"');
    expect(html).toContain('data-journal-note-submit="true"');
    expect(html).toContain("Заметка оператора (operator_note)");
    expect(html).toContain('data-journal-digest-btn="true"');
    expect(html).toContain("Подвести итог дня");
    expect(html).toContain('data-journal-ref="VRN-398"');
    expect(html).toContain("skill:abcdef1");
  });

  it("renders only pinned lessons when initialPinnedOnly is enabled", () => {
    const html = renderToStaticMarkup(
      React.createElement(CoordinatorJournalPanelView, {
        entries: makeEntries(),
        enabled: true,
        initialPinnedOnly: true,
        onTogglePin: () => {},
      }),
    );
    expect(html).toContain('data-journal-entry="102"');
    expect(html).not.toContain('data-journal-entry="101"');
    expect(html).not.toContain('data-journal-entry="103"');

    const emptyPinnedHtml = renderToStaticMarkup(
      React.createElement(CoordinatorJournalPanelView, {
        entries: [makeEntries()[0]],
        enabled: true,
        initialPinnedOnly: true,
      }),
    );
    expect(emptyPinnedHtml).toContain('data-journal-empty="true"');
    expect(emptyPinnedHtml).toContain("Закреплённых уроков пока нет");
  });

  it("integrates the Дневник tab into CoordinatorOverlayView", () => {
    const html = renderToStaticMarkup(
      React.createElement(CoordinatorOverlayView, {
        status: makeMinimalStatus(),
        runners: makeRunners(),
        defaultProfile: "codex",
        enabled: true,
        busyAction: null,
        initialTab: "journal",
        journalEntries: makeEntries(),
        onCreateJournalNote: () => {},
        onToggleJournalPin: () => {},
        onTriggerJournalDigest: () => {},
        onClose: () => {},
        onSetMode: () => {},
        onRefreshPlan: () => {},
        onStopAll: () => {},
        onApprove: () => {},
        onSkip: () => {},
        onStopDispatch: () => {},
        onRetryDispatch: () => {},
        onSaveRunners: () => {},
        onDryRun: async () => null,
      }),
    );

    expect(html).toContain('data-coordinator-tab="journal"');
    expect(html).toContain("Дневник");
    expect(html).toContain('data-coordinator-journal="true"');
    expect(html).toContain("Правило для миграций PG17");
  });

  it("calls journal list, operator_note creation, pin toggle, and daily digest API endpoints", async () => {
    const calls: Array<{ url: string; method: string; body?: string; deskHeader: string | null }> = [];
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input.toString();
      const headers = new Headers(init?.headers);
      calls.push({
        url,
        method: init?.method || "GET",
        body: typeof init?.body === "string" ? init.body : undefined,
        deskHeader: headers.get("X-VRN-Desk"),
      });
      if (url.startsWith("/api/coordinator/journal?")) {
        return new Response(JSON.stringify({ entries: makeEntries() }), { status: 200 });
      }
      return new Response(JSON.stringify(makeEntries()[1]), { status: 200 });
    }) as typeof fetch;

    const listed = await fetchCoordinatorJournal({ pinned: true, limit: 20 });
    expect(listed.length).toBe(3);

    await createCoordinatorJournalNote({
      title: "Урок смены",
      body_markdown: "Не запускать две миграции параллельно.",
      pinned: true,
    });
    await toggleCoordinatorJournalPin(102, false);
    await triggerCoordinatorJournalDigest({ kind: "daily_digest" });

    expect(calls).toHaveLength(4);
    expect(calls[0]).toEqual({
      url: "/api/coordinator/journal?pinned=true&limit=20",
      method: "GET",
      body: undefined,
      deskHeader: "1",
    });
    expect(calls[1].url).toBe("/api/coordinator/journal");
    expect(calls[1].method).toBe("POST");
    expect(calls[1].deskHeader).toBe("1");
    expect(JSON.parse(calls[1].body || "{}")).toEqual({
      kind: "operator_note",
      title: "Урок смены",
      body_markdown: "Не запускать две миграции параллельно.",
      pinned: true,
    });
    expect(calls[2].url).toBe("/api/coordinator/journal/102/pin");
    expect(calls[2].method).toBe("POST");
    expect(calls[2].deskHeader).toBe("1");
    expect(JSON.parse(calls[2].body || "{}")).toEqual({ pinned: false });
    expect(calls[3].url).toBe("/api/coordinator/journal/digest");
    expect(calls[3].method).toBe("POST");
    expect(calls[3].deskHeader).toBe("1");
    expect(JSON.parse(calls[3].body || "{}")).toEqual({ kind: "daily_digest" });
  });
});
