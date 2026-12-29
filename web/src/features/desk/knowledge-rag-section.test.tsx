import { afterEach, beforeEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { JSDOM } from "jsdom";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { PluginInfo } from "@/api/desk/plugins";
import {
  copyRAGUri, createRAGSource, deleteRAGSource, describeEmbedderStatus, describeRAGRuntime,
  fetchEnabledSourcePlugins, fetchRAGSources, filterEnabledSourcePlugins, formatRAGScore,
  ingestRAGPlugin, KnowledgeRAGSection, pullRAGModel, readRAGDocument, reindexRAGSources,
  searchRAGKnowledge, type RAGEmbedderStatus, type RAGReadResponse, type RAGRuntimeStatus,
  type RAGSearchHit, type RAGSource,
} from "@/features/desk/knowledge-rag-section";
import { KnowledgeNavigatorSheet } from "@/features/desk/knowledge-sheet";
import { DocSheet } from "@/features/desk/sheets/doc-sheet";
import { findKnowledgeDoc } from "@/features/desk/sliding/desk-sheets";
import { getLocale, setLocale, t } from "@/lib/i18n";
import { overrideGlobals } from "../../../test/with-window";

const ORIGINAL_FETCH = globalThis.fetch;
const ORIGINAL_CLIPBOARD = globalThis.navigator?.clipboard;
let savedLocale = getLocale();

beforeEach(() => {
  savedLocale = getLocale();
  setLocale("ru", { persist: false, notifyBridge: false });
});

afterEach(() => {
  setLocale(savedLocale, { persist: false, notifyBridge: false });
  globalThis.fetch = ORIGINAL_FETCH;
  if (typeof navigator !== "undefined") {
    Object.defineProperty(navigator, "clipboard", { value: ORIGINAL_CLIPBOARD, configurable: true, writable: true });
  }
});

interface RecordedCall { url: string; method: string; deskHeader: string | null; body: string | null; }

function mockFetch(handler: (call: RecordedCall) => Response | Promise<Response>): RecordedCall[] {
  const calls: RecordedCall[] = [];
  globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
    const headers = new Headers(init?.headers);
    const call: RecordedCall = {
      url, method: (init?.method ?? "GET").toUpperCase(),
      deskHeader: headers.get("X-VRN-Desk"),
      body: typeof init?.body === "string" ? init.body : null,
    };
    calls.push(call);
    return handler(call);
  }) as typeof fetch;
  return calls;
}

function jsonResponse(payload: unknown, status = 200): Response {
  return new Response(JSON.stringify(payload), { status, headers: { "Content-Type": "application/json" } });
}

const SAMPLE_SOURCES: RAGSource[] = [
  { source_key: "kafka-contract", title: "Kafka Pipeline Specs", root_path: "/workspace/acme-libs/docs", authority: 1, trust: "trusted", doc_count: 14, chunk_count: 120, embedded_count: 120 },
  { source_key: "ord-168", title: "Platform Functional Specs", root_path: "/workspace/specs/ORD-168", authority: 2, trust: "trusted", doc_count: 8, chunk_count: 64, embedded_count: 60 },
  { source_key: "platform-docs", title: "Product Boundary Notes", root_path: "/workspace/platform-docs", authority: 3, trust: "trusted", doc_count: 18, chunk_count: 95, embedded_count: 95 },
  { source_key: "legacy-adr", title: "Historical Archive", root_path: "/workspace/archive", authority: 4, trust: "untrusted", doc_count: 5, chunk_count: 22, embedded_count: 0 },
];

const HYBRID_EMBEDDER: RAGEmbedderStatus = { provider: "ollama", model: "qwen3-embedding", available: true, mode: "hybrid" };
const LEXICAL_EMBEDDER: RAGEmbedderStatus = { provider: "ollama", model: "qwen3-embedding", available: false, mode: "lexical_only" };
const LLAMA_EMBEDDER: RAGEmbedderStatus = { provider: "llama", model: "qwen3-embedding-0.6b", available: true, mode: "hybrid" };

const LLAMA_RUNTIME_INSTALLED: RAGRuntimeStatus = {
  llama_binary_found: true, llama_binary_source: "bundled", models_dir: "/Users/test/.vernier/models", idle_ttl_seconds: 300,
  embed_model: { id: "qwen3-embedding-0.6b", file: "qwen3-embedding-0.6b-q8_0.gguf", installed: true, running: false, size_mb: 640 },
  rerank_model: { id: "bge-reranker-v2-m3", file: "bge-reranker-v2-m3-q8_0.gguf", installed: false, running: false, size_mb: 610 },
};

const LLAMA_RUNTIME_NEEDS_MODEL: RAGRuntimeStatus = {
  ...LLAMA_RUNTIME_INSTALLED, embed_model: { ...LLAMA_RUNTIME_INSTALLED.embed_model, installed: false },
};

const SAMPLE_HIT: RAGSearchHit = {
  uri: "rag://kafka-contract/docs/retry.md#backoff", source_key: "kafka-contract", title: "Retry Policy",
  section_path: "Delivery > Backoff", authority: 1, trust: "trusted", score: 0.91,
  content_sha256: "abcdef0123456789abcdef0123456789",
  snippet: "Transient errors use bounded exponential backoff before DLQ.",
};

const SAMPLE_READ: RAGReadResponse = {
  uri: SAMPLE_HIT.uri, title: SAMPLE_HIT.title, content_sha256: SAMPLE_HIT.content_sha256,
  authority: 1, trust: "trusted", tainted: true, content: "## Backoff\nMax 3 attempts with jitter.",
};

function makePlugin(id: string, displayName: string, enabled: boolean, capabilities: string[]): PluginInfo {
  return {
    id, display_name: displayName, description: "", version: "1.0.0", origin: "official",
    state: enabled ? "running" : "disabled", enabled, capabilities,
    config_schema: { fields: [] }, config: {}, secrets: {},
  };
}

const SAMPLE_PLUGINS: PluginInfo[] = [
  makePlugin("vrn-plugin-confluence", "Confluence Wiki", true, ["source.provide", "tools.provide"]),
  makePlugin("vrn-plugin-github", "GitHub Issues", true, ["tools.provide", "source.provide"]),
  makePlugin("vrn-plugin-mail", "Exchange Mail", false, ["source.provide"]),
  makePlugin("vrn-plugin-jira", "Jira Tracker", true, ["comment.publish", "signal.jira"]),
];

describe("KnowledgeRAGSection rendering", () => {
  it("renders source list, all authority badges, counts, and hybrid embedder status", () => {
    const html = renderToStaticMarkup(
      React.createElement(KnowledgeRAGSection, {
        isLive: true,
        initialState: { available: true, sources: SAMPLE_SOURCES, embedder: HYBRID_EMBEDDER, addFormOpen: true, plugins: SAMPLE_PLUGINS },
      }),
    );

    expect(html).toContain("База знаний / RAG");
    expect(html).toContain("Гибридный · qwen3-embedding");
    expect(html).toContain('data-rag-embedder-mode="hybrid"');
    expect(html).toContain("Переиндексировать");
    expect(html).toContain("+ Источник");
    expect(html).toContain("Добавить источник");
    expect(html).toContain("Норматив");
    expect(html).toContain("Функц.");
    expect(html).toContain("Продукт");
    expect(html).toContain("История");
    expect(html).toContain("14 док.");
    expect(html).toContain("120 чанк.");
    expect(html).toContain("120 вект.");
    expect(html).toContain('data-rag-trust="untrusted"');
    expect(html).toContain("Kafka Pipeline Specs");
    expect(html).toContain("/workspace/acme-libs/docs");
    expect(html).toContain('data-rag-plugin-sync="true"');
    expect(html).toContain("Confluence Wiki (vrn-plugin-confluence)");
    expect(html).toContain("GitHub Issues (vrn-plugin-github)");
    expect(html).not.toContain("Exchange Mail");
    expect(html).not.toContain("Jira Tracker");
  });

  it("renders lexical_only embedder status pill when Ollama is unavailable", () => {
    const pill = describeEmbedderStatus(LEXICAL_EMBEDDER);
    expect(pill.mode).toBe("lexical_only");
    expect(pill.label).toBe("Только лексика · Ollama выкл.");

    const html = renderToStaticMarkup(
      React.createElement(KnowledgeRAGSection, {
        isLive: true, initialState: { available: true, sources: [], embedder: LEXICAL_EMBEDDER, plugins: [] },
      }),
    );
    expect(html).toContain("Только лексика · Ollama выкл.");
    expect(html).toContain('data-rag-embedder-mode="lexical_only"');
    expect(html).not.toContain('data-rag-plugin-sync="true"');
  });

  it("renders ranked search hits, URI copy action, and expanded section preview", () => {
    const html = renderToStaticMarkup(
      React.createElement(KnowledgeRAGSection, {
        isLive: true,
        initialState: {
          available: true, sources: SAMPLE_SOURCES, embedder: HYBRID_EMBEDDER,
          searchQuery: "backoff", searchResult: { mode: "hybrid", hits: [SAMPLE_HIT] }, activePreview: SAMPLE_READ,
        },
      }),
    );

    expect(html).toContain("Поиск по базе знаний");
    expect(html).toContain(`data-rag-hit="${SAMPLE_HIT.uri}"`);
    expect(html).toContain("Retry Policy");
    expect(html).toContain("Delivery &gt; Backoff");
    expect(html).toContain('data-knowledge-source="kafka-contract"');
    expect(html).toContain('data-rag-trust="trusted"');
    expect(html).toContain(formatRAGScore(0.91));
    expect(html).toContain("Transient errors use bounded exponential backoff before DLQ.");
    expect(html).toContain("Копировать URI");
    expect(html).toContain(`data-rag-preview="${SAMPLE_HIT.uri}"`);
    expect(html).toContain("Max 3 attempts with jitter.");
    expect(html).toContain("tainted");
  });

  it("renders quiet unavailable fallback on 404 and mounts cleanly in KnowledgeSheet", () => {
    const unavailableHtml = renderToStaticMarkup(
      React.createElement(KnowledgeRAGSection, { isLive: true, initialState: { available: false } }),
    );
    expect(unavailableHtml).toContain('data-rag-unavailable="true"');
    expect(unavailableHtml).toContain("/api/rag/sources");
    expect(unavailableHtml).not.toContain("Добавить источник");

    const client = new QueryClient();
    const sheetHtml = renderToStaticMarkup(
      React.createElement(
        QueryClientProvider, { client },
        React.createElement(KnowledgeNavigatorSheet, {
          docs: [], isLive: false, initialMode: "rag", openDocIds: [], onOpenDoc: () => {}, onCloseSheet: () => {},
        }),
      ),
    );
    expect(sheetHtml.match(/role="tab"/g)).toHaveLength(3);
    expect(sheetHtml.match(/<input/g)).toHaveLength(1);
    expect(sheetHtml).toContain('data-rag-section="true"');
    expect(sheetHtml).toContain("База знаний / RAG");
    expect(sheetHtml).toContain("RAG");
  });

  it("renders local llama-server runtime line and pull model button only when GGUF is missing", () => {
    const installedInfo = describeRAGRuntime(LLAMA_EMBEDDER, LLAMA_RUNTIME_INSTALLED);
    expect(installedInfo.engine).toBe("llama-server (Metal)");
    expect(installedInfo.canPullEmbed).toBe(false);
    expect(installedInfo.idleLabel).toBe("автовыгрузка 5 мин");

    const installedHtml = renderToStaticMarkup(
      React.createElement(KnowledgeRAGSection, {
        isLive: true,
        initialState: { available: true, sources: SAMPLE_SOURCES.slice(0, 1), embedder: LLAMA_EMBEDDER, runtime: LLAMA_RUNTIME_INSTALLED },
      }),
    );
    expect(installedHtml).toContain('data-rag-runtime="true"');
    expect(installedHtml).toContain("llama-server (Metal)");
    expect(installedHtml).toContain("qwen3-embedding-0.6b · готова");
    expect(installedHtml).toContain("bge-reranker-v2-m3 · нет (610 MB)");
    expect(installedHtml).toContain("автовыгрузка 5 мин");
    expect(installedHtml).not.toContain("Скачать модель");

    const missingModelHtml = renderToStaticMarkup(
      React.createElement(KnowledgeRAGSection, {
        isLive: true,
        initialState: { available: true, sources: [], embedder: LEXICAL_EMBEDDER, runtime: LLAMA_RUNTIME_NEEDS_MODEL },
      }),
    );
    expect(missingModelHtml).toContain("Только лексика · нужна GGUF-модель");
    expect(missingModelHtml).toContain('data-rag-pull-model="embed"');
    expect(missingModelHtml).toContain("Скачать модель");
  });
});

describe("KnowledgeRAGSection API contract", () => {
  it("handles GET /api/rag/sources 200 and graceful 404 fallback", async () => {
    const okCalls = mockFetch(() => jsonResponse({ sources: SAMPLE_SOURCES.slice(0, 1), embedder: HYBRID_EMBEDDER }));
    const loaded = await fetchRAGSources();
    expect(loaded.available).toBe(true);
    expect(loaded.sources).toHaveLength(1);
    expect(loaded.embedder?.model).toBe("qwen3-embedding");
    expect({ url: okCalls[0].url, method: okCalls[0].method, deskHeader: okCalls[0].deskHeader }).toEqual({
      url: "/api/rag/sources", method: "GET", deskHeader: "1",
    });

    mockFetch(() => jsonResponse({ detail: "not found" }, 404));
    const missing = await fetchRAGSources();
    expect(missing).toEqual({ available: false, sources: [], embedder: undefined, runtime: undefined });
  });

  it("sends POST /api/rag/models/pull for embed model download and returns runtime status", async () => {
    const calls = mockFetch(() => jsonResponse({
      role: "embed",
      model: { ...LLAMA_RUNTIME_INSTALLED.embed_model, path: "/Users/test/.vernier/models/qwen3-embedding-0.6b-q8_0.gguf" },
      embedder: LLAMA_EMBEDDER, runtime: LLAMA_RUNTIME_INSTALLED,
    }));

    const res = await pullRAGModel("embed");
    expect(res.role).toBe("embed");
    expect(res.model.installed).toBe(true);
    expect(res.runtime?.llama_binary_found).toBe(true);
    expect({ url: calls[0].url, method: calls[0].method, deskHeader: calls[0].deskHeader }).toEqual({
      url: "/api/rag/models/pull", method: "POST", deskHeader: "1",
    });
    expect(JSON.parse(calls[0].body ?? "{}")).toEqual({ role: "embed" });
  });

  it("sends POST /api/rag/sources payload and DELETE /api/rag/sources/{key}", async () => {
    const calls = mockFetch((call) => call.method === "POST"
      ? jsonResponse({ source: SAMPLE_SOURCES[1] }, 201)
      : jsonResponse({ deleted: true }));

    const created = await createRAGSource({
      source_key: " ord-168 ", title: " Platform Functional Specs ", root_path: " /workspace/specs/ORD-168 ",
      authority: 2, trust: "trusted", include_globs: ["**/*.md"],
    });
    expect(created.source_key).toBe("ord-168");
    expect({ url: calls[0].url, method: calls[0].method, deskHeader: calls[0].deskHeader }).toEqual({
      url: "/api/rag/sources", method: "POST", deskHeader: "1",
    });
    expect(JSON.parse(calls[0].body ?? "{}")).toEqual({
      source_key: "ord-168", title: "Platform Functional Specs", root_path: "/workspace/specs/ORD-168",
      authority: 2, trust: "trusted", include_globs: ["**/*.md"],
    });

    const deleted = await deleteRAGSource("ord/168");
    expect(deleted).toBe(true);
    expect({ url: calls[1].url, method: calls[1].method, deskHeader: calls[1].deskHeader }).toEqual({
      url: "/api/rag/sources/ord%2F168", method: "DELETE", deskHeader: "1",
    });
  });

  it("sends POST /api/rag/reindex for full and per-source runs", async () => {
    const calls = mockFetch(() => jsonResponse({
      indexed_docs: 4, indexed_chunks: 32, embedded_chunks: 32, skipped_unchanged: 1, mode: "hybrid",
    }));

    const allRes = await reindexRAGSources();
    expect(allRes.indexed_docs).toBe(4);
    expect({ url: calls[0].url, method: calls[0].method, deskHeader: calls[0].deskHeader }).toEqual({
      url: "/api/rag/reindex", method: "POST", deskHeader: "1",
    });
    expect(JSON.parse(calls[0].body ?? "{}")).toEqual({});

    await reindexRAGSources("platform-docs");
    expect(JSON.parse(calls[1].body ?? "{}")).toEqual({ source_key: "platform-docs" });
  });

  it("filters enabled source.provide plugins and sends POST /api/rag/ingest/plugin", async () => {
    expect(filterEnabledSourcePlugins(SAMPLE_PLUGINS).map((p) => p.id)).toEqual(["vrn-plugin-confluence", "vrn-plugin-github"]);

    const calls = mockFetch((call) => {
      if (call.url === "/api/plugins") return jsonResponse({ plugins: SAMPLE_PLUGINS });
      return jsonResponse({
        plugin_id: "vrn-plugin-confluence", indexed_docs: 6, indexed_chunks: 40, embedded_chunks: 40, skipped_unchanged: 2, mode: "hybrid",
        source: {
          source_key: "plugin-vrn-plugin-confluence", title: "Confluence Wiki",
          root_path: "/var/desk/rag-plugins/vrn-plugin-confluence", authority: 3, trust: "untrusted",
          doc_count: 6, chunk_count: 40, embedded_count: 40,
        },
      });
    });

    const enabled = await fetchEnabledSourcePlugins();
    expect(enabled.map((p) => p.id)).toEqual(["vrn-plugin-confluence", "vrn-plugin-github"]);
    expect({ url: calls[0].url, method: calls[0].method, deskHeader: calls[0].deskHeader }).toEqual({
      url: "/api/plugins", method: "GET", deskHeader: "1",
    });

    const synced = await ingestRAGPlugin({ plugin_id: " vrn-plugin-confluence ", prefix: " SPACE/ ", max_items: 50 });
    expect(synced.indexed_docs).toBe(6);
    expect(synced.source?.trust).toBe("untrusted");
    expect({ url: calls[1].url, method: calls[1].method, deskHeader: calls[1].deskHeader }).toEqual({
      url: "/api/rag/ingest/plugin", method: "POST", deskHeader: "1",
    });
    expect(JSON.parse(calls[1].body ?? "{}")).toEqual({
      plugin_id: "vrn-plugin-confluence", prefix: "SPACE/", max_items: 50,
    });

    mockFetch(() => jsonResponse({ detail: "forbidden" }, 403));
    expect(await fetchEnabledSourcePlugins()).toEqual([]);
  });

  it("queries GET /api/rag/search, reads GET /api/rag/read, and copies URI", async () => {
    const calls = mockFetch((call) => call.url.startsWith("/api/rag/search")
      ? jsonResponse({ mode: "hybrid", hits: [SAMPLE_HIT] })
      : jsonResponse(SAMPLE_READ));

    const search = await searchRAGKnowledge({ q: "exponential backoff", source: "kafka-contract", authority: 1, limit: 8 });
    expect(search.mode).toBe("hybrid");
    expect(search.hits).toHaveLength(1);
    expect(calls[0].method).toBe("GET");
    expect(calls[0].deskHeader).toBe("1");
    expect(calls[0].url).toContain("/api/rag/search?");
    expect(calls[0].url).toContain("q=exponential+backoff");
    expect(calls[0].url).toContain("source=kafka-contract");
    expect(calls[0].url).toContain("authority=1");
    expect(calls[0].url).toContain("limit=8");

    const doc = await readRAGDocument(SAMPLE_HIT.uri);
    expect(doc.content).toContain("Max 3 attempts");
    expect(calls[1].url).toContain("/api/rag/read?");
    expect(calls[1].url).toContain("max_bytes=12000");
    expect(calls[1].deskHeader).toBe("1");

    let copied = "";
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText: async (text: string) => { copied = text; } },
      configurable: true, writable: true,
    });
    expect(await copyRAGUri(SAMPLE_HIT.uri)).toBe(true);
    expect(copied).toBe(SAMPLE_HIT.uri);
  });
});

describe("Knowledge Navigator integration", () => {
  it("searches all sources and ingests from the sheet header and source controls", async () => {
    const { window } = new JSDOM("<!doctype html><div id='root'></div>");
    const restore = overrideGlobals({
      window, document: window.document, HTMLElement: window.HTMLElement,
      Element: window.Element, Node: window.Node, getComputedStyle: window.getComputedStyle,
      IS_REACT_ACT_ENVIRONMENT: true,
    });
    const container = window.document.querySelector("#root")!;
    const root = createRoot(container);
    const client = new QueryClient();
    const path = "docs/Delivery #1.md";
    const uri = `rag://kafka-contract/${path}`;
    const docs = [{ id: "c4", category: "c4" as const, title: "Delivery map", code: "rag", status: "", updated: "", summary: "",
      c4Nodes: [{ id: "backoff", label: "Backoff worker", tech: "Go", layer: "core" as const }] }];
    let docQuery = "";
    const calls = mockFetch(({ url }) => {
      if (url === "/api/plugins") return jsonResponse({ plugins: SAMPLE_PLUGINS });
      if (url === "/api/rag/ingest/plugin") {
        return jsonResponse({ plugin_id: "vrn-plugin-github", indexed_docs: 3, source: SAMPLE_SOURCES[3] });
      }
      if (url.startsWith("/api/rag/sources?documents_for=kafka-contract")) {
        const offset = Number(new URLSearchParams(url.split("?")[1]).get("offset"));
        const document = offset ? { uri, title: "Delivery policy", rel_path: path }
          : { uri: "rag://kafka-contract/docs/intro.md", title: "Intro", rel_path: "docs/intro.md" };
        return jsonResponse({ source_key: "kafka-contract", documents: [document], limit: 1, total: 2, offset });
      }
      if (url.startsWith("/api/rag/read?")) return jsonResponse({ ...SAMPLE_READ, uri, title: "Delivery policy" });
      if (url === "/api/zones") return jsonResponse({ records: [{ id: 1, title: "Backoff draft", zone: "derived", body: "Notes" }] });
      if (url.startsWith("/api/rag/search?")) return jsonResponse({ mode: "hybrid", hits: [{ ...SAMPLE_HIT, trust: "untrusted" }] });
      return jsonResponse({ sources: SAMPLE_SOURCES.slice(0, 1) });
    });
    const inputValue = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, "value")?.set;
    const type = (input: HTMLInputElement, value: string) => {
      inputValue?.call(input, value);
      input.dispatchEvent(new window.Event("input", { bubbles: true }));
    };
    const transfer = { types: ["Files"], files: [new File(["# Notes"], "notes.md")] };
    const drag = (name: string) => Object.assign(new window.Event(name, { bubbles: true, cancelable: true }), { dataTransfer: transfer });
    try {
      await React.act(async () => {
        root.render(
          <QueryClientProvider client={client}>
            <KnowledgeNavigatorSheet isLive initialMode="zones" specs={[]} openDocIds={[]}
              onOpenDoc={(query) => { docQuery = query; }} onCloseSheet={() => {}} docs={docs}
            />
          </QueryClientProvider>,
        );
      });
      const header = container.querySelector("header")!;
      await React.act(async () => { header.dispatchEvent(drag("dragenter")); });
      expect(container.querySelector("[data-knowledge-drop-highlight]")).not.toBeNull();
      await React.act(async () => { header.dispatchEvent(drag("drop")); });
      expect(container.querySelector("[data-knowledge-drop-highlight]")).toBeNull();
      expect(calls.find(({ url }) => url === "/api/rag/ingest/folder")?.body).toBe(
        JSON.stringify({ files: [{ path: "notes.md", content_base64: btoa("# Notes") }] }),
      );
      await React.act(async () => type(container.querySelector("input")!, "backoff"));
      for (let attempt = 0; attempt < 30 && !container.querySelector("[data-rag-hit]"); attempt += 1) {
        await React.act(async () => { await new Promise((resolve) => setTimeout(resolve, 25)); });
      }
      const results = container.querySelector("[data-knowledge-search-results]")!;
      expect(results.textContent).toContain("Delivery map");
      expect(results.textContent).toContain("Backoff draft");
      expect(results.textContent).toContain("Retry Policy");
      expect(results.querySelector('[data-knowledge-source="C4"]')).not.toBeNull();
      expect(results.querySelector('[data-knowledge-trust="trusted"]')).not.toBeNull();
      expect(results.querySelector('[data-knowledge-trust="untrusted"]')).not.toBeNull();
      expect(results.querySelector('[data-rag-trust="untrusted"]')).not.toBeNull();
      expect(calls.some(({ url }) => url.startsWith("/api/rag/search?q=backoff"))).toBe(true);
      await React.act(async () => { container.querySelector<HTMLButtonElement>("[data-knowledge-index-toggle]")!.click(); });
      expect(container.querySelector("[data-knowledge-search-results]")).toBeNull();
      const pluginForm = container.querySelector<HTMLFormElement>("[data-rag-plugin-sync]")!;
      const pluginSelect = pluginForm.querySelector<HTMLSelectElement>("[data-rag-plugin-select]")!;
      expect(Array.from(pluginSelect.options).map((o) => o.value)).toEqual(["vrn-plugin-confluence", "vrn-plugin-github"]);
      await React.act(async () => {
        pluginSelect.value = "vrn-plugin-github";
        pluginSelect.dispatchEvent(new window.Event("change", { bubbles: true }));
        type(pluginForm.querySelector<HTMLInputElement>("[data-rag-plugin-prefix]")!, "issues/");
        type(pluginForm.querySelector<HTMLInputElement>("[data-rag-plugin-max-items]")!, "25");
      });
      const sourcesLoadsBefore = calls.filter(({ url }) => url === "/api/rag/sources").length;
      await React.act(async () => { pluginForm.requestSubmit(); });
      expect(calls.filter(({ url }) => url === "/api/rag/sources").length).toBeGreaterThan(sourcesLoadsBefore);
      const disclosure = container.querySelector<HTMLButtonElement>("[data-rag-source] [aria-expanded]")!;
      expect(calls.some(({ url }) => url.includes("documents_for="))).toBe(false);
      await React.act(async () => disclosure.click());
      expect(disclosure.getAttribute("aria-expanded")).toBe("true");
      await React.act(async () => container.querySelector<HTMLButtonElement>(`[aria-label="${t("onboarding.nextStep")}"]`)!.click());
      expect(calls.some(({ url }) => url === "/api/rag/sources?documents_for=kafka-contract&offset=1")).toBe(true);
      await React.act(async () => container.querySelector<HTMLButtonElement>("[data-rag-source] li button")!.click());
      expect(findKnowledgeDoc(docs, docQuery)).toBeUndefined();
      await React.act(async () => disclosure.click());
      expect(container.querySelector("[data-rag-source] li button")).toBeNull();
      const form = container.querySelector<HTMLFormElement>("[data-knowledge-docs-form]")!;
      expect(container.querySelectorAll("[data-knowledge-catalog-search]")).toHaveLength(1);
      expect(container.querySelector(`input[aria-label="${t("rag.searchHeading")}"]`)).toBeNull();
      await React.act(async () => type(form.querySelector("input")!, "https://docs.example.com/guide"));
      await React.act(async () => { form.requestSubmit(); });
      await React.act(async () => { form.querySelector<HTMLButtonElement>("button[type=button]")!.click(); });
      for (const label of ["analytics/", "docs/", "openspec/specs/"]) {
        const button = Array.from(container.querySelectorAll("button")).find((item) => item.textContent === label)!;
        await React.act(async () => { button.click(); });
      }
      const packages = Array.from(container.querySelectorAll("button")).find((item) => item.querySelector(".lucide-package"))!;
      await React.act(async () => { packages.click(); });

      expect(calls.filter(({ method }) => method === "POST").slice(1).map(({ url, body }) => [url, JSON.parse(body!)]))
        .toEqual([
          ["/api/rag/ingest/plugin", { plugin_id: "vrn-plugin-github", prefix: "issues/", max_items: 25 }],
          ["/api/rag/ingest/docs", { url: "https://docs.example.com/guide", trust: "untrusted" }],
          ["/api/rag/sync/docs", {}],
          ["/api/rag/ingest/folder", { root_path: "analytics/" }],
          ["/api/rag/ingest/folder", { root_path: "docs/" }],
          ["/api/rag/ingest/folder", { root_path: "openspec/specs/" }],
          ["/api/rag/ingest/packages", {}],
        ]);
      await React.act(async () => root.render(<DocSheet doc={undefined} missingDocQuery={docQuery} isLive onCloseSheet={() => {}} />));
      expect(calls.some(({ url }) => new URL(url, "http://desk.test").searchParams.get("uri") === uri)).toBe(true);
      expect(container.textContent).toContain("Max 3 attempts with jitter.");
    } finally {
      await React.act(async () => root.unmount());
      client.clear();
      restore();
      window.close();
    }
  });
});
