import { describe, expect, test } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import type { RAGReadResponse, RAGSearchHit, RAGSearchResponse } from "@/api/desk/rag";
import { KnowledgeRAGSearchResults } from "@/features/desk/knowledge-rag-section";
import { KnowledgeNavigatorSheet } from "@/features/desk/knowledge-sheet";
import { cleanRAGSnippet, RAGSearchHitCard } from "@/features/desk/rag-search-hit-card";
import { getLocale, setLocale, type Locale } from "@/lib/i18n";
import { overrideGlobals } from "../../../test/with-window";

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

const canonicalUri = "vernier://s-11111111-1111-4111-8111-111111111111/id/22222222-2222-4222-8222-222222222222/-/knowledge/sources/pkg-vernier/huma%20guide.md";
const openUri = `vernier://open?uri=${encodeURIComponent(canonicalUri)}`;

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
      expect(html).toContain('data-rag-copy-uri="rag://pkg-vernier/huma.md"');
      expect(html).toContain('data-knowledge-source="pkg-vernier"');
      expect(html).toContain('data-rag-trust="untrusted"');
      expect(html).not.toContain('data-slot="vernier-uri-badge"');
      expect(html).toContain("pkg-vernier · Why Huma? &gt; Compatibility");
      expect(html).toContain("font-semibold");
      expect(html).toContain("line-clamp-2");
      expect(html).toContain("Открыть рядом");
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

  test("renders the canonical copy and open badge in RAG results", () => {
    const result: RAGSearchResponse = {
      mode: "hybrid",
      hits: [{ ...sampleHit, uri: canonicalUri }],
    };
    const html = renderToStaticMarkup(<KnowledgeRAGSearchResults result={result} onOpenDoc={() => {}} />);

    expect(html).toContain('data-slot="vernier-uri-badge"');
    expect(html).toContain(`href="${openUri}"`);
    expect(html).toContain(`>${canonicalUri}</code>`);
    expect(html).toContain(`data-rag-read-uri="${canonicalUri}"`);
    expect(html).not.toContain("data-rag-copy-uri");
    expect(html).not.toContain("data-rag-open-uri");
  });

  test("retains original addresses for contextual and malformed Vernier links", () => {
    const addresses = [
      "vernier://self/this/-/knowledge/sources/pkg-vernier/huma.md",
      canonicalUri.replace("huma%20guide.md", "%2e%2e/huma.md"),
    ];
    const result: RAGSearchResponse = {
      mode: "hybrid",
      hits: addresses.map((uri) => ({ ...sampleHit, uri })),
    };
    const html = renderToStaticMarkup(<KnowledgeRAGSearchResults result={result} />);

    expect(html).not.toContain('data-slot="vernier-uri-badge"');
    for (const uri of addresses) expect(html).toContain(`data-rag-copy-uri="${uri}"`);
  });

  test("offers the canonical badge for a knowledge address entered in the sheet", async () => {
    const dom = new JSDOM("<div id='root'></div>", { url: "http://localhost" });
    const { window } = dom;
    const copied: string[] = [];
    const restoreGlobals = overrideGlobals({
      window, document: window.document, HTMLElement: window.HTMLElement,
      Element: window.Element, Node: window.Node, getComputedStyle: window.getComputedStyle,
      navigator: { clipboard: { async writeText(text: string) { copied.push(text); } } },
      IS_REACT_ACT_ENVIRONMENT: true,
    });
    const container = window.document.querySelector("#root")!;
    const root = createRoot(container);
    const client = new QueryClient();
    try {
      await act(async () => root.render(
        <QueryClientProvider client={client}>
          <KnowledgeNavigatorSheet docs={[]} specs={[]} isLive={false} openDocIds={[]}
            onOpenDoc={() => {}} onCloseSheet={() => {}} />
        </QueryClientProvider>,
      ));
      const input = container.querySelector<HTMLInputElement>("[data-knowledge-catalog-search]")!;
      await act(async () => {
        input.value = `${canonicalUri}#intro`;
        input.dispatchEvent(new window.Event("input", { bubbles: true }));
      });

      const badge = container.querySelector('[data-slot="vernier-uri-badge"]')!;
      expect(badge.querySelector("a")?.getAttribute("href")).toBe(openUri);
      await act(async () => badge.querySelector("button")!.click());
      expect(copied).toEqual([canonicalUri]);
    } finally {
      await act(async () => root.unmount());
      client.clear();
      restoreGlobals();
      window.close();
    }
  });

  test("strips HTML and Markdown from the 2-line snippet", () => {
    const raw =
      '<!-- note --><div class="callout">## Intro\n\nUse <strong>**Huma**</strong> with [Go](https://go.dev) and `huma.NewRouter`.</div>';
    expect(cleanRAGSnippet(raw)).toBe("Intro Use Huma with Go and huma.NewRouter.");

    const html = renderToStaticMarkup(
      <RAGSearchHitCard
        hit={{ ...sampleHit, snippet: raw }}
        copiedUri={null}
        preview={null}
        loadingUri={null}
        onCopyUri={() => {}}
        onToggleRead={() => {}}
        onOpenDoc={() => {}}
      />,
    );
    expect(html).toContain("line-clamp-2");
    expect(html).toContain("Intro Use Huma with Go and huma.NewRouter.");
    expect(html).not.toContain("callout");
    expect(html).not.toContain("**Huma**");

    const emptySnippetHtml = renderToStaticMarkup(
      <RAGSearchHitCard
        hit={{ ...sampleHit, snippet: "<!-- only comment --><br/>" }}
        copiedUri={null}
        preview={null}
        loadingUri={null}
        onCopyUri={() => {}}
        onToggleRead={() => {}}
      />,
    );
    expect(emptySnippetHtml).not.toContain("line-clamp-2");
  });

  test("renders eyebrow with source_key fallback when section_path is empty", () => {
    const html = renderToStaticMarkup(
      <RAGSearchHitCard
        hit={{ ...sampleHit, section_path: "   " }}
        copiedUri={null}
        preview={null}
        loadingUri={null}
        onCopyUri={() => {}}
        onToggleRead={() => {}}
      />,
    );
    expect(html).toContain(">pkg-vernier<");
    expect(html).not.toContain("pkg-vernier ·");
  });

  test("opens document when clicking the card body without triggering secondary actions", async () => {
    const dom = new JSDOM("<div id='root'></div>", { url: "http://localhost" });
    const { window } = dom;
    const opened: string[] = [];
    const copied: string[] = [];
    const toggled: string[] = [];
    const restoreGlobals = overrideGlobals({
      window,
      document: window.document,
      HTMLElement: window.HTMLElement,
      Element: window.Element,
      Node: window.Node,
      getComputedStyle: window.getComputedStyle,
      IS_REACT_ACT_ENVIRONMENT: true,
    });
    const container = window.document.querySelector("#root")!;
    const root = createRoot(container);
    try {
      await act(async () =>
        root.render(
          <RAGSearchHitCard
            hit={sampleHit}
            copiedUri={null}
            preview={null}
            loadingUri={null}
            onCopyUri={(uri) => copied.push(uri)}
            onToggleRead={(uri) => toggled.push(uri)}
            onOpenDoc={(uri) => opened.push(uri)}
          />,
        ),
      );
      await act(async () => {
        container.querySelector<HTMLButtonElement>("[data-rag-open-uri]")!.click();
      });
      expect(opened).toEqual([sampleHit.uri]);
      expect(copied).toEqual([]);
      expect(toggled).toEqual([]);

      await act(async () => {
        container.querySelector<HTMLButtonElement>("[data-rag-copy-uri]")!.click();
        container.querySelector<HTMLButtonElement>("[data-rag-read-uri]")!.click();
      });
      expect(opened).toEqual([sampleHit.uri]);
      expect(copied).toEqual([sampleHit.uri]);
      expect(toggled).toEqual([sampleHit.uri]);
    } finally {
      await act(async () => root.unmount());
      restoreGlobals();
      window.close();
    }
  });
});
