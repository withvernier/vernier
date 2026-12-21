import { afterEach, describe, expect, it } from "bun:test";
import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import * as React from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import type { UniversalSearchHit } from "@/api/generated/model";
import {
  CommandPalettePanel,
  type CommandAction,
} from "@/features/search/command-palette";
import { MOCK_KNOWLEDGE_DOCS } from "@/data/mock-desk";
import { KnowledgeNavigatorSheet } from "@/features/desk/knowledge-sheet";
import type { UniversalSearchBridge } from "@/features/search/types";
import {
  getUniversalSearchBridge,
  registerUniversalSearchBridge,
} from "@/features/search/universal-search-bridge";
import {
  mergeUniversalResults,
  parseSearchInput,
  stripLeadingSearchPrefix,
} from "@/features/search/universal-search-merge";
import { currentSearchResult } from "@/features/search/use-universal-search";
import { UniversalSearchPreview } from "@/features/search/universal-search-preview";
import { getLocale, setLocale, t } from "@/lib/i18n";

const TEST_DIR = dirname(fileURLToPath(import.meta.url));
const INITIAL_LOCALE = getLocale();

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

function sampleClientActions(opened: string[] = []): CommandAction[] {
  return [
    {
      id: "ent-VRN-573",
      group: "Tasks",
      label: "VRN-573 · Unified universal Spotlight search",
      hint: "active",
      category: "tasks",
      kind: "task",
      code: "VRN-573",
      title: "Unified universal Spotlight search",
      canonicalKey: "task:vrn-573",
      onSelect: () => opened.push("task:VRN-573"),
    },
    {
      id: "doc-adr-0025",
      group: "Documents",
      label: "ADR-0025 · Quiet Precision Design System",
      hint: "accepted",
      category: "docs",
      kind: "adr",
      code: "ADR-0025",
      title: "Quiet Precision Design System",
      path: "docs/adr/ADR-0025-quiet-precision.md",
      status: "accepted",
      onSelect: () => opened.push("doc:ADR-0025"),
    },
    {
      id: "doc-spec-mail",
      group: "Documents",
      label: "OpenSpec · mail",
      hint: "OpenSpec",
      category: "docs",
      kind: "spec",
      code: "openspec/specs/mail/spec.md",
      title: "mail",
      path: "openspec/specs/mail/spec.md",
      onSelect: () => opened.push("spec:mail"),
    },
    {
      id: "c4-desk",
      group: "Architecture",
      label: "C4 · desk",
      hint: "HTTP and command server",
      category: "docs",
      kind: "c4",
      code: "desk",
      title: "HTTP and command server",
      path: "openspec/architecture.yaml",
      onSelect: () => opened.push("c4:desk"),
    },
    {
      id: "a-graph",
      group: "Panels",
      label: "Live Reality Graph",
      shortcut: "G",
      category: "commands",
      kind: "command",
      onSelect: () => opened.push("cmd:graph"),
    },
  ];
}

function sampleServerHits(): UniversalSearchHit[] {
  return [
    {
      id: "task:VRN-573",
      kind: "task",
      code: "VRN-573",
      title: "Unified universal Spotlight search",
      snippet: "Replace split search with a single Cmd+K Spotlight.",
      status: "active",
      score: 48,
      target_kind: "task",
      target_id: "VRN-573",
    },
    {
      id: "adr:ADR-0025",
      kind: "adr",
      code: "ADR-0025",
      title: "Quiet Precision Design System",
      path: "docs/adr/ADR-0025-quiet-precision.md",
      snippet: "No card-in-card, clean hairlines, calm contrast.",
      status: "accepted",
      score: 44,
      target_kind: "doc",
      target_id: "docs/adr/ADR-0025-quiet-precision.md",
    },
    {
      id: "adr:ADR-0004",
      kind: "adr",
      code: "ADR-0004",
      title: "Legacy split search panel",
      path: "docs/adr/ADR-0004-legacy-search.md",
      snippet: "Superseded by universal Cmd+K search.",
      status: "superseded",
      stale: true,
      score: 52,
      target_kind: "doc",
      target_id: "docs/adr/ADR-0004-legacy-search.md",
    },
    {
      id: "spec:mail",
      kind: "spec",
      code: "mail",
      title: "Mail protocol",
      path: "openspec/specs/mail/spec.md",
      snippet: "Deterministic thread delivery.",
      status: "active",
      score: 36,
      target_kind: "doc",
      target_id: "openspec/specs/mail/spec.md",
    },
    {
      id: "c4:desk",
      kind: "c4",
      code: "desk",
      title: "HTTP and command server",
      path: "openspec/architecture.yaml",
      snippet: "capabilities: mail, work-review",
      status: "active",
      score: 34,
      target_kind: "c4",
      target_id: "desk",
    },
    {
      id: "code:internal/desk/universal_search.go",
      kind: "code",
      code: "universal_search.go",
      title: "universal_search.go",
      path: "internal/desk/universal_search.go",
      line: 92,
      snippet: "func (a *App) searchUniversal(ctx context.Context, req UniversalSearchRequest)",
      status: "active",
      score: 40,
      target_kind: "code",
      target_id: "internal/desk/universal_search.go",
    },
  ];
}

describe("universal search merge, prefix parsing, and deduplication", () => {
  it("parses #, @, /, and > quick prefixes and strips them when switching filters", () => {
    expect(parseSearchInput("#VRN-573", "all")).toEqual({
      raw: "#VRN-573",
      cleanQuery: "VRN-573",
      prefixChar: "#",
      prefixFilter: "tasks",
      effectiveFilter: "tasks",
    });
    expect(parseSearchInput("@ADR-0025", "all")).toEqual({
      raw: "@ADR-0025",
      cleanQuery: "ADR-0025",
      prefixChar: "@",
      prefixFilter: "docs",
      effectiveFilter: "docs",
    });
    expect(parseSearchInput("/universal_search", "all")).toEqual({
      raw: "/universal_search",
      cleanQuery: "universal_search",
      prefixChar: "/",
      prefixFilter: "code",
      effectiveFilter: "code",
    });
    expect(parseSearchInput(">graph", "all")).toEqual({
      raw: ">graph",
      cleanQuery: "graph",
      prefixChar: ">",
      prefixFilter: "commands",
      effectiveFilter: "commands",
    });
    expect(stripLeadingSearchPrefix("#VRN-573")).toBe("VRN-573");
    expect(stripLeadingSearchPrefix("plain query")).toBe("plain query");
  });

  it("deduplicates overlapping client and server entities, enriches metadata, and demotes stale items", () => {
    const merged = mergeUniversalResults({
      clientActions: sampleClientActions(),
      serverHits: sampleServerHits(),
      cleanQuery: "search",
      filter: "all",
      onOpenHit: () => {},
      serverGroupLabel: "Best matches",
    });

    const keys = merged.map((item) => item.canonicalKey);
    expect(new Set(keys).size).toBe(keys.length);

    const taskItem = merged.find((item) => item.canonicalKey === "task:vrn-573");
    expect(taskItem).toBeDefined();
    expect(taskItem?.source).toBe("client");
    expect(taskItem?.snippet).toContain("Cmd+K Spotlight");

    const adrFresh = merged.find((item) => item.canonicalKey === "adr:adr-0025");
    expect(adrFresh?.stale).toBeFalsy();
    const adrStale = merged.find((item) => item.canonicalKey === "adr:adr-0004");
    expect(adrStale?.stale).toBe(true);
    expect(merged.indexOf(adrFresh!)).toBeLessThan(merged.indexOf(adrStale!));

    const codeItem = merged.find(
      (item) => item.canonicalKey === "code:internal/desk/universal_search.go",
    );
    expect(codeItem?.category).toBe("code");
    expect(codeItem?.line).toBe(92);
  });

  it("enforces category filter pills across tasks, docs, code, and commands", () => {
    const common = {
      clientActions: sampleClientActions(),
      serverHits: sampleServerHits(),
      cleanQuery: "universal",
      onOpenHit: () => {},
      serverGroupLabel: "Best matches",
    };

    const tasks = mergeUniversalResults({ ...common, filter: "tasks" });
    expect(tasks.length).toBe(1);
    expect(tasks[0]?.canonicalKey).toBe("task:vrn-573");

    const code = mergeUniversalResults({ ...common, filter: "code" });
    expect(code.length).toBe(1);
    expect(code[0]?.path).toBe("internal/desk/universal_search.go");

    const docs = mergeUniversalResults({ ...common, filter: "docs" });
    expect(docs.every((d) => d.category === "docs")).toBe(true);
    expect(docs.some((d) => d.canonicalKey === "adr:adr-0004")).toBe(true);

    const commands = mergeUniversalResults({
      ...common,
      cleanQuery: "graph",
      filter: "commands",
    });
    expect(commands.length).toBe(1);
    expect(commands[0]?.id).toBe("a-graph");
  });
});

describe("CommandPalettePanel Spotlight UI, Live Preview, and Ask Chief Coordinator", () => {
  function panel(initialQuery: string) {
    return renderToStaticMarkup(
      <CommandPalettePanel actions={sampleClientActions()} initialQuery={initialQuery} onClose={() => {}} />,
    );
  }

  it("does not cap groups or skip actions when revisiting a group", () => {
    const actions = Array.from({ length: 19 }, (_, i) => ({
      id: "cmd-" + i, label: "Action " + i, group: i % 2 ? "Odd" : "Even", onSelect() {},
    }));
    const html = renderToStaticMarkup(<CommandPalettePanel actions={actions} onClose={() => {}} />);
    expect(html.match(/role="option"/g)).toHaveLength(19);
    const ids = [...html.matchAll(/data-search-item-id="cmd-(\d+)"/g)].map(match => Number(match[1]));
    expect(ids.slice(8, 12)).toEqual([16, 18, 1, 3]);
    expect(html).not.toContain("data-search-ask-coordinator");
  });

  // Keep the historical scenario name. The initial input now has the full list and preview.
  it("only exposes the input before a query in both languages", () => {
    for (const locale of ["ru", "en"] as const) {
      setLocale(locale, { persist: false, notifyBridge: false });
      for (const query of ["", "  "]) {
        const html = panel(query);
        expect(html).toContain('role="combobox"');
        expect(html).toContain('placeholder="' + t("search.placeholder", {}, locale) + '"');
        expect(html).toContain('aria-expanded="true"');
        expect(html).toContain('role="listbox"');
        expect(html).toContain(t("search.filterCommands", {}, locale));
        expect(html).toContain('data-search-filter="tasks"');
        expect(html).toContain("Live Reality Graph");
        expect(html).toContain("VRN-573");
        expect(html).toContain("ADR-0025");
      }
    }
  });

  it("offers commands at launch and keeps them separate during text searches", () => {
    expect(panel("#graph")).not.toContain("Live Reality Graph");
    expect(panel("@graph")).not.toContain("Live Reality Graph");
    expect(panel("graph")).toContain("Live Reality Graph");
    expect(panel("graph")).toContain('data-search-kind="command"');
    for (const query of [">", "  >  ", ">gra", "> graph"]) {
      const html = panel(query);
      expect(html).toContain("Live Reality Graph");
      expect(html).toContain('data-search-kind="command"');
      expect(html).not.toContain("VRN-573");
      expect(html).not.toContain("ADR-0025");
    }
    expect(panel(">spotlight")).not.toContain("VRN-573");
    expect(panel("#573")).toContain('data-search-kind="task"');
    expect(panel("@573")).not.toContain('data-search-kind="task"');
    expect(panel("@mail")).toContain('data-search-kind="spec"');
    expect(panel("/mail")).not.toContain('data-search-kind="spec"');
  });

  it("finds commands in All without a prefix and only commands with >", () => {
    const html = panel("a");
    expect(html).toContain('data-search-kind="task"');
    expect(html).toContain('data-search-kind="command"');
    expect(panel(">a")).not.toContain('data-search-kind="task"');
  });

  it("shows recent and active files immediately on the web Code tab without showing commands", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const html = renderToStaticMarkup(
      <CommandPalettePanel actions={[]} initialFilter="code" onClose={() => {}}
        universalSearch={{
          isLive: true,
          onOpenHit() {},
          fetchUniversal: async query => ({ query, hits: [], status: "ok", total: 0 }),
          code: {
            openFile() {},
            suggestions: [
              { path: "app/active.swift", group: "agent", detail: "VRN-1" },
              { path: "ui/index.tsx", group: "opened" },
            ],
          },
        }} />,
    );
    expect(html).toContain("active.swift");
    expect(html).toContain("ui/index.tsx");
    expect(html).toContain("Open file");
    expect(html).not.toContain('data-search-kind="command"');
  });

  it("drops previous results synchronously across edits, clearing, failures and repeated queries", () => {
    const run = async (query: string) => ({ query, status: "ok", hits: [], total: 0 });
    const request = { cleanQuery: "search", run };
    const previous = { request, hits: sampleServerHits(), failed: false };
    expect(currentSearchResult(request, previous).serverHits).toEqual(previous.hits);
    for (const next of [null, { ...request }, { cleanQuery: "other", run }]) {
      const state = currentSearchResult(next, previous);
      expect(state.serverHits).toEqual([]);
      expect(state.isLoading).toBe(Boolean(next));
      expect(state.resolvedQuery).toBe("");
    }
    const error = currentSearchResult(request, { request, hits: [], failed: true });
    expect(error.failed).toBe(true);
    expect(error.isLoading).toBe(false);
    expect(error.serverHits).toEqual([]);
  });

  // Filters are back in the palette. These assertions also cover the compact results list.
  it("renders human filter pills, 2-column preview, Ask Chief Coordinator fallback, and zero RAG/BM25 jargon", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const bridge: UniversalSearchBridge = {
      isLive: false,
      onOpenHit: () => {},
      onAskCoordinator: () => {},
    };

    const html = renderToStaticMarkup(
      <CommandPalettePanel
        frameless
        actions={sampleClientActions()}
        initialQuery="Spotlight"
        universalSearch={bridge}
        onClose={() => {}}
      />,
    );

    expect(html).toContain('data-universal-search="true"');
    expect(html).toContain('aria-expanded="true"');
    expect(html).toContain('role="listbox"');
    expect(html).toContain('aria-selected="true"');
    expect(html).toContain('aria-activedescendant=');
    expect(html).toContain("VRN-573");
    expect(html).toContain('data-search-filter="all"');
    expect(html).toContain('data-search-filter="commands"');
    expect(html).toContain("data-search-preview");
    expect(html).toContain("data-search-ask-coordinator");
    expect(html).toContain('role="option"');
    expect(html).toContain('data-search-kind="task"');
    expect(html).toContain("Ask Chief Coordinator");
    expect(html).not.toMatch(/\bRAG\b|\bBM25\b|OpenViking|гибридный поиск/i);
  });

  it("renders stale badge and warning notice in UniversalSearchPreview for superseded documents", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const staleHtml = renderToStaticMarkup(
      <UniversalSearchPreview
        item={{
          id: "srv-adr:ADR-0004",
          canonicalKey: "adr:adr-0004",
          category: "docs",
          kind: "adr",
          group: "Лучшие совпадения",
          label: "ADR-0004 · Legacy split search panel",
          title: "Legacy split search panel",
          code: "ADR-0004",
          path: "docs/adr/ADR-0004-legacy-search.md",
          snippet: "Superseded by universal Cmd+K search.",
          status: "superseded",
          stale: true,
          source: "server",
          score: 12,
          searchText: "adr-0004 legacy",
          onSelect: () => {},
        }}
      />,
    );

    expect(staleHtml).toContain('data-search-stale-badge="true"');
    expect(staleHtml).toContain("Устарел");
    expect(staleHtml).toContain("superseded");
    expect(staleHtml).toContain("docs/adr/ADR-0004-legacy-search.md");
  });

  it("renders code file path and line number with Copy path action hint in UniversalSearchPreview", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const codeHtml = renderToStaticMarkup(
      <UniversalSearchPreview
        item={{
          id: "srv-code:internal/desk/universal_search.go",
          canonicalKey: "code:internal/desk/universal_search.go",
          category: "code",
          kind: "code",
          group: "Best matches",
          label: "universal_search.go",
          title: "universal_search.go",
          code: "universal_search.go",
          path: "internal/desk/universal_search.go",
          line: 92,
          snippet: "func (a *App) searchUniversal(ctx context.Context)",
          source: "server",
          score: 40,
          searchText: "universal_search.go",
          onSelect: () => {},
        }}
      />,
    );

    expect(codeHtml).toContain("internal/desk/universal_search.go:92");
    expect(codeHtml).toContain("Line 92");
    expect(codeHtml).toContain("Copy file path");
  });
});

describe("KnowledgeNavigatorSheet duplicate Search tab removal & palette cleanup", () => {
  it("omits the redundant Search tab from KnowledgeNavigatorSheet and falls back cleanly on initialMode='search'", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const client = new QueryClient();
    const html = renderToStaticMarkup(
      <QueryClientProvider client={client}>
        <KnowledgeNavigatorSheet
          docs={MOCK_KNOWLEDGE_DOCS}
          isLive={false}
          initialMode="search"
          openDocIds={[]}
          onOpenDoc={() => {}}
          onCloseSheet={() => {}}
        />
      </QueryClientProvider>,
    );

    expect(html).toContain("Документы");
    expect(html).toContain("Память");
    expect(html).toContain('data-knowledge-index-toggle="true"');
    expect(html).not.toMatch(/role="tab"[^>]*>RAG</);
    expect(html).not.toContain('role="tab" aria-selected="true">Поиск<');
    expect(html).not.toContain('role="tab" aria-selected="false">Поиск<');
    expect(html).not.toContain("Ищем в индексе проекта");
  });

  it("removes legacy semantic search command from use-desk-palette and registers universal search bridge", () => {
    const src = readFileSync(resolve(TEST_DIR, "../src/app/use-desk-palette.tsx"), "utf8");
    expect(src).not.toContain("a-semantic-search");
    expect(src).not.toContain("гибридный поиск");
    expect(src).not.toContain("BM25");
    expect(src).toContain("registerUniversalSearchBridge");
  });

  it("interpolates Ask Chief Coordinator across locales cleanly", () => {
    expect(t("search.askCoordinator", { query: "auth flow" }, "en")).toBe(
      "Ask Chief Coordinator: “auth flow”",
    );
    expect(t("search.askCoordinator", { query: "поиск" }, "ru")).toBe(
      "Спросить Координатора: «поиск»",
    );
  });

  it("wires WeakMap bridge registration on actions without global leakage and renders empty state with Ask Coordinator", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const asked: string[] = [];
    const actions = registerUniversalSearchBridge(sampleClientActions(), {
      isLive: true,
      onOpenHit: () => {},
      onAskCoordinator: (q) => asked.push(q),
    });

    const bridge = getUniversalSearchBridge(actions);
    expect(bridge?.isLive).toBe(true);
    expect(getUniversalSearchBridge([])).toBeUndefined();

    const emptyHtml = renderToStaticMarkup(
      <CommandPalettePanel
        frameless
        actions={actions}
        initialQuery="nonexistent-xyz-query"
        onClose={() => {}}
      />,
    );
    expect(emptyHtml).toContain('data-search-empty="true"');
    expect(emptyHtml).toContain('data-search-loading="true"');
    expect(emptyHtml).toContain(t("search.searchingMore"));
    expect(emptyHtml).not.toContain("Nothing found");
    expect(emptyHtml).toContain('data-search-ask-coordinator="true"');
    expect(emptyHtml).toContain("Ask Chief Coordinator");
    const noMatches = renderToStaticMarkup(
      <CommandPalettePanel actions={[]} initialQuery="absent" onClose={() => {}} />,
    );
    expect(noMatches).toContain("Nothing found");

    bridge?.onAskCoordinator?.("nonexistent-xyz-query");
    expect(asked).toEqual(["nonexistent-xyz-query"]);
  });

  it("renders stale badge directly on search result rows for superseded client documents", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const actions: CommandAction[] = [
      ...sampleClientActions(),
      {
        id: "doc-adr-0004",
        group: "Documents",
        label: "ADR-0004 · Old Search",
        category: "docs",
        kind: "adr",
        code: "ADR-0004",
        title: "Old Search",
        status: "superseded",
        stale: true,
        onSelect: () => {},
      },
    ];
    const html = renderToStaticMarkup(
      <CommandPalettePanel
        frameless
        actions={actions}
        initialQuery="ADR-0004"
        onClose={() => {}}
      />,
    );
    expect(html).toContain('data-search-stale="true"');
    expect(html).toContain('data-search-stale-row="true"');
    expect(html).toContain("Outdated");
  });
});
