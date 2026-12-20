import { DeskApiError, deskFetch } from "@/api/mutator";

export type RAGAuthority = 1 | 2 | 3 | 4;
export type RAGTrust = "trusted" | "untrusted";

export interface RAGSource {
  source_key: string;
  title: string;
  root_path: string;
  authority: RAGAuthority;
  trust: RAGTrust;
  include_globs?: string[];
  doc_count: number;
  chunk_count: number;
  embedded_count: number;
  last_indexed_at?: string;
}

export interface RAGEmbedderStatus {
  provider: string;
  model: string;
  available: boolean;
  mode: "hybrid" | "lexical_only";
}

export interface RAGLlamaModelStatus {
  id: string;
  file: string;
  installed: boolean;
  running: boolean;
  size_mb: number;
}

export interface RAGRuntimeStatus {
  llama_binary_found: boolean;
  llama_binary_source?: string;
  models_dir?: string;
  idle_ttl_seconds: number;
  embed_model: RAGLlamaModelStatus;
  rerank_model: RAGLlamaModelStatus;
}

export interface RAGPullModelResponse {
  role: "embed" | "rerank";
  model: RAGLlamaModelStatus & { path?: string };
  embedder?: RAGEmbedderStatus;
  runtime?: RAGRuntimeStatus;
}

export interface RAGSourcesResponse {
  sources: RAGSource[];
  embedder?: RAGEmbedderStatus;
  runtime?: RAGRuntimeStatus;
}

export interface RAGCreateSourcePayload {
  source_key: string;
  title: string;
  root_path: string;
  authority: RAGAuthority;
  trust: RAGTrust;
  include_globs?: string[];
}

export interface RAGReindexResponse {
  indexed_docs: number;
  indexed_chunks: number;
  embedded_chunks: number;
  skipped_unchanged: number;
  mode: string;
}

export interface RAGSearchHit {
  uri: string;
  source_key: string;
  title: string;
  section_path: string;
  authority: RAGAuthority;
  trust: RAGTrust;
  score: number;
  content_sha256: string;
  snippet: string;
}

export interface RAGSearchResponse {
  mode: "hybrid" | "lexical_only";
  hits: RAGSearchHit[];
}

export interface RAGReadResponse {
  uri: string;
  title: string;
  content_sha256: string;
  authority: RAGAuthority;
  trust: RAGTrust;
  tainted?: boolean;
  content?: string;
}

export async function getRAGSources(): Promise<{
  available: boolean;
  sources: RAGSource[];
  embedder: RAGEmbedderStatus | undefined;
  runtime: RAGRuntimeStatus | undefined;
}> {
  try {
    const data = await deskFetch<RAGSourcesResponse>("/api/rag/sources");
    return {
      available: true,
      sources: Array.isArray(data?.sources) ? data.sources : [],
      embedder: data?.embedder,
      runtime: data?.runtime,
    };
  } catch (err) {
    if (err instanceof DeskApiError && err.status === 404) {
      return {
        available: false,
        sources: [],
        embedder: undefined,
        runtime: undefined,
      };
    }
    throw err;
  }
}

export async function postRAGModelPull(
  role: "embed" | "rerank" = "embed",
): Promise<RAGPullModelResponse> {
  return deskFetch<RAGPullModelResponse>("/api/rag/models/pull", {
    method: "POST",
    body: JSON.stringify({ role }),
  });
}

export async function postRAGSource(
  payload: RAGCreateSourcePayload,
): Promise<RAGSource> {
  const body: RAGCreateSourcePayload = {
    source_key: payload.source_key.trim(),
    title: payload.title.trim(),
    root_path: payload.root_path.trim(),
    authority: payload.authority,
    trust: payload.trust,
    ...(payload.include_globs?.length ? { include_globs: payload.include_globs } : {}),
  };
  const data = await deskFetch<{ source: RAGSource }>("/api/rag/sources", {
    method: "POST",
    body: JSON.stringify(body),
  });
  return data.source;
}

export async function deleteRAGSourceByKey(sourceKey: string): Promise<boolean> {
  const data = await deskFetch<{ deleted: boolean }>(
    `/api/rag/sources/${encodeURIComponent(sourceKey)}`,
    { method: "DELETE" },
  );
  return Boolean(data?.deleted);
}

export async function postRAGReindex(
  sourceKey?: string,
): Promise<RAGReindexResponse> {
  return deskFetch<RAGReindexResponse>("/api/rag/reindex", {
    method: "POST",
    body: JSON.stringify(sourceKey ? { source_key: sourceKey } : {}),
  });
}

export async function getRAGSearch(params: {
  q: string;
  source?: string;
  authority?: RAGAuthority;
  limit?: number;
}): Promise<RAGSearchResponse> {
  const qs = new URLSearchParams({
    q: params.q.trim(),
    limit: String(params.limit ?? 8),
  });
  if (params.source?.trim()) qs.set("source", params.source.trim());
  if (params.authority) qs.set("authority", String(params.authority));
  const data = await deskFetch<RAGSearchResponse>(`/api/rag/search?${qs.toString()}`);
  return {
    mode: data?.mode === "hybrid" ? "hybrid" : "lexical_only",
    hits: Array.isArray(data?.hits) ? data.hits : [],
  };
}

export async function getRAGRead(
  uri: string,
  maxBytes = 12000,
): Promise<RAGReadResponse> {
  return deskFetch<RAGReadResponse>(
    `/api/rag/read?${new URLSearchParams({ uri, max_bytes: String(maxBytes) })}`,
  );
}
