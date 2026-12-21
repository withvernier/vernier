import { describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MOCK_KNOWLEDGE_DOCS, type KnowledgeDoc } from "@/data/mock-desk";
import { C4NodeSheet, InteractiveC4Map } from "@/features/desk/c4-node-sheet";
import { DeskOverlayStage, type DeskOverlayMode } from "@/features/desk/desk-overlay-stage";
import { DocSheet } from "@/features/desk/sheets/doc-sheet";
import { buildRealityGraph } from "@/lib/reality-graph";

describe("Desk UI sheet rendering smoke tests", () => {
  const graph = buildRealityGraph({
    entities: [],
    docs: MOCK_KNOWLEDGE_DOCS,
  });

  it("renders InteractiveC4Map with launcher attributes for every C4 node", () => {
    const c4Doc = MOCK_KNOWLEDGE_DOCS.find((d) => d.category === "c4");
    expect(c4Doc).toBeDefined();

    const html = renderToStaticMarkup(
      React.createElement(InteractiveC4Map, {
        nodes: c4Doc!.c4Nodes ?? [],
        relations: c4Doc!.relations ?? [],
        graph,
      }),
    );

    expect(html).toContain('data-flow-launcher="c4:api"');
    expect(html).toContain("Интерактивная карта C4");
  });

  it("renders C4NodeSheet with component boundaries, contracts, and code layer", () => {
    const html = renderToStaticMarkup(
      React.createElement(C4NodeSheet, {
        nodeId: "api",
        graph,
        onOpenC4Node: () => {},
        onOpenDoc: () => {},
        onOpenTask: () => {},
        onOpenDiff: () => {},
        onCloseSheet: () => {},
      }),
    );

    expect(html).toContain("C4 · api");
    expect(html).toContain("Контракты C4");
    expect(html).toContain('data-flow-link="c4:ui"');
  });

  it("renders honest missing-doc empty state in DocSheet without substituting another document", () => {
    const html = renderToStaticMarkup(
      React.createElement(DocSheet, {
        doc: undefined,
        missingDocQuery: "ADR-9999",
        graph,
        onCloseSheet: () => {},
        onOpenKnowledge: () => {},
      }),
    );

    expect(html).toContain("ADR-9999");
    expect(html).toContain("Документ не найден");
    expect(html).not.toContain("ADR-0014");
  });

  it("deduplicates C4 contracts, renders epistemic status chips, and splits violations vs missing cleanly", () => {
    const docs: KnowledgeDoc[] = [
      {
        id: "live-c4",
        category: "c4",
        code: "C4 · Live Architecture",
        title: "Vernier",
        status: "Live · main",
        updated: "abc1234",
        summary: "C4",
        c4Nodes: [
          {
            id: "mail-ui",
            label: "Письма и решения",
            tech: "web/src",
            layer: "client",
            container: "mailbox",
            codePaths: ["web/src"],
          },
          {
            id: "desk",
            label: "HTTP и обработка команд",
            tech: "internal/desk",
            layer: "core",
            container: "server",
            codePaths: ["internal/desk", "cmd/vrn-desk"],
          },
          {
            id: "gitcheck",
            label: "Проверки Git",
            tech: "internal/gitcheck",
            layer: "core",
            container: "server",
            codePaths: ["internal/gitcheck"],
          },
          {
            id: "eval",
            label: "Evaluator",
            tech: "internal/eval",
            layer: "client",
            container: "cli",
            codePaths: ["internal/eval"],
          },
          {
            id: "model",
            label: "Данные задач",
            tech: "internal/desk/tables.sql",
            layer: "storage",
            container: "postgres",
            codePaths: ["internal/desk/tables.sql"],
          },
        ],
        relations: [
          { from: "mailbox", to: "server", label: "HTTP" },
          { from: "server", to: "postgres", label: "SQL" },
          { from: "mail-ui", to: "desk", label: "HTTP JSON" },
          { from: "desk", to: "gitcheck", label: "Проверки Git" },
          { from: "desk", to: "eval", label: "Изолированный прогон" },
          { from: "desk", to: "model", label: "SQL" },
        ],
      },
    ];

    const epistemicGraph = buildRealityGraph({
      entities: [],
      docs,
      reflexion: {
        ok: false,
        observed_edges: 2,
        convergences: [
          {
            from: "mail-ui",
            to: "desk",
            samples: ["web/src/api/mutator.ts:12"],
            signals: ["http", "sse"],
          } as never,
          {
            from: "desk",
            to: "gitcheck",
            samples: ["internal/desk/merge.go:8"],
          },
        ],
        divergences: [
          {
            from: "gitcheck",
            to: "desk",
            samples: ["internal/gitcheck/bad.go:19 -> internal/desk"],
          },
        ],
        absences: [
          { from: "desk", to: "model", label: "SQL" },
          { from: "desk", to: "eval", label: "Изолированный прогон" },
        ],
        uninstrumented: [],
      },
    });

    const deskHtml = renderToStaticMarkup(
      React.createElement(C4NodeSheet, {
        nodeId: "desk",
        graph: epistemicGraph,
        onOpenC4Node: () => {},
        onOpenDoc: () => {},
        onOpenTask: () => {},
        onOpenDiff: () => {},
        onCloseSheet: () => {},
      }),
    );

    // Honest declared counts strictly from c4_depends_on: 1 in (mail-ui), 3 out (gitcheck, eval, model)
    expect(deskHtml).toContain("Контракты C4 (1 вх · 3 исх)");

    // Each peer C4 component appears EXACTLY ONCE (even gitcheck which has both declared out + divergence in!)
    expect(deskHtml.match(/data-c4-contract-peer="c4:gitcheck"/g)?.length).toBe(1);
    expect(deskHtml.match(/data-c4-contract-peer="c4:mail-ui"/g)?.length).toBe(1);
    expect(deskHtml.match(/data-c4-contract-peer="c4:eval"/g)?.length).toBe(1);
    expect(deskHtml.match(/data-c4-contract-peer="c4:model"/g)?.length).toBe(1);

    // Bidirectional symbol for gitcheck (declared out + divergence in) and highest precedence status
    expect(deskHtml).toContain("⇄");
    expect(deskHtml).toContain("gitcheck");
    expect(deskHtml).toContain("расхождение");
    expect(deskHtml).toContain("HTTP+SSE");
    expect(deskHtml).toContain("HTTP/SQL");
    expect(deskHtml).toContain("не найдено");

    // Split alert sections: red violations (1) vs amber missing (1); runtime desk->model is in NEITHER!
    expect(deskHtml).toContain("Нарушения архитектуры (1)");
    expect(deskHtml).toContain("Не найдено в коде (1)");
    expect(deskHtml).not.toContain("Расхождения (");

    // mail-ui sheet: 0 in · 1 out, zero red violations, zero amber missing
    const uiHtml = renderToStaticMarkup(
      React.createElement(C4NodeSheet, {
        nodeId: "mail-ui",
        graph: epistemicGraph,
        onOpenC4Node: () => {},
        onOpenDoc: () => {},
        onOpenTask: () => {},
        onOpenDiff: () => {},
        onCloseSheet: () => {},
      }),
    );
    expect(uiHtml).toContain("Контракты C4 (0 вх · 1 исх)");
    expect(uiHtml).not.toContain("Нарушения архитектуры");
    expect(uiHtml).not.toContain("Не найдено в коде");

    // model sheet: runtime-only edge must NEVER show red violations OR amber missing!
    const modelHtml = renderToStaticMarkup(
      React.createElement(C4NodeSheet, {
        nodeId: "model",
        graph: epistemicGraph,
        onOpenC4Node: () => {},
        onOpenDoc: () => {},
        onOpenTask: () => {},
        onOpenDiff: () => {},
        onCloseSheet: () => {},
      }),
    );
    expect(modelHtml).toContain("Контракты C4 (1 вх · 0 исх)");
    expect(modelHtml).toContain("HTTP/SQL");
    expect(modelHtml).not.toContain("Нарушения архитектуры");
    expect(modelHtml).not.toContain("Не найдено в коде");

    // InteractiveC4Map: zero false ≠ conflict pills on mail-ui, model, eval; real ≠ 1 on desk & gitcheck
    const mapHtml = renderToStaticMarkup(
      React.createElement(InteractiveC4Map, {
        nodes: docs[0].c4Nodes ?? [],
        relations: docs[0].relations ?? [],
        graph: epistemicGraph,
      }),
    );
    expect(mapHtml.match(/≠ 1/g)?.length).toBe(2);
  });

  it("renders all 5 blurred DeskOverlayStage panels (expose, today, knowledge, graph, search)", async () => {
    const qc = new QueryClient();
    const renderMode = (mode: DeskOverlayMode) =>
      renderToStaticMarkup(
        React.createElement(
          QueryClientProvider,
          { client: qc },
          React.createElement(DeskOverlayStage, {
            mode,
            onClose: () => {},
            onSwitchMode: () => {},
            sheets: [{ id: "stream:root", kind: "stream" }],
            focusedSheetId: "stream:root",
            entities: [],
            docs: MOCK_KNOWLEDGE_DOCS,
            isLive: false,
            isInboxZero: true,
            realityGraph: graph,
            paletteActions: [
              {
                id: "a-graph",
                group: "Панели",
                label: "Живой граф реальности",
                shortcut: "G",
                onSelect: () => {},
              },
            ],
            onFocusSheet: () => {},
            onCloseSheet: () => {},
            onReorderSheet: () => {},
            onSelectGraphNode: () => {},
            onOpenEntityFromOverlay: () => {},
            onOpenDocFromOverlay: () => {},
            onSwitchToThreads: () => {},
            onRefresh: () => {},
          }),
        ),
      );

    expect(renderMode(null)).toBe("");
    expect(renderMode({ kind: "expose" })).toContain('data-desk-overlay="expose"');
    expect(renderMode({ kind: "today" })).toContain('data-desk-overlay="today"');
    expect(renderMode({ kind: "today" })).toContain('data-today-shift-overlay="true"');
    expect(renderMode({ kind: "today" })).toContain("Сегодня — смена");
    // Trigger lazy overlay chunks (KnowledgeNavigatorSheet, GraphOverlay) and await module resolution
    renderMode({ kind: "knowledge", tab: "catalog" });
    renderMode({ kind: "graph" });
    await new Promise((resolve) => setTimeout(resolve, 25));
    expect(renderMode({ kind: "knowledge", tab: "catalog" })).toContain(
      'data-desk-overlay="knowledge"',
    );
    expect(renderMode({ kind: "knowledge", tab: "catalog" })).toContain("Документы");
    expect(renderMode({ kind: "graph" })).toContain('data-desk-overlay="graph"');
    expect(renderMode({ kind: "graph" })).toContain("Граф реальности");
    const search = renderMode({ kind: "search" });
    expect(search).toContain('data-desk-overlay="search"');
    expect(search).toContain('role="combobox"');
    expect(search).toContain("max-w-[900px]");
    expect(search).toContain("backdrop-blur-[4px]");
    expect(search).toContain("bg-canvas/55");
    expect(renderMode({ kind: "knowledge", tab: "catalog" })).toContain("backdrop-blur-[6px]");
    expect(search).toContain("Живой граф реальности");
    expect(search).toContain('role="listbox"');
  });
});
