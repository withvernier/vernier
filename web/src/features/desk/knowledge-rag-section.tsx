import * as React from "react";
import { ArrowLeft, ArrowRight, Check, ChevronDown, Copy, Database, Download, FileText, FolderPlus, RefreshCw, Search, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { useServerCapabilitiesSnapshot } from "@/api/desk/capabilities";
import {
  deleteRAGSourceByKey,
  getRAGRead,
  getRAGSearch,
  getRAGSourceDocuments,
  getRAGSources,
  postRAGModelPull,
  postRAGReindex,
  postRAGSource,
  type RAGAuthority,
  type RAGCreateSourcePayload,
  type RAGEmbedderStatus,
  type RAGLlamaModelStatus,
  type RAGPullModelResponse,
  type RAGReadResponse,
  type RAGReindexResponse,
  type RAGRuntimeStatus,
  type RAGSearchHit,
  type RAGSearchResponse,
  type RAGSource,
  type RAGSourceDocumentsResponse,
  type RAGSourcesResponse,
  type RAGTrust,
} from "@/api/desk/rag";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { EmptyState } from "@/components/ui/empty-state";
import { Input } from "@/components/ui/input";
import { RAGAddSourceForm } from "@/features/desk/knowledge-unified-dropzone";
import { cn } from "@/lib/cn";
import { t, useT } from "@/lib/i18n";
import { ScrollFade } from "@/lib/use-scroll-fade";

export type {
  RAGAuthority,
  RAGCreateSourcePayload,
  RAGEmbedderStatus,
  RAGLlamaModelStatus,
  RAGPullModelResponse,
  RAGReadResponse,
  RAGReindexResponse,
  RAGRuntimeStatus,
  RAGSearchHit,
  RAGSearchResponse,
  RAGSource,
  RAGSourcesResponse,
  RAGTrust,
};
export interface KnowledgeRAGInitialState {
  available?: boolean; sources?: RAGSource[]; embedder?: RAGEmbedderStatus; runtime?: RAGRuntimeStatus; addFormOpen?: boolean;
  searchQuery?: string; searchResult?: RAGSearchResponse | null; activePreview?: RAGReadResponse | null;
}
export interface KnowledgeRAGSectionProps {
  isLive?: boolean;
  isOverlay?: boolean;
  initialState?: KnowledgeRAGInitialState;
  canManage?: boolean;
  isRemote?: boolean;
  showSearch?: boolean;
  sourceRevision?: number;
  ingest?: React.ReactNode;
  onOpenDoc?: (uri: string) => void;
}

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

export const fetchRAGSources = getRAGSources;
export const pullRAGModel = postRAGModelPull;
export const createRAGSource = postRAGSource;
export const deleteRAGSource = deleteRAGSourceByKey;
export const reindexRAGSources = postRAGReindex;
export const searchRAGKnowledge = getRAGSearch;
export const readRAGDocument = getRAGRead;

export async function copyRAGUri(uri: string): Promise<boolean> {
  if (typeof navigator === "undefined" || !navigator.clipboard?.writeText) return false;
  try {
    await navigator.clipboard.writeText(uri);
    return true;
  } catch {
    return false;
  }
}

function RAGSourceDocuments({ sourceKey, onOpenDoc }: { sourceKey: string; onOpenDoc: (uri: string) => void }) {
  const [offset, setOffset] = React.useState(0);
  const [attempt, retry] = React.useReducer((count: number) => count + 1, 0);
  const [page, setPage] = React.useState<RAGSourceDocumentsResponse | null>(null);
  const [error, setError] = React.useState(false);
  React.useEffect(() => {
    const request = new AbortController();
    void getRAGSourceDocuments(sourceKey, offset, request.signal).then(
      (data) => { if (!request.signal.aborted) setPage(data); },
      () => { if (!request.signal.aborted) setError(true); },
    );
    return () => request.abort();
  }, [sourceKey, offset, attempt]);

  if (error) return (
    <div role="alert" className="text-[12px] text-warning-fg">
      {t("rag.loadError")} <Button size="xs" variant="outline" onClick={() => { setError(false); retry(); }}>{t("common.retry")}</Button>
    </div>
  );
  if (!page) return <EmptyState role="status" size="sm">{t("common.loading")}</EmptyState>;
  const goTo = (next: number) => { setPage(null); setOffset(next); };
  return (
    <div className="space-y-1 border-t border-border-subtle pt-1.5">
      {page.documents.length === 0 ? <EmptyState size="sm">{t("rag.docsShort", { count: 0 })}</EmptyState> : (
        <ul>{page.documents.map((doc) => (
          <li key={doc.uri}>
            <Button variant="ghost" onClick={() => onOpenDoc(doc.uri)} className="h-auto w-full justify-start gap-2 whitespace-normal px-1.5 py-1 text-left">
              <FileText className="size-3.5 shrink-0 text-muted-foreground" />
              <span className="min-w-0 break-all text-[12px]">
                {doc.title || doc.rel_path}
                {doc.title && doc.title !== doc.rel_path && <span className="block font-mono text-[11px] text-muted-foreground">{doc.rel_path}</span>}
              </span>
            </Button>
          </li>
        ))}</ul>
      )}
      {(page.offset > 0 || page.total > page.limit) && <div className="flex items-center justify-between gap-2 text-[11px] text-muted-foreground">
        <Button size="icon-sm" variant="ghost" aria-label={t("common.back")} disabled={page.offset === 0} onClick={() => goTo(Math.max(0, page.offset - page.limit))}><ArrowLeft /></Button>
        <span>{page.documents.length ? `${page.offset + 1}–${page.offset + page.documents.length} / ` : ""}{page.total}</span>
        <Button size="icon-sm" variant="ghost" aria-label={t("onboarding.nextStep")} disabled={page.offset + page.limit >= page.total} onClick={() => goTo(page.offset + page.limit)}><ArrowRight /></Button>
      </div>}
    </div>
  );
}

function RAGSourceRow({ source, busyKey, canManage, isRemote, onReindex, onDelete, onOpenDoc }: {
  source: RAGSource; busyKey: string | null; canManage: boolean; isRemote: boolean; onReindex: (k: string) => void; onDelete: (k: string) => void;
  onOpenDoc?: (uri: string) => void;
}) {
  const [expanded, setExpanded] = React.useState(false);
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
            {!isRemote && <span className="truncate opacity-80" title={source.root_path}>{source.root_path}</span>}
          </div>
        </div>
        {canManage && (
          <div className="flex shrink-0 items-center gap-1">
            <Button variant="ghost" size="icon-sm" disabled={isBusy} aria-label={t("rag.reindexSourceAria", { key: source.source_key })} title={t("rag.reindexSourceTitle")} onClick={() => onReindex(source.source_key)}>
              <RefreshCw className={cn("size-3.5", isBusy && "animate-spin")} />
            </Button>
            <Button variant="ghost" size="icon-sm" disabled={isBusy} aria-label={t("rag.deleteSourceAria", { key: source.source_key })} title={t("rag.deleteSourceTitle")} onClick={() => onDelete(source.source_key)}>
              <Trash2 className="size-3.5" />
            </Button>
          </div>
        )}
      </div>
      <div className="flex flex-wrap items-center gap-x-2.5 font-mono text-[11px] text-muted-foreground tabular-nums">
        {onOpenDoc ? <Button variant="ghost" size="xs" aria-expanded={expanded} onClick={() => setExpanded((open) => !open)}>
          <ChevronDown className={cn("size-3", expanded && "rotate-180")} />{t("rag.docsShort", { count: source.doc_count })}
        </Button> : <span>{t("rag.docsShort", { count: source.doc_count })}</span>}
        <span>{t("rag.chunksShort", { count: source.chunk_count })}</span>
        <span>{t("rag.vectorsShort", { count: source.embedded_count })}</span>
      </div>
      {expanded && onOpenDoc && <RAGSourceDocuments sourceKey={source.source_key} onOpenDoc={onOpenDoc} />}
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
            {hit.section_path}
          </div>
        </div>
        <div className="flex flex-wrap justify-end items-center gap-1">
          <Badge variant="neutral" data-knowledge-source={hit.source_key}>{hit.source_key}</Badge>
          <Badge variant={hit.trust === "trusted" ? "success" : "warning"} data-rag-trust={hit.trust}>{hit.trust}</Badge>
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
          <ScrollFade fadeSize={16} className="max-h-60 overflow-y-auto whitespace-pre-wrap break-words text-[12.5px] leading-relaxed text-foreground-secondary [overflow-wrap:anywhere]">
            {preview.content || t("rag.emptyContent")}
          </ScrollFade>
        </div>
      )}
    </div>
  );
}

function RAGRuntimeBar({ embedder, runtime, pulling, canManage, onPullModel }: {
  embedder?: RAGEmbedderStatus; runtime?: RAGRuntimeStatus; pulling: boolean; canManage: boolean; onPullModel: (role: "embed" | "rerank") => void;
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
      {canManage && info.canPullEmbed && (
        <Button variant="outline" size="xs" data-rag-pull-model="embed" disabled={pulling} onClick={() => onPullModel("embed")}>
          <Download className="size-3" />
          {pulling ? t("rag.downloading") : t("rag.downloadModel")}
        </Button>
      )}
    </div>
  );
}

function useRAGSourcesState(isLive: boolean, initialState?: KnowledgeRAGInitialState, sourceRevision?: number) {
  const [available, setAvailable] = React.useState(initialState?.available ?? true);
  const [loading, setLoading] = React.useState(!initialState && isLive);
  const [sources, setSources] = React.useState<RAGSource[]>(initialState?.sources ?? []);
  const [embedder, setEmbedder] = React.useState<RAGEmbedderStatus | undefined>(initialState?.embedder);
  const [runtime, setRuntime] = React.useState<RAGRuntimeStatus | undefined>(initialState?.runtime);
  const [addFormOpen, setAddFormOpen] = React.useState(initialState?.addFormOpen ?? false);
  const [busyKey, setBusyKey] = React.useState<string | null>(null);
  const [submitting, setSubmitting] = React.useState(false);
  const [pulling, setPulling] = React.useState(false);

  const reloadId = React.useRef(0);
  const reload = React.useCallback(async () => {
    const requestId = ++reloadId.current;
    setLoading(true);
    try {
      const res = await fetchRAGSources();
      if (requestId !== reloadId.current) return;
      setAvailable(res.available);
      setSources(res.sources);
      setEmbedder(res.embedder);
      setRuntime(res.runtime);
    } catch (err) {
      if (requestId === reloadId.current) toast.error(t("rag.loadError"), { description: errMsg(err) });
    } finally {
      if (requestId === reloadId.current) setLoading(false);
    }
  }, []);

  React.useEffect(() => {
    if (isLive && !initialState) void reload();
  }, [isLive, initialState, reload, sourceRevision]);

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
      {search.result && <RAGSearchResults result={search.result} search={search} />}
    </section>
  );
}

function RAGSearchResults({ result, search }: {
  result: RAGSearchResponse; search: ReturnType<typeof useRAGSearchState>;
}) {
  return (
    <div className="space-y-2">
      <div className="flex items-center justify-between text-[11px] text-muted-foreground">
        <span>{t("rag.foundCount", { count: result.hits.length })}</span>
        <span className="font-mono">{result.mode === "hybrid" ? t("knowledge.searchModeHybrid") : t("rag.lexicalOnly")}</span>
      </div>
      {result.hits.length === 0 ? (
        <EmptyState size="sm">{t("rag.noSearchHits")}</EmptyState>
      ) : result.hits.map((hit) => (
        <RAGSearchHitCard
          key={hit.uri} hit={hit} copiedUri={search.copiedUri} preview={search.preview}
          loadingUri={search.loadingUri} onCopyUri={(uri) => void search.copyUri(uri)}
          onToggleRead={(uri) => void search.toggleRead(uri)}
        />
      ))}
    </div>
  );
}

export function KnowledgeRAGSearchResults({ result }: { result: RAGSearchResponse }) {
  const search = useRAGSearchState();
  return <RAGSearchResults result={result} search={search} />;
}

export function KnowledgeRAGSection({
  isLive = true,
  isOverlay = false,
  initialState,
  canManage,
  isRemote,
  showSearch = true,
  sourceRevision,
  ingest,
  onOpenDoc,
}: KnowledgeRAGSectionProps) {
  const tr = useT();
  const capabilities = useServerCapabilitiesSnapshot();
  const effectiveCanManage =
    canManage ?? (capabilities.can_admin && capabilities.can_manage_rag);
  const effectiveIsRemote = isRemote ?? capabilities.mode === "remote";
  const src = useRAGSourcesState(isLive, initialState, sourceRevision);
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
        {src.available && isLive && effectiveCanManage && (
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
          <EmptyState data-rag-offline="true">
            {tr("rag.offlineNotice")}
          </EmptyState>
        ) : !src.available ? (
          <EmptyState
            data-rag-unavailable="true"
            title={tr("rag.unavailableTitle")}
            description={tr("rag.unavailableDesc")}
          />
        ) : (
          <>
            {(!effectiveIsRemote || effectiveCanManage) && (
              <RAGRuntimeBar
                embedder={src.embedder}
                runtime={src.runtime}
                pulling={src.pulling}
                canManage={effectiveCanManage}
                onPullModel={(role) => void src.pullModel(role)}
              />
            )}
            {effectiveCanManage && (
              <RAGAddSourceForm open={src.addFormOpen} submitting={src.submitting} onSubmit={src.addSource} onCancel={() => src.setAddFormOpen(false)} />
            )}
            {effectiveCanManage && ingest}
            <section className="space-y-2">
              <div className="flex items-center justify-between px-0.5 text-[10.5px] font-semibold uppercase tracking-wider text-muted-foreground">
                <span>{tr("rag.sourcesHeading")}</span>
                <span className="font-mono">{src.sources.length}</span>
              </div>
              {src.loading ? (
                <EmptyState size="sm">{tr("rag.loadingSources")}</EmptyState>
              ) : src.sources.length === 0 ? (
                <EmptyState size="sm">{tr("rag.noSourcesHint")}</EmptyState>
              ) : (
                <div className="space-y-1.5">
                  {src.sources.map((item) => (
                    <RAGSourceRow
                      key={item.source_key}
                      source={item}
                      busyKey={src.busyKey}
                      canManage={effectiveCanManage}
                      isRemote={effectiveIsRemote}
                      onOpenDoc={onOpenDoc}
                      onReindex={(k) => void src.reindex(k)}
                      onDelete={(k) => void src.removeSource(k)}
                    />
                  ))}
                </div>
              )}
            </section>
            {showSearch && <RAGSearchSection sources={src.sources} search={search} />}
          </>
        )}
      </ScrollFade>
    </div>
  );
}
