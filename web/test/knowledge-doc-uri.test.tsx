import { describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { getGetKnowledgeDocQueryKey } from "@/api/generated/desk";
import { MOCK_KNOWLEDGE_DOCS, type KnowledgeDoc } from "@/data/mock-desk";
import { DocSheet } from "@/features/desk/sheets/doc-sheet";
import { mapIndexedDocResponse } from "@/features/desk/sheets/use-indexed-doc";
import {
  findKnowledgeDoc,
  isIndexedKnowledgeDocPath,
  normalizeKnowledgeDocQuery,
  sheetShortLabel,
} from "@/features/desk/sliding-desk";
import { DeskSpinePreview } from "@/features/desk/sliding/desk-spine-preview";
import type { SlidingDeskState } from "@/features/desk/sliding/use-sliding-desk";

const LONG_REPO_KEY = "local-789f0499ddee0077fd5703dcb01b7e0f358328cea772ddcdc6c12312810f9fe5";

describe("VRN-322: knowledge URI normalization, indexed doc loading, and overflow safety", () => {
  it("normalizes viking://resources/git/<repo>/ and viking://resources/local/ to relative paths", () => {
    expect(
      normalizeKnowledgeDocQuery(`viking://resources/git/${LONG_REPO_KEY}/docs/agent.md`),
    ).toBe("docs/agent.md");
    expect(
      normalizeKnowledgeDocQuery(`viking://resources/git/${LONG_REPO_KEY}/README.md`),
    ).toBe("README.md");
    expect(
      normalizeKnowledgeDocQuery(
        `viking://resources/git/${LONG_REPO_KEY}/openspec/changes/vrn-322/proposal.md`,
      ),
    ).toBe("openspec/changes/vrn-322/proposal.md");
    expect(normalizeKnowledgeDocQuery("viking://resources/local/docs/guide/getting-started.md")).toBe(
      "docs/guide/getting-started.md",
    );
    expect(normalizeKnowledgeDocQuery("viking://resources/private/secret.md")).toBe(
      "viking://resources/private/secret.md",
    );
    expect(normalizeKnowledgeDocQuery("docs/agent.md")).toBe("docs/agent.md");
  });

  it("allows only the 5 indexed knowledge roots for /api/knowledge/doc fallback", () => {
    expect(isIndexedKnowledgeDocPath("docs/agent.md")).toBe(true);
    expect(isIndexedKnowledgeDocPath(`viking://resources/git/${LONG_REPO_KEY}/docs/agent.md`)).toBe(true);
    expect(isIndexedKnowledgeDocPath("README.md")).toBe(true);
    expect(isIndexedKnowledgeDocPath("openspec/architecture.yaml")).toBe(true);
    expect(isIndexedKnowledgeDocPath("openspec/specs/mail/spec.md")).toBe(true);
    expect(isIndexedKnowledgeDocPath("openspec/changes/demo/proposal.md")).toBe(true);

    expect(isIndexedKnowledgeDocPath("openspec/changes/archive/old/proposal.md")).toBe(false);
    expect(isIndexedKnowledgeDocPath("viking://resources/private/secret.md")).toBe(false);
    expect(isIndexedKnowledgeDocPath("../internal/desk/db.go")).toBe(false);
    expect(isIndexedKnowledgeDocPath("internal/desk/db.go")).toBe(false);
    expect(isIndexedKnowledgeDocPath(".env")).toBe(false);
  });

  it("resolves normalized viking URIs in findKnowledgeDoc and does not hijack docs/architecture.md to C4", () => {
    const docsWithFilePath: KnowledgeDoc[] = [
      ...MOCK_KNOWLEDGE_DOCS,
      {
        id: "live-adr-0014",
        category: "adr",
        code: "ADR-0014",
        title: "Reality Graph",
        status: "accepted",
        updated: "2026-12-15",
        summary: "Graph ADR",
        filePath: "docs/adr/0014-reality-graph.md",
      },
    ];

    const specMatch = findKnowledgeDoc(
      docsWithFilePath,
      `viking://resources/git/${LONG_REPO_KEY}/openspec/specs/mail/spec.md`,
    );
    expect(specMatch?.code).toBe("openspec/specs/mail");

    const adrMatch = findKnowledgeDoc(
      docsWithFilePath,
      `viking://resources/git/${LONG_REPO_KEY}/docs/adr/0014-reality-graph.md`,
    );
    expect(adrMatch?.code).toBe("ADR-0014");

    const docGuideMatch = findKnowledgeDoc(
      docsWithFilePath,
      `viking://resources/git/${LONG_REPO_KEY}/docs/dev/architecture-guide.md`,
    );
    expect(docGuideMatch).toBeUndefined();

    expect(findKnowledgeDoc(docsWithFilePath, "openspec/architecture.yaml")?.category).toBe("c4");
    expect(findKnowledgeDoc(docsWithFilePath, "c4")?.category).toBe("c4");
  });

  it("strips viking:// prefix in sheetShortLabel for doc sheets", () => {
    expect(
      sheetShortLabel({
        id: "doc:docs/agent.md",
        kind: "doc",
        docQuery: `viking://resources/git/${LONG_REPO_KEY}/docs/agent.md`,
      }),
    ).toBe("docs/agent.md");
    expect(
      sheetShortLabel({
        id: "doc:mail",
        kind: "doc",
        docQuery: `viking://resources/git/${LONG_REPO_KEY}/openspec/specs/mail/spec.md`,
      }),
    ).toBe("mail");
  });

  it("maps /api/knowledge/doc responses for markdown and yaml files", () => {
    const mdDoc = mapIndexedDocResponse({
      path: "docs/agent.md",
      uri: `viking://resources/git/${LONG_REPO_KEY}/docs/agent.md`,
      title: "Agent Guide",
      body: "# Agent Guide\n\nSafe agent workflow instructions.",
      sha: "c90dcd281f26984e12340448dd7c17f5c1204dec",
      branch: "main",
      updated_at: "2026-12-15T18:00:00Z",
      updated_sha: "c90dcd281f26984e12340448dd7c17f5c1204dec",
      category: "doc",
      kind: "doc",
    });
    expect(mdDoc.code).toBe("docs/agent.md");
    expect(mdDoc.title).toBe("Agent Guide");
    expect(mdDoc.updated).toBe("2026-12-15 · c90dcd2");
    expect(mdDoc.summary).toContain("Safe agent workflow instructions.");

    const yamlDoc = mapIndexedDocResponse({
      path: "openspec/architecture.yaml",
      title: "openspec/architecture.yaml",
      body: "system:\n  name: Vernier\n",
      sha: "c90dcd281f26984e12340448dd7c17f5c1204dec",
      branch: "main",
      category: "c4",
      kind: "architecture",
    });
    expect(yamlDoc.sections?.[0]?.body).toContain("```yaml");
  });

  it("renders indexed document in DocSheet from /api/knowledge/doc cache instead of missing-doc placeholder", () => {
    const queryClient = new QueryClient();
    queryClient.setQueryData(getGetKnowledgeDocQueryKey({ path: "docs/agent.md" }), {
      path: "docs/agent.md",
      uri: `viking://resources/git/${LONG_REPO_KEY}/docs/agent.md`,
      title: "Инструкция агента",
      body: "# Инструкция агента\n\nВсе проиндексированные документы открываются напрямую.",
      sha: "c90dcd281f26984e12340448dd7c17f5c1204dec",
      branch: "main",
      category: "doc",
      kind: "doc",
    });

    const html = renderToStaticMarkup(
      React.createElement(
        QueryClientProvider,
        { client: queryClient },
        React.createElement(DocSheet, {
          doc: undefined,
          missingDocQuery: `viking://resources/git/${LONG_REPO_KEY}/docs/agent.md`,
          isLive: true,
          onCloseSheet: () => {},
        }),
      ),
    );

    expect(html).toContain("docs/agent.md");
    expect(html).toContain("Инструкция агента");
    expect(html).toContain("Все проиндексированные документы открываются напрямую.");
    expect(html).not.toContain("Документ не найден");
    expect(html).toContain("min-w-0 max-w-full shrink overflow-hidden");
  });

  it("renders missing-doc header and placeholder with truncation and break-all for long URIs", () => {
    const longUri = `viking://resources/private/${LONG_REPO_KEY}/very-long-unbroken-segment-without-spaces/secret-doc.md`;
    const html = renderToStaticMarkup(
      React.createElement(DocSheet, {
        doc: undefined,
        missingDocQuery: longUri,
        isLive: false,
        onCloseSheet: () => {},
      }),
    );

    expect(html).toContain("Документ не найден или не проиндексирован");
    expect(html).toContain("min-w-0 max-w-full shrink overflow-hidden");
    expect(html).toContain("break-all");
    expect(html).toContain(longUri);
  });

  it("constrains long URIs inside DeskSpinePreview without horizontal overflow", () => {
    const longUri = `viking://resources/git/${LONG_REPO_KEY}/docs/very-long-unbroken-document-path-segment.md`;
    const mockState = {
      peekSpine: { sheetId: "doc:long", x: 64, y: 120 },
      overlayOpen: false,
      peekSheet: { id: "doc:long", kind: "doc", docQuery: longUri },
      peekMeta: {
        kindLabel: longUri,
        title: longUri,
        summary: longUri,
        dotClass: "bg-l2-bar",
      },
    } as unknown as SlidingDeskState;

    const html = renderToStaticMarkup(
      React.createElement(DeskSpinePreview, { state: mockState }),
    );

    expect(html).toContain("overflow-hidden");
    expect(html).toContain("truncate");
    expect(html).toContain("break-words");
  });
});
