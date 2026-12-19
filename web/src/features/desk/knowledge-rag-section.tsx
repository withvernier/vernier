import * as React from "react";
import { Check, Copy, Database, Download, FileText, FolderPlus, RefreshCw, Search, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { DeskApiError, deskFetch } from "@/api/mutator";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { SmoothCollapse } from "@/components/ui/smooth-collapse";
import { cn } from "@/lib/cn";
import { t, useT } from "@/lib/i18n";
import { ScrollFade } from "@/lib/use-scroll-fade";

export type RAGAuthority = 1 | 2 | 3 | 4;
export type RAGTrust = "trusted" | "untrusted";

export interface RAGSource {
  source_key: string; title: string; root_path: string; authority: RAGAuthority; trust: RAGTrust;
  include_globs?: string[]; doc_count: number; chunk_count: number; embedded_count: number; last_indexed_at?: string;
}
export interface RAGEmbedderStatus { provider: string; model: string; available: boolean; mode: "hybrid" | "lexical_only"; }
export interface RAGLlamaModelStatus { id: string; file: string; installed: boolean; running: boolean; size_mb: number; }
export interface RAGRuntimeStatus {
  llama_binary_found: boolean; llama_binary_source?: string; models_dir?: string; idle_ttl_seconds: number;
  embed_model: RAGLlamaModelStatus; rerank_model: RAGLlamaModelStatus;
}
export interface RAGPullModelResponse {
  role: "embed" | "rerank"; model: RAGLlamaModelStatus & { path?: string }; embedder?: RAGEmbedderStatus; runtime?: RAGRuntimeStatus;
}
export interface RAGSourcesResponse { sources: RAGSource[]; embedder?: RAGEmbedderStatus; runtime?: RAGRuntimeStatus; }
export interface RAGCreateSourcePayload {
  source_key: string; title: string; root_path: string; authority: RAGAuthority; trust: RAGTrust; include_globs?: string[];
}
export interface RAGReindexResponse {
  indexed_docs: number; indexed_chunks: number; embedded_chunks: number; skipped_unchanged: number; mode: string;
}
export interface RAGSearchHit {
  uri: string; source_key: string; title: string; section_path: string; authority: RAGAuthority;
  trust: RAGTrust; score: number; content_sha256: string; snippet: string;
}
export interface RAGSearchResponse { mode: "hybrid" | "lexical_only"; hits: RAGSearchHit[]; }
export interface RAGReadResponse {
  uri: string; title: string; content_sha256: string; authority: RAGAuthority; trust: RAGTrust; tainted?: boolean; content?: string;
}
export interface KnowledgeRAGInitialState {
  available?: boolean; sources?: RAGSource[]; embedder?: RAGEmbedderStatus; runtime?: RAGRuntimeStatus; addFormOpen?: boolean;
  searchQuery?: string; searchResult?: RAGSearchResponse | null; activePreview?: RAGReadResponse | null;
}
export interface KnowledgeRAGSectionProps { isLive?: boolean; isOverlay?: boolean; initialState?: KnowledgeRAGInitialState; }

export const RAG_AUTHORITY_META: Record<
  RAGAuthority,
  { label: string; option: string; variant: "info" | "default" | "neutral" | "outline" }
> = {
  1: { get label() { return t("rag.auth1Label"); }, get option() { return t("rag.auth1Option"); }, variant: "info" },
  2: { get label() { return t("rag.auth2Label"); }, get option() { return t("rag.auth2Option"); }, variant: "default" },
  3: { get label() { return t("rag.auth3Label"); }, get option() { return t("rag.auth3Option"); }, variant: "neutral" },
  4: { get label() { return t("rag.auth4Label"); }, get option() { return t("rag.auth4Option"); }, variant: "outline" },
};

const selectCls =
  "h-8 rounded-lg border border-border bg-surface px-2.5 text-[12px] text-foreground outline-none focus:border-border-strong";

export function describeEmbedderStatus(embedder?: RAGEmbedderStatus, runtime?: RAGRuntimeStatus) {
  if (embedder && embedder.mode === "hybrid" && embedder.available) {
    const model = embedder.model?.trim();
    const label = model ? t("rag.embedHybrid", { model }) : t("rag.embedHybridUnnamed");
    return { label, variant: "success" as const, mode: "hybrid" as const };
  }
  if (runtime?.llama_binary_found && !runtime.embed_model.installed) {
    return { label: t("rag.embedLexicalNeedModel"), variant: "warning" as const, mode: "lexical_only" as const };
  }
  return { label: t("rag.embedLexicalOllamaOff"), variant: "warning" as const, mode: "lexical_only" as const };
}

export function describeRAGRuntime(embedder?: RAGEmbedderStatus, runtime?: RAGRuntimeStatus) {
  let engine = "lexical_only";
  if (embedder?.available && embedder.provider === "llama") engine = "llama-server (Metal)";
  else if (embedder?.available && embedder.provider === "ollama") engine = "Ollama";
  else if (embedder?.available && embedder.provider === "openai") engine = "OpenAI API";
  else if (runtime?.llama_binary_found) engine = "llama-server (Metal)";
  const fmtModel = (m: RAGLlamaModelStatus) =>
    m.installed
      ? `${m.id} · ${m.running ? t("rag.modelActive") : t("rag.modelReady")}`
      : `${m.id} · ${t("rag.modelMissing", { size: m.size_mb })}`;
  const ttl = runtime?.idle_ttl_seconds ?? 0;
  const idleLabel =
    ttl >= 60 ? t("rag.autoUnloadMin", { min: Math.round(ttl / 60) }) : ttl > 0 ? t("rag.autoUnloadSec", { sec: ttl }) : "";
  return {
    engine,
    embedText: runtime ? fmtModel(runtime.embed_model) : "",
    rerankText: runtime ? fmtModel(runtime.rerank_model) : "",
    idleLabel,
    canPullEmbed: Boolean(runtime?.llama_binary_found && !runtime.embed_model.installed),
  };
}

export function formatRAGScore(score: number): string {
  if (!Number.isFinite(score)) return "0.00";
  return score >= 0.01 || score === 0 ? score.toFixed(2) : score.toFixed(3);
}

const errMsg = (err: unknown) => (err instanceof Error ? err.message : String(err));

export async function fetchRAGSources() {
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
        sources: [] as RAGSource[],
        embedder: undefined as RAGEmbedderStatus | undefined,
        runtime: undefined as RAGRuntimeStatus | undefined,
      };
    }
    throw err;
  }
}

export async function pullRAGModel(role: "embed" | "rerank" = "embed"): Promise<RAGPullModelResponse> {
  return deskFetch<RAGPullModelResponse>("/api/rag/models/pull", {
    method: "POST",
    body: JSON.stringify({ role }),
  });
}

export async function createRAGSource(payload: RAGCreateSourcePayload): Promise<RAGSource> {
  const body: RAGCreateSourcePayload = {
    source_key: payload.source_key.trim(),
    title: payload.title.trim(),
    root_path: payload.root_path.trim(),
    authority: payload.authority,
    trust: payload.trust,
    ...(payload.include_globs?.length ? { include_globs: payload.include_globs } : {}),
  };
  const data = await deskFetch<{ source: RAGSource }>("/api/rag/sources", { method: "POST", body: JSON.stringify(body) });
  return data.source;
}

export async function deleteRAGSource(sourceKey: string): Promise<boolean> {
  const data = await deskFetch<{ deleted: boolean }>(`/api/rag/sources/${encodeURIComponent(sourceKey)}`, { method: "DELETE" });
  return Boolean(data?.deleted);
}

export async function reindexRAGSources(sourceKey?: string): Promise<RAGReindexResponse> {
  return deskFetch<RAGReindexResponse>("/api/rag/reindex", {
    method: "POST",
    body: JSON.stringify(sourceKey ? { source_key: sourceKey } : {}),
  });
}

export async function searchRAGKnowledge(params: {
  q: string; source?: string; authority?: RAGAuthority; limit?: number;
}): Promise<RAGSearchResponse> {
  const qs = new URLSearchParams({ q: params.q.trim(), limit: String(params.limit ?? 8) });
  if (params.source?.trim()) qs.set("source", params.source.trim());
  if (params.authority) qs.set("authority", String(params.authority));
  const data = await deskFetch<RAGSearchResponse>(`/api/rag/search?${qs.toString()}`);
  return { mode: data?.mode === "hybrid" ? "hybrid" : "lexical_only", hits: Array.isArray(data?.hits) ? data.hits : [] };
}

export async function readRAGDocument(uri: string, maxBytes = 12000): Promise<RAGReadResponse> {
  return deskFetch<RAGReadResponse>(`/api/rag/read?${new URLSearchParams({ uri, max_bytes: String(maxBytes) })}`);
}

export async function copyRAGUri(uri: string): Promise<boolean> {
  if (typeof navigator === "undefined" || !navigator.clipboard?.writeText) return false;
  try {
    await navigator.clipboard.writeText(uri);
    return true;
  } catch {
    return false;
  }
}

function RAGAddSourceForm({ open, submitting, onSubmit, onCancel }: {
  open: boolean; submitting: boolean;
  onSubmit: (payload: RAGCreateSourcePayload) => Promise<boolean>; onCancel: () => void;
}) {
  const [sourceKey, setSourceKey] = React.useState("");
  const [title, setTitle] = React.useState("");
  const [rootPath, setRootPath] = React.useState("");
  const [authority, setAuthority] = React.useState<RAGAuthority>(2);
  const [trust, setTrust] = React.useState<RAGTrust>("trusted");

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!sourceKey.trim() || !title.trim() || !rootPath.trim()) return;
    if (await onSubmit({ source_key: sourceKey, title, root_path: rootPath, authority, trust })) {
      setSourceKey("");
      setTitle("");
      setRootPath("");
      setAuthority(2);
      setTrust("trusted");
    }
  };

  return (
    <SmoothCollapse open={open}>
      <form onSubmit={handleSubmit} data-rag-add-form="true" className="space-y-2.5 rounded-xl border border-border bg-surface-subtle/50 p-3">
        <div className="text-[11.5px] font-semibold text-foreground">{t("rag.addSourceHeading")}</div>
        <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
          <Input value={sourceKey} onChange={(e) => setSourceKey(e.target.value)} placeholder={t("rag.sourceKeyPlaceholder")} aria-label={t("rag.sourceKeyAria")} className="h-8 font-mono text-[12px]" required />
          <Input value={title} onChange={(e) => setTitle(e.target.value)} placeholder={t("rag.sourceTitlePlaceholder")} aria-label={t("rag.sourceTitlePlaceholder")} className="h-8 text-[12px]" required />
        </div>
        <Input value={rootPath} onChange={(e) => setRootPath(e.target.value)} placeholder={t("rag.rootPathPlaceholder")} aria-label={t("rag.rootPathAria")} className="h-8 font-mono text-[12px]" required />
        <div className="flex flex-wrap items-center gap-2">
          <select aria-label={t("rag.authorityAria")} value={authority} onChange={(e) => setAuthority(Number(e.target.value) as RAGAuthority)} className={selectCls}>
            {([1, 2, 3, 4] as const).map((lvl) => <option key={lvl} value={lvl}>{RAG_AUTHORITY_META[lvl].option}</option>)}
          </select>
          <select aria-label={t("rag.trustAria")} value={trust} onChange={(e) => setTrust(e.target.value as RAGTrust)} className={selectCls}>
            <option value="trusted">trusted</option>
            <option value="untrusted">untrusted</option>
          </select>
          <div className="ml-auto flex items-center gap-1.5">
            <Button variant="ghost" size="xs" onClick={onCancel} disabled={submitting}>{t("common.cancel")}</Button>
            <Button variant="primary" size="xs" type="submit" disabled={submitting || !sourceKey.trim() || !title.trim() || !rootPath.trim()}>{t("rag.connectBtn")}</Button>
          </div>
        </div>
      </form>
    </SmoothCollapse>
  );
}

function RAGSourceRow({ source, busyKey, onReindex, onDelete }: {
  source: RAGSource; busyKey: string | null; onReindex: (k: string) => void; onDelete: (k: string) => void;
}) {
  const auth = RAG_AUTHORITY_META[source.authority] ?? RAG_AUTHORITY_META[4];
  const isBusy = busyKey === source.source_key || busyKey === "__all__";
  return (
    <div data-rag-source={source.source_key} className="flex flex-col gap-1.5 rounded-xl border border-border bg-surface px-3.5 py-2.5 coss-panel">
      <div className="flex items-start justify-between gap-2">
        <div className="min-w-0 space-y-0.5">
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="text-[13px] font-medium text-foreground">{source.title}</span>
            <Badge variant={auth.variant} data-rag-authority={source.authority}>{auth.label}</Badge>
            {source.trust === "untrusted" && <Badge variant="warning" data-rag-trust="untrusted">untrusted</Badge>}
          </div>
          <div className="flex flex-wrap items-center gap-x-2 font-mono text-[11px] text-muted-foreground">
            <span>{source.source_key}</span>
            <span className="truncate opacity-80" title={source.root_path}>{source.root_path}</span>
          </div>
        </div>
        <div className="flex shrink-0 items-center gap-1">
          <Button variant="ghost" size="icon-sm" disabled={isBusy} aria-label={t("rag.reindexSourceAria", { key: source.source_key })} title={t("rag.reindexSourceTitle")} onClick={() => onReindex(source.source_key)}>
            <RefreshCw className={cn("size-3.5", isBusy && "animate-spin")} />
          </Button>
          <Button variant="ghost" size="icon-sm" disabled={isBusy} aria-label={t("rag.deleteSourceAria", { key: source.source_key })} title={t("rag.deleteSourceTitle")} onClick={() => onDelete(source.source_key)}>
            <Trash2 className="size-3.5" />
          </Button>
        </div>
      </div>
      <div className="flex flex-wrap items-center gap-x-2.5 font-mono text-[11px] text-muted-foreground tabular-nums">
        <span>{t("rag.docsShort", { count: source.doc_count })}</span>
        <span>{t("rag.chunksShort", { count: source.chunk_count })}</span>
        <span>{t("rag.vectorsShort", { count: source.embedded_count })}</span>
      </div>
    </div>
  );
}

function RAGSearchHitCard({ hit, copiedUri, preview, loadingUri, onCopyUri, onToggleRead }: {
  hit: RAGSearchHit; copiedUri: string | null; preview: RAGReadResponse | null;
  loadingUri: string | null; onCopyUri: (u: string) => void; onToggleRead: (u: string) => void;
}) {
  const auth = RAG_AUTHORITY_META[hit.authority] ?? RAG_AUTHORITY_META[4];
  const isExpanded = preview?.uri === hit.uri;
  const isLoading = loadingUri === hit.uri;
  const isCopied = copiedUri === hit.uri;
  return (
    <div data-rag-hit={hit.uri} className="space-y-1.5 rounded-xl border border-border bg-surface p-3 coss-panel">
      <div className="flex items-start justify-between gap-2">
        <div className="min-w-0">
          <div className="text-[13px] font-medium leading-snug text-foreground">{hit.title}</div>
          <div className="truncate font-mono text-[11px] text-muted-foreground">
            {hit.source_key}{hit.section_path ? ` · ${hit.section_path}` : ""}
          </div>
        </div>
        <div className="flex shrink-0 items-center gap-1">
          <Badge variant={auth.variant}>{auth.label}</Badge>
          <Badge variant="outline" mono>{formatRAGScore(hit.score)}</Badge>
        </div>
      </div>
      {hit.snippet && <p className="line-clamp-3 text-[12px] leading-relaxed text-muted-foreground">{hit.snippet}</p>}
      <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
        <span className="min-w-0 flex-1 truncate font-mono text-[10.5px] text-muted-foreground/80">{hit.uri}</span>
        <div className="flex shrink-0 items-center gap-1">
          <Button variant="ghost" size="xs" data-rag-copy-uri={hit.uri} onClick={() => onCopyUri(hit.uri)}>
            {isCopied ? <Check className="size-3" /> : <Copy className="size-3" />}
            {isCopied ? t("common.copied") : t("rag.copyUri")}
          </Button>
          <Button variant="outline" size="xs" data-rag-read-uri={hit.uri} disabled={isLoading} onClick={() => onToggleRead(hit.uri)}>
            <FileText className="size-3" />
            {isLoading ? t("rag.loadingShort") : isExpanded ? t("common.hide") : t("rag.sectionBtn")}
          </Button>
        </div>
      </div>
      {isExpanded && (
        <div data-rag-preview={hit.uri} className="mt-2 space-y-1.5 rounded-lg border border-border-subtle bg-surface-subtle/50 p-3">
          <div className="flex items-center justify-between gap-2 font-mono text-[10.5px] text-muted-foreground">
            <span>sha:{preview.content_sha256.slice(0, 12)}</span>
            {preview.tainted && <Badge variant="warning">tainted</Badge>}
          </div>
          <div className="max-h-60 overflow-y-auto whitespace-pre-wrap break-words text-[12.5px] leading-relaxed text-foreground-secondary [overflow-wrap:anywhere]">
            {preview.content || t("rag.emptyContent")}
          </div>
        </div>
      )}
    </div>
  );
}

function RAGRuntimeBar({ embedder, runtime, pulling, onPullModel }: {
  embedder?: RAGEmbedderStatus; runtime?: RAGRuntimeStatus; pulling: boolean; onPullModel: (role: "embed" | "rerank") => void;
}) {
  if (!runtime) return null;
  const info = describeRAGRuntime(embedder, runtime);
  return (
    <div data-rag-runtime="true" className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-border-subtle bg-surface-subtle/50 px-3 py-2 text-[11.5px]">
      <div className="min-w-0 flex flex-wrap items-center gap-x-2.5 gap-y-0.5 text-muted-foreground">
        <span className="font-medium text-foreground">{info.engine}</span>
        <span className="font-mono text-[11px] tabular-nums">embed: {info.embedText}</span>
        <span className="font-mono text-[11px] tabular-nums">rerank: {info.rerankText}</span>
        {info.idleLabel && <span className="font-mono text-[10.5px] opacity-80">{info.idleLabel}</span>}
      </div>
      {info.canPullEmbed && (
        <Button variant="outline" size="xs" data-rag-pull-model="embed" disabled={pulling} onClick={() => onPullModel("embed")}>
          <Download className="size-3" />
          {pulling ? t("rag.downloading") : t("rag.downloadModel")}
        </Button>
      )}
    </div>
  );
}

function useRAGSourcesState(isLive: boolean, initialState?: KnowledgeRAGInitialState) {
  const [available, setAvailable] = React.useState(initialState?.available ?? true);
  const [loading, setLoading] = React.useState(!initialState && isLive);
  const [sources, setSources] = React.useState<RAGSource[]>(initialState?.sources ?? []);
  const [embedder, setEmbedder] = React.useState<RAGEmbedderStatus | undefined>(initialState?.embedder);
  const [runtime, setRuntime] = React.useState<RAGRuntimeStatus | undefined>(initialState?.runtime);
  const [addFormOpen, setAddFormOpen] = React.useState(initialState?.addFormOpen ?? false);
  const [busyKey, setBusyKey] = React.useState<string | null>(null);
  const [submitting, setSubmitting] = React.useState(false);
  const [pulling, setPulling] = React.useState(false);

  const reload = React.useCallback(async () => {
    setLoading(true);
    try {
      const res = await fetchRAGSources();
      setAvailable(res.available);
      setSources(res.sources);
      setEmbedder(res.embedder);
      setRuntime(res.runtime);
    } catch (err) {
      toast.error(t("rag.loadError"), { description: errMsg(err) });
    } finally {
      setLoading(false);
    }
  }, []);

  React.useEffect(() => {
    if (isLive && !initialState) void reload();
  }, [isLive, initialState, reload]);

  const addSource = async (payload: RAGCreateSourcePayload): Promise<boolean> => {
    setSubmitting(true);
    try {
      const created = await createRAGSource(payload);
      setSources((prev) => [...prev.filter((s) => s.source_key !== created.source_key), created]);
      setAddFormOpen(false);
      toast.success(t("rag.sourceConnected", { title: created.title }));
      return true;
    } catch (err) {
      toast.error(t("rag.sourceAddError"), { description: errMsg(err) });
      return false;
    } finally {
      setSubmitting(false);
    }
  };

  const reindex = async (sourceKey?: string) => {
    setBusyKey(sourceKey ?? "__all__");
    try {
      const res = await reindexRAGSources(sourceKey);
      toast.success(t("rag.reindexedToast", { docs: res.indexed_docs, chunks: res.indexed_chunks, embedded: res.embedded_chunks }));
      await reload();
    } catch (err) {
      toast.error(t("rag.reindexError"), { description: errMsg(err) });
    } finally {
      setBusyKey(null);
    }
  };

  const removeSource = async (sourceKey: string) => {
    setBusyKey(sourceKey);
    try {
      await deleteRAGSource(sourceKey);
      setSources((prev) => prev.filter((s) => s.source_key !== sourceKey));
      toast.success(t("rag.sourceDeleted", { key: sourceKey }));
    } catch (err) {
      toast.error(t("rag.sourceDeleteError"), { description: errMsg(err) });
    } finally {
      setBusyKey(null);
    }
  };

  const pullModel = async (role: "embed" | "rerank" = "embed") => {
    setPulling(true);
    try {
      const res = await pullRAGModel(role);
      toast.success(t("rag.modelInstalled", { id: res.model.id }));
      await reload();
    } catch (err) {
      toast.error(t("rag.modelPullError"), { description: errMsg(err) });
    } finally {
      setPulling(false);
    }
  };

  return { available, loading, sources, embedder, runtime, addFormOpen, setAddFormOpen, busyKey, submitting, pulling, addSource, reindex, removeSource, pullModel };
}

function useRAGSearchState(initialState?: KnowledgeRAGInitialState) {
  const [query, setQuery] = React.useState(initialState?.searchQuery ?? "");
  const [sourceFilter, setSourceFilter] = React.useState("");
  const [searching, setSearching] = React.useState(false);
  const [result, setResult] = React.useState<RAGSearchResponse | null>(initialState?.searchResult ?? null);
  const [preview, setPreview] = React.useState<RAGReadResponse | null>(initialState?.activePreview ?? null);
  const [loadingUri, setLoadingUri] = React.useState<string | null>(null);
  const [copiedUri, setCopiedUri] = React.useState<string | null>(null);

  const runSearch = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!query.trim()) return;
    setSearching(true);
    setPreview(null);
    try {
      setResult(await searchRAGKnowledge({ q: query, source: sourceFilter || undefined, limit: 8 }));
    } catch (err) {
      toast.error(t("rag.searchError"), { description: errMsg(err) });
    } finally {
      setSearching(false);
    }
  };

  const copyUri = async (uri: string) => {
    if (await copyRAGUri(uri)) {
      setCopiedUri(uri);
      toast.success(t("rag.uriCopied"));
      setTimeout(() => setCopiedUri((prev) => (prev === uri ? null : prev)), 1500);
    } else {
      toast.error(t("rag.uriCopyError"));
    }
  };

  const toggleRead = async (uri: string) => {
    if (preview?.uri === uri) {
      setPreview(null);
      return;
    }
    setLoadingUri(uri);
    try {
      setPreview(await readRAGDocument(uri));
    } catch (err) {
      toast.error(t("rag.readError"), { description: errMsg(err) });
    } finally {
      setLoadingUri(null);
    }
  };

  return { query, setQuery, sourceFilter, setSourceFilter, searching, result, preview, loadingUri, copiedUri, runSearch, copyUri, toggleRead };
}

function RAGSearchSection({ sources, search }: { sources: RAGSource[]; search: ReturnType<typeof useRAGSearchState> }) {
  return (
    <section className="space-y-2.5 border-t border-border-subtle pt-3">
      <div className="px-0.5 text-[10.5px] font-semibold uppercase tracking-wider text-muted-foreground">{t("rag.searchHeading")}</div>
      <form onSubmit={(e) => void search.runSearch(e)} className="flex flex-wrap items-center gap-2">
        <div className="relative min-w-[180px] flex-1">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-muted-foreground" />
          <Input value={search.query} onChange={(e) => search.setQuery(e.target.value)} placeholder={t("rag.searchPlaceholder")} aria-label={t("rag.searchHeading")} className="h-8 pl-8 text-[12px]" />
        </div>
        {sources.length > 0 && (
          <select aria-label={t("rag.sourceFilterAria")} value={search.sourceFilter} onChange={(e) => search.setSourceFilter(e.target.value)} className={selectCls}>
            <option value="">{t("rag.allSources")}</option>
            {sources.map((src) => <option key={src.source_key} value={src.source_key}>{src.title}</option>)}
          </select>
        )}
        <Button variant="primary" size="xs" type="submit" disabled={search.searching || !search.query.trim()}>{t("common.find")}</Button>
      </form>
      {search.result && (
        <div className="space-y-2">
          <div className="flex items-center justify-between text-[11px] text-muted-foreground">
            <span>{t("rag.foundCount", { count: search.result.hits.length })}</span>
            <span className="font-mono">{search.result.mode === "hybrid" ? t("knowledge.searchModeHybrid") : t("rag.lexicalOnly")}</span>
          </div>
          {search.result.hits.length === 0 ? (
            <div className="rounded-xl border border-dashed border-border p-4 text-center text-[12px] text-muted-foreground">{t("rag.noSearchHits")}</div>
          ) : (
            search.result.hits.map((hit) => (
              <RAGSearchHitCard
                key={hit.uri} hit={hit} copiedUri={search.copiedUri} preview={search.preview}
                loadingUri={search.loadingUri} onCopyUri={(u) => void search.copyUri(u)} onToggleRead={(u) => void search.toggleRead(u)}
              />
            ))
          )}
        </div>
      )}
    </section>
  );
}

export function KnowledgeRAGSection({ isLive = true, isOverlay = false, initialState }: KnowledgeRAGSectionProps) {
  const tr = useT();
  const src = useRAGSourcesState(isLive, initialState);
  const search = useRAGSearchState(initialState);
  const pill = describeEmbedderStatus(src.embedder, src.runtime);

  return (
    <div data-rag-section="true" className="flex min-h-0 flex-1 flex-col overflow-hidden">
      <div className={cn("shrink-0 flex flex-wrap items-center justify-between gap-2", isOverlay ? "px-1 pb-3" : "border-b border-border-subtle px-4 py-2.5")}>
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          {!isOverlay && (
            <span className="inline-flex items-center gap-1.5 text-[12.5px] font-semibold text-foreground">
              <Database className="size-3.5 text-l1-fg" />
              {tr("rag.headerTitle")}
            </span>
          )}
          {src.available && isLive && <Badge variant={pill.variant} dot data-rag-embedder-mode={pill.mode}>{pill.label}</Badge>}
        </div>
        {src.available && isLive && (
          <div className="flex items-center gap-1.5">
            <Button variant="outline" size="xs" disabled={src.busyKey !== null || src.loading} onClick={() => void src.reindex()}>
              <RefreshCw className={cn("size-3", src.busyKey === "__all__" && "animate-spin")} />
              {tr("rag.reindexAll")}
            </Button>
            <Button variant="primary" size="xs" onClick={() => src.setAddFormOpen((v) => !v)}>
              <FolderPlus className="size-3" />
              {tr("rag.addSourceBtn")}
            </Button>
          </div>
        )}
      </div>
      <ScrollFade className={cn("min-h-0 flex-1 space-y-4 overflow-y-auto", isOverlay ? "px-1 py-1 pb-8" : "px-4 py-3 pb-5")}>
        {!isLive ? (
          <div data-rag-offline="true" className="rounded-2xl border border-dashed border-border p-6 text-center text-[12.5px] text-muted-foreground">
            {tr("rag.offlineNotice")}
          </div>
        ) : !src.available ? (
          <div data-rag-unavailable="true" className="space-y-1 rounded-2xl border border-dashed border-border p-6 text-center text-[12.5px] text-muted-foreground">
            <p className="font-medium text-foreground-secondary">{tr("rag.unavailableTitle")}</p>
            <p className="text-[11.5px]">{tr("rag.unavailableDesc")}</p>
          </div>
        ) : (
          <>
            <RAGRuntimeBar embedder={src.embedder} runtime={src.runtime} pulling={src.pulling} onPullModel={(role) => void src.pullModel(role)} />
            <RAGAddSourceForm open={src.addFormOpen} submitting={src.submitting} onSubmit={src.addSource} onCancel={() => src.setAddFormOpen(false)} />
            <section className="space-y-2">
              <div className="flex items-center justify-between px-0.5 text-[10.5px] font-semibold uppercase tracking-wider text-muted-foreground">
                <span>{tr("rag.sourcesHeading")}</span>
                <span className="font-mono">{src.sources.length}</span>
              </div>
              {src.loading ? (
                <div className="rounded-xl border border-dashed border-border p-4 text-center text-[12px] text-muted-foreground">{tr("rag.loadingSources")}</div>
              ) : src.sources.length === 0 ? (
                <div className="rounded-xl border border-dashed border-border p-5 text-center text-[12px] text-muted-foreground">
                  {tr("rag.noSourcesHint")}
                </div>
              ) : (
                <div className="space-y-1.5">
                  {src.sources.map((item) => (
                    <RAGSourceRow key={item.source_key} source={item} busyKey={src.busyKey} onReindex={(k) => void src.reindex(k)} onDelete={(k) => void src.removeSource(k)} />
                  ))}
                </div>
              )}
            </section>
            <RAGSearchSection sources={src.sources} search={search} />
          </>
        )}
      </ScrollFade>
    </div>
  );
}
