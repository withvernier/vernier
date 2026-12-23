import { afterEach, beforeEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  extractCleanMarkdownLead,
  formatC4KnowledgeSummary,
  mapKnowledgeToDocs,
} from "@/api/desk/knowledge";
import { formatShortTime } from "@/api/desk/snapshot-provenance";
import { getGetStateQueryKey } from "@/api/generated/desk";
import type {
  Command,
  KnowledgeResponse,
  RunnerEconomicsRow,
  StateSnapshot,
} from "@/api/generated/model";
import { useDeskData } from "@/api/use-desk-data";
import { formatActiveAgentRunsTooltip } from "@/app/desk-commands";
import {
  groupJournalEntriesByDate,
  type CoordinatorJournalEntry,
} from "@/features/coordinator/coordinator-journal-api";
import { useDeskControls } from "@/features/desk/sliding/use-desk-controls";
import {
  formatUsdCost,
  TodayShiftAgentHealth,
  type AgentHealthMetricsInput,
} from "@/features/desk/today-shift-agent-health";
import { submitReplyDraft } from "@/features/inbox/thread-stream";
import { formatShortDate, getLocale, setLocale, type Locale } from "@/lib/i18n";
import { buildStreamEntities } from "@/lib/stream-entities";
import type { StreamEntity } from "@/lib/stream-items";

const originalLocale = getLocale();
const originalDateNow = Date.now;
const originalFetch = globalThis.fetch;

beforeEach(() => {
  setLocale("en", { persist: false, notifyBridge: false });
});

afterEach(() => {
  Date.now = originalDateNow;
  globalThis.fetch = originalFetch;
  setLocale(originalLocale, { persist: false, notifyBridge: false });
});

function makeRunnerRow(overrides: Partial<RunnerEconomicsRow> = {}): RunnerEconomicsRow {
  return {
    runner_profile: "codex", runs: 4, dispatches_total: 4, dispatches_started: 4,
    active: 0, completed: 4, failed: 0, stopped: 0, interrupted: 0,
    telemetry_runs: 4, telemetry_with_tokens: 4, telemetry_coverage_pct: 100,
    blind_edits: 0, edit_fail_loops: 0, rot_aborts: 0, auto_compactions: 0,
    denied_actions: 0, test_runs: 4, untested_runs: 0, tokens_in: 50000,
    tokens_out: 9000, cached_tokens: 20000, thinking_tokens: 0,
    cache_hit_ratio_pct: 40, cost_usd: 4.02, cost_per_completed_usd: 1.005,
    avg_duration_ms: 85000, ...overrides,
  };
}

function makeJournalEntry(
  overrides: Partial<CoordinatorJournalEntry> & { id: number },
): CoordinatorJournalEntry {
  return {
    entry_date: "2026-03-01", kind: "note", title: `Entry ${overrides.id}`,
    body_markdown: `Body ${overrides.id}`, confidentiality: "public", pinned: false,
    created_at: "2026-03-01T00:00:00Z", updated_at: "2026-03-01T00:00:00Z", ...overrides,
  };
}

function makeKnowledgeResponse(counts: { components: number; relations: number; traces: number }): KnowledgeResponse {
  return {
    branch: "main", sha: "abcdef1234567890", checklists: {}, specs: [], adrs: [],
    architecture: {
      system: { name: "Vernier", id: "ctx", description: "" },
      containers: [],
      components: Array.from({ length: counts.components }, (_, i) => ({
        id: `comp-${i + 1}`, name: `Component ${i + 1}`, container: "core", code: [], capabilities: [],
      })),
      relations: Array.from({ length: counts.relations }, (_, i) => ({
        from: "comp-1", to: `comp-${i + 1}`, label: `rel-${i + 1}`,
      })),
      traces: Array.from({ length: counts.traces }, (_, i) => ({
        component: "comp-1", file: `file-${i + 1}.ts`, symbol: `fn${i + 1}`, test: `test-${i + 1}.ts`,
      })),
    },
  } as unknown as KnowledgeResponse;
}

function makeMixedSnapshot(): StateSnapshot {
  return {
    project: "repo", scope: "project", repos: {}, unblocks: {}, merges: [],
    data: {
      rev: 50,
      tasks: [{ id: "ta", number: 12, kind: "work", state: "needs_plan", title: "План" }],
      letters: [
        {
          id: 1, task: "ta", thread: "root", title: "Протокол", body: "Текст 1",
          status: "linked", sender: "Алла", created_at: "2026-10-10T10:00:01Z",
        },
        {
          id: 2, task: null, parent: 1, thread: "root", title: "Протокол", body: "Текст 2",
          status: "pending", sender: "Алла", created_at: "2026-10-10T10:00:02Z",
        },
      ],
    },
  } as unknown as StateSnapshot;
}

function mountSendChain(opts: {
  mode: "live" | "demo";
  snapshot?: StateSnapshot;
  onActiveComposerChange: (next: string | null) => void;
}) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Number.POSITIVE_INFINITY } },
  });
  if (opts.snapshot) client.setQueryData(getGetStateQueryKey(), opts.snapshot);
  let desk!: ReturnType<typeof useDeskData>;
  let controls!: ReturnType<typeof useDeskControls>;
  let entity: StreamEntity | undefined;
  const noop = () => {};

  function Probe() {
    desk = useDeskData(opts.mode);
    const entities = buildStreamEntities(desk.tasks, desk.inboxItems, desk.liveReviews);
    entity = entities[0];
    const sheetCode = entity?.code ?? "VRN-12";
    const sheet = { id: `entity:${sheetCode}`, kind: "entity" as const, code: sheetCode };
    controls = useDeskControls({
      entities, sheets: [sheet], overlayMode: null,
      onFocusSheet: noop, onExposeChange: noop, onOpenEntitySheet: noop,
      onStackDiffSheet: noop, onStackSpecSheet: noop, onCloseSheet: noop,
      onDecide: noop, onReplyInbox: desk.sendReply, onReplyTask: desk.sendTaskReply,
      onCloseTask: noop, onBulkCloseTasks: noop,
      setComposerSheetId: (next) => opts.onActiveComposerChange(typeof next === "function" ? next(sheet.id) : next),
      remarksByCode: {}, setRemarksByCode: noop, returnTargetCode: null, setReturnTargetCode: noop,
      returnReason: "", setReturnReason: noop, closeTargetCode: null, setCloseTargetCode: noop,
      closeReason: "", setCloseReason: noop, setDiffFocusByCode: noop, unfoldSheet: noop,
      focusedSheet: sheet, focusedEntity: entity, openComposerFor: noop, requestApprove: noop,
    });
    return null;
  }

  renderToStaticMarkup(React.createElement(QueryClientProvider, { client }, React.createElement(Probe)));
  return { desk, controls, entity, client };
}

function isWellFormedUnicode(value: string): boolean {
  const nativeFn = (value as string & { isWellFormed?: () => boolean }).isWellFormed;
  if (typeof nativeFn === "function" && !nativeFn.call(value)) return false;
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i);
    if (code >= 0xd800 && code <= 0xdbff) {
      const next = value.charCodeAt(i + 1);
      if (next >= 0xdc00 && next <= 0xdfff) { i += 1; continue; }
      return false;
    }
    if (code >= 0xdc00 && code <= 0xdfff) return false;
  }
  return true;
}

describe("R6 C2 · active agent runs tooltip pluralization", () => {
  it("selects singular and plural forms across inflected locales and keeps neutral count labels", () => {
    expect(formatActiveAgentRunsTooltip(1, "en")).toBe("1 active agent run");
    expect(formatActiveAgentRunsTooltip(2, "en")).toBe("2 active agent runs");
    expect(formatActiveAgentRunsTooltip(1, "de")).toBe("1 aktiver Agentenlauf");
    expect(formatActiveAgentRunsTooltip(2, "de")).toBe("2 aktive Agentenläufe");
    expect(formatActiveAgentRunsTooltip(1, "fr")).toBe("1 exécution d'agent active");
    expect(formatActiveAgentRunsTooltip(2, "fr")).toBe("2 exécutions d'agents actives");
    expect(formatActiveAgentRunsTooltip(1, "es")).toBe("1 ejecución activa de agente");
    expect(formatActiveAgentRunsTooltip(2, "es")).toBe("2 ejecuciones activas de agentes");
    expect(formatActiveAgentRunsTooltip(1, "pt-BR")).toBe("1 execução ativa de agente");
    expect(formatActiveAgentRunsTooltip(2, "pt-BR")).toBe("2 execuções ativas de agentes");
    expect(formatActiveAgentRunsTooltip(1, "ru")).toBe("Активных запусков агентов: 1");
    expect(formatActiveAgentRunsTooltip(2, "ru")).toBe("Активных запусков агентов: 2");
    expect(formatActiveAgentRunsTooltip(1, "ja")).toBe("実行中のエージェント: 1");
  });
});

describe("R6 C4 · Intl.NumberFormat USD cost formatting", () => {
  it("matches Intl.NumberFormat for fractional cents and locale separators", () => {
    const enFmt = new Intl.NumberFormat("en", { style: "currency", currency: "USD" });
    const deFmt = new Intl.NumberFormat("de", { style: "currency", currency: "USD" });

    expect(formatUsdCost(1.005, "en")).toBe(enFmt.format(1.005));
    expect(formatUsdCost(1.005, "en")).toBe("$1.01");
    expect(formatUsdCost(2.675, "en")).toBe(enFmt.format(2.675));
    expect(formatUsdCost(2.675, "en")).toBe("$2.68");
    expect(formatUsdCost(1234.5, "en")).toBe(enFmt.format(1234.5));
    expect(formatUsdCost(1234.5, "de")).toBe(deFmt.format(1234.5));
    expect(formatUsdCost(0, "en")).toBe("-");
    expect(formatUsdCost(-5, "en")).toBe("-");
    expect(formatUsdCost(Number.NaN, "en")).toBe("-");
    expect(formatUsdCost(0.001, "en")).toBe("<$0.01");
  });

  it("renders Intl-formatted USD costs in TodayShiftAgentHealth for active locale", () => {
    const metrics: AgentHealthMetricsInput = {
      telemetry_coverage: "complete",
      telemetry_coverage_pct: 100,
      runner_economics: [
        makeRunnerRow({ runner_profile: "codex", cost_per_completed_usd: 1.005 }),
        makeRunnerRow({ runner_profile: "claude", cost_per_completed_usd: 2.675 }),
        makeRunnerRow({ runner_profile: "agy", cost_per_completed_usd: 1234.5 }),
      ],
    };

    setLocale("en", { persist: false, notifyBridge: false });
    const enHtml = renderToStaticMarkup(
      React.createElement(TodayShiftAgentHealth, { isLive: true, windowKey: "12h", metrics }),
    );
    expect(enHtml).toContain("$1.01");
    expect(enHtml).toContain("$2.68");
    expect(enHtml).toContain("$1,234.50");

    setLocale("de", { persist: false, notifyBridge: false });
    const deHtml = renderToStaticMarkup(
      React.createElement(TodayShiftAgentHealth, { isLive: true, windowKey: "12h", metrics }),
    );
    const expectedDe = new Intl.NumberFormat("de", { style: "currency", currency: "USD" }).format(1234.5);
    expect(deHtml).toContain(expectedDe);
  });
});

describe("R6 C8 · UTC ordering and computed day grouping in coordinator journal", () => {
  it("sorts same-day entries by actual UTC instant, ties by id descending, and orders fallback days descending", () => {
    const offsetOrder = groupJournalEntriesByDate([
      makeJournalEntry({ id: 1, entry_date: "2026-03-01", created_at: "2026-03-01T04:05:00+05:00" }),
      makeJournalEntry({ id: 2, entry_date: "2026-03-01", created_at: "2026-03-01T01:15:00Z" }),
    ]);
    expect(offsetOrder.map((g) => g.date)).toEqual(["2026-03-01"]);
    expect(offsetOrder[0].entries.map((e) => e.id)).toEqual([2, 1]);

    const tiedInstant = groupJournalEntriesByDate([
      makeJournalEntry({ id: 10, entry_date: "2026-03-01", created_at: "2026-03-01T01:15:00Z" }),
      makeJournalEntry({ id: 20, entry_date: "2026-03-01", created_at: "2026-02-28T17:15:00-08:00" }),
    ]);
    expect(tiedInstant[0].entries.map((e) => e.id)).toEqual([20, 10]);

    const missingDay = groupJournalEntriesByDate([
      makeJournalEntry({ id: 1, entry_date: "", created_at: "2026-03-02T03:00:00Z" }),
      makeJournalEntry({ id: 2, entry_date: "2026-03-01", created_at: "2026-03-01T01:15:00Z" }),
    ]);
    expect(missingDay.map((g) => g.date)).toEqual(["2026-03-02", "2026-03-01"]);
  });
});

describe("R6 C10 & C5 · Unicode-safe lead truncation and localized C4 summary", () => {
  it("preserves surrogate pairs and composite emoji clusters when truncating markdown leads", () => {
    for (const [input, limit, expected] of [
      ["123😀xyz", 4, "123😀…"],
      [`${"x".repeat(219)}😀xyz`, 220, `${"x".repeat(219)}😀…`],
      ["ab👨‍👩‍👧‍👦cd", 3, "ab👨‍👩‍👧‍👦…"],
      ["123🇺🇸xyz", 4, "123🇺🇸…"],
    ] as const) {
      const lead = extractCleanMarkdownLead(input, limit);
      expect(isWellFormedUnicode(lead)).toBe(true);
      expect(lead).toBe(expected);
    }
  });

  it("formats C4 summary in the active locale without Russian literals in non-RU locales and preserves RU declensions", () => {
    expect(formatC4KnowledgeSummary(1, 1, 1, "ru")).toBe(
      "Документ из базы знаний · 1 компонент C4 · 1 контракт · 1 трасса кода.",
    );
    expect(formatC4KnowledgeSummary(2, 2, 2, "ru")).toBe(
      "Документ из базы знаний · 2 компонента C4 · 2 контракта · 2 трассы кода.",
    );
    expect(formatC4KnowledgeSummary(5, 5, 5, "ru")).toBe(
      "Документ из базы знаний · 5 компонентов C4 · 5 контрактов · 5 трасс кода.",
    );
    expect(formatC4KnowledgeSummary(1, 1, 1, "en")).toBe(
      "Knowledge base document · 1 C4 component · 1 contract · 1 code trace.",
    );
    expect(formatC4KnowledgeSummary(2, 3, 4, "en")).toBe(
      "Knowledge base document · 2 C4 components · 3 contracts · 4 code traces.",
    );

    const nonRuLocales: Locale[] = ["en", "de", "es", "fr", "pt-BR", "ja", "ko", "zh-CN"];
    for (const locale of nonRuLocales) {
      const docs = mapKnowledgeToDocs(makeKnowledgeResponse({ components: 2, relations: 1, traces: 3 }), locale);
      const c4 = docs.find((d) => d.id === "live-c4");
      expect(c4).toBeDefined();
      expect(/[А-Яа-яЁё]/.test(c4!.summary)).toBe(false);
    }

    setLocale("en", { persist: false, notifyBridge: false });
    expect(
      mapKnowledgeToDocs(makeKnowledgeResponse({ components: 1, relations: 2, traces: 0 })).find((d) => d.id === "live-c4")?.summary,
    ).toBe("Knowledge base document · 1 C4 component · 2 contracts · 0 code traces.");

    setLocale("ru", { persist: false, notifyBridge: false });
    expect(
      mapKnowledgeToDocs(makeKnowledgeResponse({ components: 1, relations: 2, traces: 5 })).find((d) => d.id === "live-c4")?.summary,
    ).toBe("Документ из базы знаний · 1 компонент C4 · 2 контракта · 5 трасс кода.");
  });
});

describe("R6 C12 · future timestamps are not labeled as Now", () => {
  it("formats future timestamps as dates while keeping Now for current/sub-minute past times", () => {
    const fixedNow = Date.parse("2026-03-01T01:15:00Z");
    Date.now = () => fixedNow;

    setLocale("en", { persist: false, notifyBridge: false });
    expect(formatShortTime("2026-03-01T01:15:00Z")).toBe("Now");
    expect(formatShortTime("2026-03-01T01:14:30Z")).toBe("Now");
    expect(formatShortTime("2026-03-01T01:13:00Z")).toBe("2m");
    expect(formatShortTime("2025-03-01T01:15:00Z")).toBe(formatShortDate("2025-03-01T01:15:00Z", "en"));
    expect(formatShortTime("2027-03-01T01:15:00Z")).toBe(formatShortDate("2027-03-01T01:15:00Z", "en"));
    expect(formatShortTime("2027-03-01T01:15:00Z")).not.toBe("Now");
    expect(formatShortTime("2026-03-01T01:20:00Z")).toBe(formatShortDate("2026-03-01T01:20:00Z", "en"));

    setLocale("ru", { persist: false, notifyBridge: false });
    expect(formatShortTime("2027-03-01T01:15:00Z")).toBe(formatShortDate("2027-03-01T01:15:00Z", "ru"));
    expect(formatShortTime("2027-03-01T01:15:00Z")).not.toBe("сейчас");
  });
});

describe("R6 bonus · end-to-end reply send-chain (useDeskMutations -> useDeskControls -> submitReplyDraft)", () => {
  it("propagates confirmed true through inbox and task routes, closing composer and clearing unchanged draft", async () => {
    const sent: Command[] = [];
    globalThis.fetch = (async (_input, init) => {
      sent.push(JSON.parse(String(init?.body)));
      return Response.json({ rev: 51 });
    }) as typeof fetch;

    for (const route of ["inbox", "task"] as const) {
      let activeComposer: string | null = "entity:VRN-12";
      const { controls, entity, client } = mountSendChain({
        mode: "live",
        snapshot: makeMixedSnapshot(),
        onActiveComposerChange: (next) => { activeComposer = next; },
      });
      const targetEntity = route === "task" ? ({ ...entity!, inboxItem: undefined } as StreamEntity) : entity!;
      let draft = "мой ответ";
      const beforeCount = sent.length;
      const ok = await submitReplyDraft({
        draft,
        targetLetterId: 1,
        onSendReply: (text, targetId) => controls.handleSendReplyFor(targetEntity, text, targetId),
        onDraftChange: (next) => { draft = typeof next === "function" ? next(draft) : next; },
      });

      expect(sent.length - beforeCount).toBe(1);
      expect(ok).toBe(true);
      expect(activeComposer).toBeNull();
      expect(draft).toBe("");
      client.clear();
    }
  });

  it("preserves newer user edits made while reply request is in flight", async () => {
    let releaseFetch!: () => void;
    const gate = new Promise<void>((resolve) => { releaseFetch = resolve; });
    let fetchStarted!: () => void;
    const started = new Promise<void>((resolve) => { fetchStarted = resolve; });
    globalThis.fetch = (async () => {
      fetchStarted();
      await gate;
      return Response.json({ rev: 51 });
    }) as typeof fetch;

    let activeComposer: string | null = "entity:VRN-12";
    const { controls, entity, client } = mountSendChain({
      mode: "live",
      snapshot: makeMixedSnapshot(),
      onActiveComposerChange: (next) => { activeComposer = next; },
    });

    let draft = "мой ответ";
    const pending = submitReplyDraft({
      draft,
      targetLetterId: 1,
      onSendReply: (text, targetId) => controls.handleSendReplyFor(entity!, text, targetId),
      onDraftChange: (next) => { draft = typeof next === "function" ? next(draft) : next; },
    });

    await started;
    draft = "мой ответ + дописано";
    releaseFetch();
    const ok = await pending;

    expect(ok).toBe(true);
    expect(activeComposer).toBeNull();
    expect(draft).toBe("мой ответ + дописано");
    client.clear();
  });

  it("returns false on server error and keeps composer open with draft intact for both routes", async () => {
    globalThis.fetch = (async () =>
      new Response(JSON.stringify({ error: "conflict" }), {
        status: 409,
        headers: { "Content-Type": "application/json" },
      })) as typeof fetch;

    for (const route of ["inbox", "task"] as const) {
      let activeComposer: string | null = "entity:VRN-12";
      const { controls, entity, client } = mountSendChain({
        mode: "live",
        snapshot: makeMixedSnapshot(),
        onActiveComposerChange: (next) => { activeComposer = next; },
      });
      const targetEntity = route === "task" ? ({ ...entity!, inboxItem: undefined } as StreamEntity) : entity!;
      let draft = "не терять этот черновик";
      const ok = await submitReplyDraft({
        draft,
        targetLetterId: 1,
        onSendReply: (text, targetId) => controls.handleSendReplyFor(targetEntity, text, targetId),
        onDraftChange: (next) => { draft = typeof next === "function" ? next(draft) : next; },
      });

      expect(ok).toBe(false);
      expect(activeComposer).toBe("entity:VRN-12");
      expect(draft).toBe("не терять этот черновик");
      client.clear();
    }
  });

  it("returns false when live mode is not ready and true in demo mode", async () => {
    const liveNotReady = mountSendChain({ mode: "live", snapshot: undefined, onActiveComposerChange: () => {} });
    const fakeInbox = { id: "in-1", task: "VRN-12", title: "План" } as Parameters<typeof liveNotReady.desk.sendReply>[0];
    const fakeTask = { id: "ta", code: "VRN-12", title: "План", letters: [] } as unknown as Parameters<typeof liveNotReady.desk.sendTaskReply>[0];

    expect(await liveNotReady.desk.sendReply(fakeInbox, "тест")).toBe(false);
    expect(await liveNotReady.desk.sendTaskReply(fakeTask, "тест")).toBe(false);
    liveNotReady.client.clear();

    const demo = mountSendChain({ mode: "demo", onActiveComposerChange: () => {} });
    expect(await demo.desk.sendReply(fakeInbox, "тест")).toBe(true);
    expect(await demo.desk.sendTaskReply(fakeTask, "тест")).toBe(true);
    demo.client.clear();
  });
});
