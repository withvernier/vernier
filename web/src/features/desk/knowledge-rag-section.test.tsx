import { afterEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  copyRAGUri,
  createRAGSource,
  deleteRAGSource,
  describeEmbedderStatus,
  describeRAGRuntime,
  fetchRAGSources,
  formatRAGScore,
  KnowledgeRAGSection,
  pullRAGModel,
  readRAGDocument,
  reindexRAGSources,
  searchRAGKnowledge,
  type RAGEmbedderStatus,
  type RAGReadResponse,
  type RAGRuntimeStatus,
  type RAGSearchHit,
  type RAGSource,
} from "@/features/desk/knowledge-rag-section";
import { KnowledgeNavigatorSheet } from "@/features/desk/knowledge-sheet";

const ORIGINAL_FETCH = globalThis.fetch;
const ORIGINAL_CLIPBOARD = globalThis.navigator?.clipboard;

afterEach(() => {
  globalThis.fetch = ORIGINAL_FETCH;
  if (typeof navigator !== "undefined") {
    Object.defineProperty(navigator, "clipboard", {
      value: ORIGINAL_CLIPBOARD,
      configurable: true,
      writable: true,
    });
  }
});

interface RecordedCall {
  url: string;
  method: string;
  deskHeader: string | null;
  body: string | null;
}

function mockFetch(
  handler: (call: RecordedCall) => Response | Promise<Response>,
): RecordedCall[] {
  const calls: RecordedCall[] = [];
  globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
    const headers = new Headers(init?.headers);
    const call: RecordedCall = {
      url,
      method: (init?.method ?? "GET").toUpperCase(),
      deskHeader: headers.get("X-VRN-Desk"),
      body: typeof init?.body === "string" ? init.body : null,
    };
    calls.push(call);
    return handler(call);
  }) as typeof fetch;
  return calls;
}

function jsonResponse(payload: unknown, status = 200): Response {
  return new Response(JSON.stringify(payload), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const SAMPLE_SOURCES: RAGSource[] = [
  {
    source_key: "kafka-contract",
    title: "Kafka Pipeline Specs",
    root_path: "/workspace/acme-libs/docs",
    authority: 1,
    trust: "trusted",
    doc_count: 14,
    chunk_count: 120,
    embedded_count: 120,
  },
  {
    source_key: "ord-168",
    title: "Platform Functional Specs",
    root_path: "/workspace/specs/ORD-168",
    authority: 2,
    trust: "trusted",
    doc_count: 8,
    chunk_count: 64,
    embedded_count: 60,
  },
  {
    source_key: "platform-docs",
    title: "Product Boundary Notes",
    root_path: "/workspace/platform-docs",
    authority: 3,
    trust: "trusted",
    doc_count: 18,
    chunk_count: 95,
    embedded_count: 95,
  },
  {
    source_key: "legacy-adr",
    title: "Historical Archive",
    root_path: "/workspace/archive",
    authority: 4,
    trust: "untrusted",
    doc_count: 5,
    chunk_count: 22,
    embedded_count: 0,
  },
];

const HYBRID_EMBEDDER: RAGEmbedderStatus = {
  provider: "ollama",
  model: "qwen3-embedding",
  available: true,
  mode: "hybrid",
};

const LEXICAL_EMBEDDER: RAGEmbedderStatus = {
  provider: "ollama",
  model: "qwen3-embedding",
  available: false,
  mode: "lexical_only",
};

const LLAMA_EMBEDDER: RAGEmbedderStatus = {
  provider: "llama",
  model: "qwen3-embedding-0.6b",
  available: true,
  mode: "hybrid",
};

const LLAMA_RUNTIME_INSTALLED: RAGRuntimeStatus = {
  llama_binary_found: true,
  llama_binary_source: "bundled",
  models_dir: "/Users/test/.vernier/models",
  idle_ttl_seconds: 300,
  embed_model: { id: "qwen3-embedding-0.6b", file: "qwen3-embedding-0.6b-q8_0.gguf", installed: true, running: false, size_mb: 640 },
  rerank_model: { id: "bge-reranker-v2-m3", file: "bge-reranker-v2-m3-q8_0.gguf", installed: false, running: false, size_mb: 610 },
};

const LLAMA_RUNTIME_NEEDS_MODEL: RAGRuntimeStatus = {
  ...LLAMA_RUNTIME_INSTALLED,
  embed_model: { ...LLAMA_RUNTIME_INSTALLED.embed_model, installed: false },
};

const SAMPLE_HIT: RAGSearchHit = {
  uri: "rag://kafka-contract/docs/retry.md#backoff",
  source_key: "kafka-contract",
  title: "Retry Policy",
  section_path: "Delivery > Backoff",
  authority: 1,
  trust: "trusted",
  score: 0.91,
  content_sha256: "abcdef0123456789abcdef0123456789",
  snippet: "Transient errors use bounded exponential backoff before DLQ.",
};

const SAMPLE_READ: RAGReadResponse = {
  uri: SAMPLE_HIT.uri,
  title: SAMPLE_HIT.title,
  content_sha256: SAMPLE_HIT.content_sha256,
  authority: 1,
  trust: "trusted",
  tainted: true,
  content: "## Backoff\nMax 3 attempts with jitter.",
};

describe("KnowledgeRAGSection rendering", () => {
  it("renders source list, all authority badges, counts, and hybrid embedder status", () => {
    const html = renderToStaticMarkup(
      React.createElement(KnowledgeRAGSection, {
        isLive: true,
        initialState: {
          available: true,
          sources: SAMPLE_SOURCES,
          embedder: HYBRID_EMBEDDER,
          addFormOpen: true,
        },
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
  });

  it("renders lexical_only embedder status pill when Ollama is unavailable", () => {
    const pill = describeEmbedderStatus(LEXICAL_EMBEDDER);
    expect(pill.mode).toBe("lexical_only");
    expect(pill.label).toBe("Только лексика · Ollama выкл.");

    const html = renderToStaticMarkup(
      React.createElement(KnowledgeRAGSection, {
        isLive: true,
        initialState: {
          available: true,
          sources: [],
          embedder: LEXICAL_EMBEDDER,
        },
      }),
    );
    expect(html).toContain("Только лексика · Ollama выкл.");
    expect(html).toContain('data-rag-embedder-mode="lexical_only"');
  });

  it("renders ranked search hits, URI copy action, and expanded section preview", () => {
    const html = renderToStaticMarkup(
      React.createElement(KnowledgeRAGSection, {
        isLive: true,
        initialState: {
          available: true,
          sources: SAMPLE_SOURCES,
          embedder: HYBRID_EMBEDDER,
          searchQuery: "backoff",
          searchResult: { mode: "hybrid", hits: [SAMPLE_HIT] },
          activePreview: SAMPLE_READ,
        },
      }),
    );

    expect(html).toContain("Поиск по базе знаний");
    expect(html).toContain(`data-rag-hit="${SAMPLE_HIT.uri}"`);
    expect(html).toContain("Retry Policy");
    expect(html).toContain("Delivery &gt; Backoff");
    expect(html).toContain(formatRAGScore(0.91));
    expect(html).toContain("Transient errors use bounded exponential backoff before DLQ.");
    expect(html).toContain("Копировать URI");
    expect(html).toContain(`data-rag-preview="${SAMPLE_HIT.uri}"`);
    expect(html).toContain("Max 3 attempts with jitter.");
    expect(html).toContain("tainted");
  });

  it("renders quiet unavailable fallback on 404 and mounts cleanly in KnowledgeSheet", () => {
    const unavailableHtml = renderToStaticMarkup(
      React.createElement(KnowledgeRAGSection, {
        isLive: true,
        initialState: { available: false },
      }),
    );
    expect(unavailableHtml).toContain('data-rag-unavailable="true"');
    expect(unavailableHtml).toContain("/api/rag/sources");
    expect(unavailableHtml).not.toContain("Добавить источник");

    const client = new QueryClient();
    const sheetHtml = renderToStaticMarkup(
      React.createElement(
        QueryClientProvider,
        { client },
        React.createElement(KnowledgeNavigatorSheet, {
          docs: [],
          isLive: false,
          initialMode: "rag",
          openDocIds: [],
          onOpenDoc: () => {},
          onCloseSheet: () => {},
        }),
      ),
    );
    expect(sheetHtml).toContain('data-rag-section="true"');
    expect(sheetHtml).toContain("База знаний / RAG");
    expect(sheetHtml).toContain("RAG");
  });

  it("renders local llama-server runtime line and pull model button only when GGUF is missing", () => {
    const installedInfo = describeRAGRuntime(LLAMA_EMBEDDER, LLAMA_RUNTIME_INSTALLED);
    expect(installedInfo.engine).toBe("llama-server (Metal)");
    expect(installedInfo.canPullEmbed).toBe(false);
    expect(installedInfo.idleLabel).toBe("авто-выгрузка 5 мин");

    const installedHtml = renderToStaticMarkup(
      React.createElement(KnowledgeRAGSection, {
        isLive: true,
        initialState: {
          available: true,
          sources: SAMPLE_SOURCES.slice(0, 1),
          embedder: LLAMA_EMBEDDER,
          runtime: LLAMA_RUNTIME_INSTALLED,
        },
      }),
    );
    expect(installedHtml).toContain('data-rag-runtime="true"');
    expect(installedHtml).toContain("llama-server (Metal)");
    expect(installedHtml).toContain("qwen3-embedding-0.6b · готова");
    expect(installedHtml).toContain("bge-reranker-v2-m3 · нет (610 MB)");
    expect(installedHtml).toContain("авто-выгрузка 5 мин");
    expect(installedHtml).not.toContain("Скачать модель");

    const missingModelHtml = renderToStaticMarkup(
      React.createElement(KnowledgeRAGSection, {
        isLive: true,
        initialState: {
          available: true,
          sources: [],
          embedder: LEXICAL_EMBEDDER,
          runtime: LLAMA_RUNTIME_NEEDS_MODEL,
        },
      }),
    );
    expect(missingModelHtml).toContain("Только лексика · нужна GGUF-модель");
    expect(missingModelHtml).toContain('data-rag-pull-model="embed"');
    expect(missingModelHtml).toContain("Скачать модель");
  });
});

describe("KnowledgeRAGSection API contract", () => {
  it("handles GET /api/rag/sources 200 and graceful 404 fallback", async () => {
    const okCalls = mockFetch(() =>
      jsonResponse({ sources: SAMPLE_SOURCES.slice(0, 1), embedder: HYBRID_EMBEDDER }),
    );
    const loaded = await fetchRAGSources();
    expect(loaded.available).toBe(true);
    expect(loaded.sources).toHaveLength(1);
    expect(loaded.embedder?.model).toBe("qwen3-embedding");
    expect({ url: okCalls[0].url, method: okCalls[0].method, deskHeader: okCalls[0].deskHeader }).toEqual({
      url: "/api/rag/sources",
      method: "GET",
      deskHeader: "1",
    });

    mockFetch(() => jsonResponse({ detail: "not found" }, 404));
    const missing = await fetchRAGSources();
    expect(missing).toEqual({ available: false, sources: [], embedder: undefined, runtime: undefined });
  });

  it("sends POST /api/rag/models/pull for embed model download and returns runtime status", async () => {
    const calls = mockFetch(() =>
      jsonResponse({
        role: "embed",
        model: { ...LLAMA_RUNTIME_INSTALLED.embed_model, path: "/Users/test/.vernier/models/qwen3-embedding-0.6b-q8_0.gguf" },
        embedder: LLAMA_EMBEDDER,
        runtime: LLAMA_RUNTIME_INSTALLED,
      }),
    );

    const res = await pullRAGModel("embed");
    expect(res.role).toBe("embed");
    expect(res.model.installed).toBe(true);
    expect(res.runtime?.llama_binary_found).toBe(true);
    expect({ url: calls[0].url, method: calls[0].method, deskHeader: calls[0].deskHeader }).toEqual({
      url: "/api/rag/models/pull",
      method: "POST",
      deskHeader: "1",
    });
    expect(JSON.parse(calls[0].body ?? "{}")).toEqual({ role: "embed" });
  });

  it("sends POST /api/rag/sources payload and DELETE /api/rag/sources/{key}", async () => {
    const calls = mockFetch((call) => {
      if (call.method === "POST") {
        return jsonResponse({ source: SAMPLE_SOURCES[1] }, 201);
      }
      return jsonResponse({ deleted: true });
    });

    const created = await createRAGSource({
      source_key: " ord-168 ",
      title: " Platform Functional Specs ",
      root_path: " /workspace/specs/ORD-168 ",
      authority: 2,
      trust: "trusted",
      include_globs: ["**/*.md"],
    });
    expect(created.source_key).toBe("ord-168");
    expect({ url: calls[0].url, method: calls[0].method, deskHeader: calls[0].deskHeader }).toEqual({
      url: "/api/rag/sources",
      method: "POST",
      deskHeader: "1",
    });
    expect(JSON.parse(calls[0].body ?? "{}")).toEqual({
      source_key: "ord-168",
      title: "Platform Functional Specs",
      root_path: "/workspace/specs/ORD-168",
      authority: 2,
      trust: "trusted",
      include_globs: ["**/*.md"],
    });

    const deleted = await deleteRAGSource("ord/168");
    expect(deleted).toBe(true);
    expect({ url: calls[1].url, method: calls[1].method, deskHeader: calls[1].deskHeader }).toEqual({
      url: "/api/rag/sources/ord%2F168",
      method: "DELETE",
      deskHeader: "1",
    });
  });

  it("sends POST /api/rag/reindex for full and per-source runs", async () => {
    const calls = mockFetch(() =>
      jsonResponse({
        indexed_docs: 4,
        indexed_chunks: 32,
        embedded_chunks: 32,
        skipped_unchanged: 1,
        mode: "hybrid",
      }),
    );

    const allRes = await reindexRAGSources();
    expect(allRes.indexed_docs).toBe(4);
    expect({ url: calls[0].url, method: calls[0].method, deskHeader: calls[0].deskHeader }).toEqual({
      url: "/api/rag/reindex",
      method: "POST",
      deskHeader: "1",
    });
    expect(JSON.parse(calls[0].body ?? "{}")).toEqual({});

    await reindexRAGSources("platform-docs");
    expect(JSON.parse(calls[1].body ?? "{}")).toEqual({ source_key: "platform-docs" });
  });

  it("queries GET /api/rag/search, reads GET /api/rag/read, and copies URI", async () => {
    const calls = mockFetch((call) => {
      if (call.url.startsWith("/api/rag/search")) {
        return jsonResponse({ mode: "hybrid", hits: [SAMPLE_HIT] });
      }
      return jsonResponse(SAMPLE_READ);
    });

    const search = await searchRAGKnowledge({
      q: "exponential backoff",
      source: "kafka-contract",
      authority: 1,
      limit: 8,
    });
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
      value: {
        writeText: async (text: string) => {
          copied = text;
        },
      },
      configurable: true,
      writable: true,
    });
    expect(await copyRAGUri(SAMPLE_HIT.uri)).toBe(true);
    expect(copied).toBe(SAMPLE_HIT.uri);
  });
});
