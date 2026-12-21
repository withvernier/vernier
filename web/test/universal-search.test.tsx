import { afterEach, describe, expect, it } from "bun:test";
import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import * as React from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import type { UniversalSearchHit } from "@/api/generated/model";
import { MOCK_KNOWLEDGE_DOCS } from "@/data/mock-desk";
import { KnowledgeNavigatorSheet } from "@/features/desk/knowledge-sheet";
import type { CommandAction } from "@/features/search/types";
import {
  buildDisplaySections,
  getUniversalSearchBridge,
  registerUniversalSearchBridge,
} from "@/features/search/universal-search-bridge";
import {
  mergeUniversalResults,
  parseSearchInput,
  stripLeadingSearchPrefix,
} from "@/features/search/universal-search-merge";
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

  it("groups initial items cleanly without capping or skipping revisited groups", () => {
    const items = mergeUniversalResults({
      clientActions: Array.from({ length: 19 }, (_, i) => ({
        id: "cmd-" + i,
        label: "Action " + i,
        group: i % 2 ? "Odd" : "Even",
        onSelect() {},
      })),
      serverHits: [],
      cleanQuery: "",
      filter: "all",
      onOpenHit: () => {},
      serverGroupLabel: "Best matches",
    });
    const sections = buildDisplaySections(items, false, "Best matches");
    const ids = sections.flatMap((section) =>
      section.entries.map(({ item }) => Number(item.id.replace("cmd-", ""))),
    );
    expect(ids).toHaveLength(19);
    expect(ids.slice(8, 12)).toEqual([16, 18, 1, 3]);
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

  it("wires WeakMap bridge registration on actions without global leakage", () => {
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

    bridge?.onAskCoordinator?.("nonexistent-xyz-query");
    expect(asked).toEqual(["nonexistent-xyz-query"]);
  });
});
