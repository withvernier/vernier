import { deskFetch, getDeskApiError } from "./http-helpers";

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

export interface RAGSourceDocument {
  uri: string;
  rel_path: string;
  title: string;
  chunk_count: number;
  embedded_count: number;
  byte_size: number;
  indexed_at: string;
  trust: RAGTrust;
  authority: RAGAuthority;
}

export interface RAGSourceDocumentsResponse {
  source_key: string;
  documents: RAGSourceDocument[];
  total: number;
  limit: number;
  offset: number;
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

type RAGIngestSourceOptions = Partial<Omit<RAGCreateSourcePayload, "root_path">>;

export interface RAGIngestDocsPayload extends RAGIngestSourceOptions {
  url: string;
  max_pages?: number;
}

export interface RAGSyncDocsPayload {
  source_key?: string;
}

export interface RAGIngestPackagesPayload extends RAGIngestSourceOptions {
  root_path?: string;
}

export interface RAGFolderFile {
  path: string;
  content_base64: string;
}

export interface RAGFolderPath {
  root_path: string;
  files?: never;
}

export interface RAGFolderUpload {
  files: RAGFolderFile[];
  root_path?: never;
}

export type RAGIngestFolderPayload = RAGIngestSourceOptions &
  (RAGFolderPath | RAGFolderUpload);

export interface RAGIngestResponse extends Partial<RAGReindexResponse> {
  source?: RAGSource;
  sources?: RAGSource[];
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
    if (getDeskApiError(err)?.status === 404) {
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
    json: { role },
  });
}

export function getRAGSourceDocuments(
  sourceKey: string,
  offset: number,
  signal?: AbortSignal,
): Promise<RAGSourceDocumentsResponse> {
  return deskFetch<RAGSourceDocumentsResponse>("/api/rag/sources", {
    query: { documents_for: sourceKey, offset },
    signal,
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
    json: body,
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
    json: sourceKey ? { source_key: sourceKey } : {},
  });
}

export function postRAGIngestDocs(
  payload: RAGIngestDocsPayload,
): Promise<RAGIngestResponse> {
  return deskFetch<RAGIngestResponse>("/api/rag/ingest/docs", {
    method: "POST",
    json: payload,
  });
}

export function postRAGSyncDocs(
  payload: RAGSyncDocsPayload = {},
): Promise<RAGIngestResponse> {
  return deskFetch<RAGIngestResponse>("/api/rag/sync/docs", {
    method: "POST",
    json: payload,
  });
}

export function postRAGIngestPackages(
  payload: RAGIngestPackagesPayload = {},
): Promise<RAGIngestResponse> {
  return deskFetch<RAGIngestResponse>("/api/rag/ingest/packages", {
    method: "POST",
    json: payload,
  });
}

export function postRAGIngestFolder(
  payload: RAGIngestFolderPayload,
): Promise<RAGIngestResponse> {
  return deskFetch<RAGIngestResponse>("/api/rag/ingest/folder", {
    method: "POST",
    json: payload,
  });
}

export async function getRAGSearch(params: {
  q: string;
  source?: string;
  authority?: RAGAuthority;
  limit?: number;
}): Promise<RAGSearchResponse> {
  const data = await deskFetch<RAGSearchResponse>("/api/rag/search", {
    query: {
      q: params.q.trim(),
      limit: params.limit ?? 8,
      source: params.source?.trim() || undefined,
      authority: params.authority || undefined,
    },
  });
  return {
    mode: data?.mode === "hybrid" ? "hybrid" : "lexical_only",
    hits: Array.isArray(data?.hits) ? data.hits : [],
  };
}

export async function getRAGRead(
  uri: string,
  maxBytes = 12000,
  signal?: AbortSignal,
): Promise<RAGReadResponse> {
  return deskFetch<RAGReadResponse>("/api/rag/read", {
    query: { uri, max_bytes: maxBytes },
    signal,
  });
}
