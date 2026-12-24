import { describe, expect, test } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import type { RAGReadResponse, RAGSearchHit, RAGSearchResponse } from "@/api/desk/rag";
import { KnowledgeRAGSearchResults } from "@/features/desk/knowledge-rag-section";
import { RAGSearchHitCard } from "@/features/desk/rag-search-hit-card";
import { getLocale, setLocale, type Locale } from "@/lib/i18n";

function withLocale(locale: Locale, run: () => void): void {
  const previousLocale = getLocale();
  const options = { persist: false, notifyBridge: false };
  try {
    setLocale(locale, options);
    run();
  } finally {
    setLocale(previousLocale, options);
  }
}

const sampleHit: RAGSearchHit = {
  uri: "rag://pkg-vernier/huma.md",
  source_key: "pkg-vernier",
  title: "Why Huma?",
  section_path: "Why Huma? > Compatibility",
  snippet: "Huma is built on Go conventions.",
  score: 0.03,
  authority: 3,
  trust: "untrusted",
  content_sha256: "abcdef1234567890",
};

const samplePreview: RAGReadResponse = {
  uri: sampleHit.uri,
  title: sampleHit.title,
  content: "## Starting Points\n\nUse `huma.NewRouter` for typed routes.",
  content_sha256: "abcdef1234567890",
  authority: 3,
  trust: "untrusted",
  tainted: false,
};

describe("RAGSearchHitCard and KnowledgeRAGSearchResults", () => {
  test("renders open button and clickable title when onOpenDoc is provided", () => {
    withLocale("ru", () => {
      const html = renderToStaticMarkup(
        <RAGSearchHitCard
          hit={sampleHit}
          copiedUri={null}
          preview={null}
          loadingUri={null}
          onCopyUri={() => {}}
          onToggleRead={() => {}}
          onOpenDoc={() => {}}
        />,
      );
      expect(html).toContain('data-rag-open-uri="rag://pkg-vernier/huma.md"');
      expect(html).toContain('data-rag-open-title="rag://pkg-vernier/huma.md"');
      expect(html).toContain("Открыть");
    });
  });

  test("omits open controls when onOpenDoc is not provided", () => {
    const html = renderToStaticMarkup(
      <RAGSearchHitCard
        hit={sampleHit}
        copiedUri={null}
        preview={null}
        loadingUri={null}
        onCopyUri={() => {}}
        onToggleRead={() => {}}
      />,
    );
    expect(html).not.toContain("data-rag-open-uri");
    expect(html).not.toContain("data-rag-open-title");
  });

  test("renders expanded markdown section preview through MarkdownProse", () => {
    const html = renderToStaticMarkup(
      <RAGSearchHitCard
        hit={sampleHit}
        copiedUri={null}
        preview={samplePreview}
        loadingUri={null}
        onCopyUri={() => {}}
        onToggleRead={() => {}}
        onOpenDoc={() => {}}
      />,
    );
    expect(html).toContain("<h2");
    expect(html).toContain("Starting Points");
    expect(html).toContain("<code");
    expect(html).toContain("huma.NewRouter");
    expect(html).not.toContain("## Starting Points");
  });

  test("wires onOpenDoc through KnowledgeRAGSearchResults", () => {
    withLocale("en", () => {
      const opened: string[] = [];
      const result: RAGSearchResponse = {
        mode: "hybrid",
        hits: [sampleHit],
      };
      const html = renderToStaticMarkup(
        <KnowledgeRAGSearchResults result={result} onOpenDoc={(uri) => opened.push(uri)} />,
      );
      expect(html).toContain('data-rag-open-uri="rag://pkg-vernier/huma.md"');
      expect(html).toContain("Open");
      expect(opened).toEqual([]);
    });
  });
});
