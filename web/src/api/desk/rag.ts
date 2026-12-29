import {
  deleteRagSource,
  ingestRagDocs,
  ingestRagFolder,
  ingestRagPackages,
  listRagSources,
  pullRagModel,
  readRagDocument,
  reindexRag,
  searchRag,
  syncRagDocs,
  upsertRagSource,
} from "@/api/generated/desk";
import type {
  RAGSourceItem,
  RagDocsIngestRequest,
  RagFolderIngestRequest,
  RagSyncDocsRequest,
} from "@/api/generated/model";
import { getDeskApiError } from "./http-helpers";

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

function toRAGAuthority(value: number | undefined): RAGAuthority {
  if (value === 1 || value === 2 || value === 3 || value === 4) return value;
  return 3;
}

function toRAGTrust(value: string | undefined): RAGTrust {
  return value === "trusted" ? "trusted" : "untrusted";
}

function normalizeRAGSource(raw: RAGSourceItem): RAGSource {
  return {
    source_key: raw.source_key,
    title: raw.title,
    root_path: raw.root_path,
    authority: toRAGAuthority(raw.authority),
    trust: toRAGTrust(raw.trust),
    include_globs: Array.isArray(raw.include_globs) ? raw.include_globs : undefined,
    doc_count: raw.doc_count,
    chunk_count: raw.chunk_count,
    embedded_count: raw.embedded_count,
    last_indexed_at: raw.last_indexed_at,
  };
}

function normalizeEmbedder(
  raw: { provider: string; model: string; available: boolean; mode: string } | undefined,
): RAGEmbedderStatus | undefined {
  if (!raw) return undefined;
  return {
    provider: raw.provider,
    model: raw.model,
    available: raw.available,
    mode: raw.mode === "hybrid" ? "hybrid" : "lexical_only",
  };
}

export async function getRAGSources(): Promise<{
  available: boolean;
  sources: RAGSource[];
  embedder: RAGEmbedderStatus | undefined;
  runtime: RAGRuntimeStatus | undefined;
}> {
  try {
    const data = await listRagSources();
    return {
      available: true,
      sources: Array.isArray(data?.sources) ? data.sources.map(normalizeRAGSource) : [],
      embedder: normalizeEmbedder(data?.embedder),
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
  const data = await pullRagModel({ role });
  return {
    role: data.role === "rerank" ? "rerank" : "embed",
    model: data.model,
    embedder: normalizeEmbedder(data.embedder),
    runtime: data.runtime,
  };
}

export async function getRAGSourceDocuments(
  sourceKey: string,
  offset: number,
  signal?: AbortSignal,
): Promise<RAGSourceDocumentsResponse> {
  const data = await listRagSources(
    { documents_for: sourceKey, offset: String(offset) },
    { signal },
  );
  return {
    source_key: data.source_key ?? sourceKey,
    documents: Array.isArray(data.documents)
      ? data.documents.map((doc) => ({
          ...doc,
          authority: toRAGAuthority(doc.authority),
          trust: toRAGTrust(doc.trust),
        }))
      : [],
    total: data.total ?? 0,
    limit: data.limit ?? 0,
    offset: data.offset ?? offset,
  };
}

export async function postRAGSource(
  payload: RAGCreateSourcePayload,
): Promise<RAGSource> {
  const data = await upsertRagSource({
    source_key: payload.source_key.trim(),
    title: payload.title.trim(),
    root_path: payload.root_path.trim(),
    authority: payload.authority,
    trust: payload.trust,
    ...(payload.include_globs?.length ? { include_globs: payload.include_globs } : {}),
  });
  return normalizeRAGSource(data.source);
}

export async function deleteRAGSourceByKey(sourceKey: string): Promise<boolean> {
  const data = await deleteRagSource(encodeURIComponent(sourceKey));
  return Boolean(data?.deleted);
}

export async function postRAGReindex(
  sourceKey?: string,
): Promise<RAGReindexResponse> {
  return reindexRag(sourceKey ? { source_key: sourceKey } : {});
}

function normalizeIngestResponse(
  data: Awaited<ReturnType<typeof ingestRagDocs>>,
): RAGIngestResponse {
  return {
    indexed_docs: data.indexed_docs,
    indexed_chunks: data.indexed_chunks,
    embedded_chunks: data.embedded_chunks,
    skipped_unchanged: data.skipped_unchanged,
    mode: data.mode,
    source: data.source ? normalizeRAGSource(data.source) : undefined,
    sources: Array.isArray(data.sources) ? data.sources.map(normalizeRAGSource) : undefined,
  };
}

export async function postRAGIngestDocs(
  payload: RAGIngestDocsPayload,
): Promise<RAGIngestResponse> {
  const data = await ingestRagDocs(payload as unknown as RagDocsIngestRequest);
  return normalizeIngestResponse(data);
}

export async function postRAGSyncDocs(
  payload: RAGSyncDocsPayload = {},
): Promise<RAGIngestResponse> {
  const data = await syncRagDocs(payload as RagSyncDocsRequest);
  return normalizeIngestResponse(data);
}

export async function postRAGIngestPackages(
  payload: RAGIngestPackagesPayload = {},
): Promise<RAGIngestResponse> {
  const data = await ingestRagPackages({
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  });
  return normalizeIngestResponse(data);
}

export async function postRAGIngestFolder(
  payload: RAGIngestFolderPayload,
): Promise<RAGIngestResponse> {
  const data = await ingestRagFolder(payload as unknown as RagFolderIngestRequest);
  return normalizeIngestResponse(data);
}

export async function getRAGSearch(params: {
  q: string;
  source?: string;
  authority?: RAGAuthority;
  limit?: number;
}): Promise<RAGSearchResponse> {
  const data = await searchRag({
    q: params.q.trim(),
    limit: String(params.limit ?? 8),
    source: params.source?.trim() || undefined,
    authority: params.authority ? String(params.authority) : undefined,
  });
  return {
    mode: data?.mode === "hybrid" ? "hybrid" : "lexical_only",
    hits: Array.isArray(data?.hits)
      ? data.hits.map((hit) => ({
          ...hit,
          authority: toRAGAuthority(hit.authority),
          trust: toRAGTrust(hit.trust),
        }))
      : [],
  };
}

export async function getRAGRead(
  uri: string,
  maxBytes = 12000,
  signal?: AbortSignal,
): Promise<RAGReadResponse> {
  const data = await readRagDocument(
    { uri, max_bytes: String(maxBytes) },
    { signal },
  );
  return {
    ...data,
    authority: toRAGAuthority(data.authority),
    trust: toRAGTrust(data.trust),
  };
}
