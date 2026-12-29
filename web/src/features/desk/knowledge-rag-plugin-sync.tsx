import * as React from "react";
import { Plug, RefreshCw } from "lucide-react";
import { toast } from "sonner";
import { deskFetch as postDeskJson, getDeskApiError } from "@/api/desk/http-helpers";
import { fetchPlugins, formatPluginApiError, type PluginInfo } from "@/api/desk/plugins";
import type { RAGAuthority, RAGIngestResponse, RAGSource, RAGTrust } from "@/api/desk/rag";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { cn } from "@/lib/cn";
import { type Locale, useLocale } from "@/lib/i18n";

export const SOURCE_PROVIDE_CAPABILITY = "source.provide";

const selectCls =
  "h-8 rounded-lg border border-border bg-surface px-2.5 text-[12px] text-foreground outline-none focus:border-border-strong";

export interface RAGPluginIngestPayload {
  plugin_id: string;
  prefix?: string;
  max_items?: number;
  title?: string;
}

export interface RAGPluginIngestResponse extends RAGIngestResponse {
  plugin_id?: string;
  fetched_items?: number;
  skipped_items?: number;
}

export interface KnowledgeRAGPluginSyncProps {
  isLive?: boolean;
  canManage?: boolean;
  initialPlugins?: PluginInfo[];
  onSynced?: (res: RAGPluginIngestResponse) => void | Promise<void>;
}

interface RawRAGSource {
  source_key?: string;
  title?: string;
  root_path?: string;
  authority?: number;
  trust?: string;
  include_globs?: string[];
  doc_count?: number;
  chunk_count?: number;
  embedded_count?: number;
  last_indexed_at?: string;
}

interface RawPluginIngestResponse {
  plugin_id?: string;
  source?: RawRAGSource;
  sources?: RawRAGSource[];
  indexed_docs?: number;
  indexed_chunks?: number;
  embedded_chunks?: number;
  skipped_unchanged?: number;
  fetched_items?: number;
  skipped_items?: number;
  mode?: string;
}

interface PluginSyncCopy {
  heading: string;
  pluginAria: string;
  prefixPlaceholder: string;
  prefixAria: string;
  maxItemsPlaceholder: string;
  maxItemsAria: string;
  syncBtn: string;
  syncingBtn: string;
  syncedToast: string;
  syncError: string;
  loadError: string;
  invalidMaxItems: string;
}

export const PLUGIN_SYNC_COPY: Record<Locale, PluginSyncCopy> = {
  en: {
    heading: "Plugin sources",
    pluginAria: "Source plugin",
    prefixPlaceholder: "URI prefix (optional)",
    prefixAria: "Plugin source URI prefix",
    maxItemsPlaceholder: "Max items",
    maxItemsAria: "Max plugin items",
    syncBtn: "Sync plugin",
    syncingBtn: "Syncing...",
    syncedToast: "Plugin “{plugin}” synced to RAG",
    syncError: "Failed to sync plugin into RAG",
    loadError: "Failed to load source plugins",
    invalidMaxItems: "Max items must be between 1 and 5000.",
  },
  ru: {
    heading: "Источники плагинов",
    pluginAria: "Плагин-источник",
    prefixPlaceholder: "Префикс URI (необязательно)",
    prefixAria: "Префикс URI источника плагина",
    maxItemsPlaceholder: "Лимит",
    maxItemsAria: "Максимум элементов плагина",
    syncBtn: "Синхронизировать",
    syncingBtn: "Синхронизация...",
    syncedToast: "Плагин «{plugin}» синхронизирован в RAG",
    syncError: "Не удалось синхронизировать плагин в RAG",
    loadError: "Не удалось загрузить плагины-источники",
    invalidMaxItems: "Лимит элементов должен быть от 1 до 5000.",
  },
  de: {
    heading: "Plugin-Quellen",
    pluginAria: "Quell-Plugin",
    prefixPlaceholder: "URI-Präfix (optional)",
    prefixAria: "URI-Präfix der Plugin-Quelle",
    maxItemsPlaceholder: "Max.",
    maxItemsAria: "Maximale Plugin-Elemente",
    syncBtn: "Synchronisieren",
    syncingBtn: "Synchronisiere...",
    syncedToast: "Plugin „{plugin}“ mit RAG synchronisiert",
    syncError: "Plugin konnte nicht mit RAG synchronisiert werden",
    loadError: "Quell-Plugins konnten nicht geladen werden",
    invalidMaxItems: "Max. Elemente muss zwischen 1 und 5000 liegen.",
  },
  es: {
    heading: "Fuentes de plugins",
    pluginAria: "Plugin de origen",
    prefixPlaceholder: "Prefijo URI (opcional)",
    prefixAria: "Prefijo URI de fuente del plugin",
    maxItemsPlaceholder: "Máx.",
    maxItemsAria: "Máximo de elementos del plugin",
    syncBtn: "Sincronizar",
    syncingBtn: "Sincronizando...",
    syncedToast: "Plugin “{plugin}” sincronizado en RAG",
    syncError: "Error al sincronizar el plugin en RAG",
    loadError: "Error al cargar los plugins de origen",
    invalidMaxItems: "El límite debe estar entre 1 y 5000.",
  },
  fr: {
    heading: "Sources des plugins",
    pluginAria: "Plugin source",
    prefixPlaceholder: "Préfixe URI (optionnel)",
    prefixAria: "Préfixe URI de la source du plugin",
    maxItemsPlaceholder: "Max.",
    maxItemsAria: "Nombre maximal d’éléments",
    syncBtn: "Synchroniser",
    syncingBtn: "Synchronisation...",
    syncedToast: "Plugin « {plugin} » synchronisé dans RAG",
    syncError: "Impossible de synchroniser le plugin dans RAG",
    loadError: "Impossible de charger les plugins sources",
    invalidMaxItems: "La limite doit être comprise entre 1 et 5000.",
  },
  ja: {
    heading: "プラグインソース",
    pluginAria: "ソースプラグイン",
    prefixPlaceholder: "URI プレフィックス（任意）",
    prefixAria: "プラグインソースの URI プレフィックス",
    maxItemsPlaceholder: "上限",
    maxItemsAria: "最大取得件数",
    syncBtn: "同期",
    syncingBtn: "同期中...",
    syncedToast: "プラグイン「{plugin}」を RAG に同期しました",
    syncError: "プラグインを RAG に同期できませんでした",
    loadError: "ソースプラグインを読み込めませんでした",
    invalidMaxItems: "最大件数は 1〜5000 の範囲で指定してください。",
  },
  ko: {
    heading: "플러그인 소스",
    pluginAria: "소스 플러그인",
    prefixPlaceholder: "URI 접두사 (선택)",
    prefixAria: "플러그인 소스 URI 접두사",
    maxItemsPlaceholder: "최대",
    maxItemsAria: "최대 항목 수",
    syncBtn: "동기화",
    syncingBtn: "동기화 중...",
    syncedToast: "플러그인 “{plugin}”을(를) RAG에 동기화했습니다",
    syncError: "플러그인을 RAG에 동기화하지 못했습니다",
    loadError: "소스 플러그인을 불러오지 못했습니다",
    invalidMaxItems: "최대 항목 수는 1~5000 사이여야 합니다.",
  },
  "pt-BR": {
    heading: "Fontes de plugins",
    pluginAria: "Plugin de origem",
    prefixPlaceholder: "Prefixo URI (opcional)",
    prefixAria: "Prefixo URI da fonte do plugin",
    maxItemsPlaceholder: "Máx.",
    maxItemsAria: "Máximo de itens do plugin",
    syncBtn: "Sincronizar",
    syncingBtn: "Sincronizando...",
    syncedToast: "Plugin “{plugin}” sincronizado no RAG",
    syncError: "Falha ao sincronizar o plugin no RAG",
    loadError: "Falha ao carregar plugins de origem",
    invalidMaxItems: "O limite deve estar entre 1 e 5000.",
  },
  "zh-CN": {
    heading: "插件知识源",
    pluginAria: "知识源插件",
    prefixPlaceholder: "URI 前缀（可选）",
    prefixAria: "插件知识源 URI 前缀",
    maxItemsPlaceholder: "上限",
    maxItemsAria: "最大条目数",
    syncBtn: "同步插件",
    syncingBtn: "同步中...",
    syncedToast: "插件“{plugin}”已同步至 RAG",
    syncError: "无法将插件同步至 RAG",
    loadError: "无法加载知识源插件",
    invalidMaxItems: "最大条目数必须在 1 到 5000 之间。",
  },
};

function toAuthority(value: number | undefined): RAGAuthority {
  return value === 1 || value === 2 || value === 3 || value === 4 ? value : 3;
}

function toTrust(value: string | undefined): RAGTrust {
  return value === "trusted" ? "trusted" : "untrusted";
}

function normalizePluginSource(raw: RawRAGSource | undefined): RAGSource | undefined {
  if (!raw?.source_key) return undefined;
  return {
    source_key: raw.source_key,
    title: raw.title ?? raw.source_key,
    root_path: raw.root_path ?? "",
    authority: toAuthority(raw.authority),
    trust: toTrust(raw.trust),
    include_globs: Array.isArray(raw.include_globs) ? raw.include_globs : undefined,
    doc_count: raw.doc_count ?? 0,
    chunk_count: raw.chunk_count ?? 0,
    embedded_count: raw.embedded_count ?? 0,
    last_indexed_at: raw.last_indexed_at,
  };
}

export function filterEnabledSourcePlugins(plugins: readonly PluginInfo[]): PluginInfo[] {
  return plugins.filter(
    (item) => item.enabled && item.capabilities.includes(SOURCE_PROVIDE_CAPABILITY),
  );
}

export async function fetchEnabledSourcePlugins(signal?: AbortSignal): Promise<PluginInfo[]> {
  try {
    const list = await fetchPlugins(signal);
    return filterEnabledSourcePlugins(list);
  } catch (err) {
    const status = getDeskApiError(err)?.status;
    if (status === 403 || status === 404) return [];
    throw err;
  }
}

export async function ingestRAGPlugin(
  payload: RAGPluginIngestPayload,
): Promise<RAGPluginIngestResponse> {
  const pluginId = payload.plugin_id.trim();
  if (!pluginId) {
    throw new Error("plugin_id is required");
  }
  const prefix = payload.prefix?.trim();
  const title = payload.title?.trim();
  const maxItems =
    typeof payload.max_items === "number" && Number.isFinite(payload.max_items) && payload.max_items > 0
      ? Math.trunc(payload.max_items)
      : undefined;

  const body: RAGPluginIngestPayload = {
    plugin_id: pluginId,
    ...(prefix ? { prefix } : {}),
    ...(maxItems !== undefined ? { max_items: maxItems } : {}),
    ...(title ? { title } : {}),
  };

  const data = await postDeskJson<RawPluginIngestResponse>("/api/rag/ingest/plugin", {
    method: "POST",
    json: body,
  });

  const source = normalizePluginSource(data?.source);
  const sources = Array.isArray(data?.sources)
    ? data.sources
        .map((item) => normalizePluginSource(item))
        .filter((item): item is RAGSource => item !== undefined)
    : undefined;

  return {
    plugin_id: data?.plugin_id ?? pluginId,
    indexed_docs: data?.indexed_docs,
    indexed_chunks: data?.indexed_chunks,
    embedded_chunks: data?.embedded_chunks,
    skipped_unchanged: data?.skipped_unchanged,
    fetched_items: data?.fetched_items,
    skipped_items: data?.skipped_items,
    mode: data?.mode,
    source,
    sources,
  };
}

function useRAGPluginSyncController({
  isLive, canManage, initialPlugins, copy, onSynced,
}: {
  isLive: boolean; canManage: boolean; initialPlugins?: PluginInfo[];
  copy: PluginSyncCopy; onSynced?: (res: RAGPluginIngestResponse) => void | Promise<void>;
}) {
  const [plugins, setPlugins] = React.useState<PluginInfo[]>(() =>
    initialPlugins ? filterEnabledSourcePlugins(initialPlugins) : [],
  );
  const [selectedId, setSelectedId] = React.useState<string>(
    () => (initialPlugins ? filterEnabledSourcePlugins(initialPlugins)[0]?.id ?? "" : ""),
  );
  const [prefix, setPrefix] = React.useState("");
  const [maxItemsInput, setMaxItemsInput] = React.useState("");
  const [syncing, setSyncing] = React.useState(false);

  React.useEffect(() => {
    if (!isLive || !canManage || initialPlugins !== undefined) return;
    const controller = new AbortController();
    void fetchEnabledSourcePlugins(controller.signal)
      .then((enabledList) => {
        if (controller.signal.aborted) return;
        setPlugins(enabledList);
        setSelectedId((prev) =>
          enabledList.some((p) => p.id === prev) ? prev : (enabledList[0]?.id ?? ""),
        );
      })
      .catch((err) => {
        if (controller.signal.aborted) return;
        toast.error(copy.loadError, { description: formatPluginApiError(err, copy.loadError) });
      });
    return () => controller.abort();
  }, [isLive, canManage, initialPlugins, copy.loadError]);

  const activePlugin = plugins.find((item) => item.id === selectedId) ?? plugins[0];

  const handleSubmit = async (event: React.FormEvent) => {
    event.preventDefault();
    if (!activePlugin || syncing) return;
    let maxItems: number | undefined;
    const trimmedMax = maxItemsInput.trim();
    if (trimmedMax) {
      const parsed = Number(trimmedMax);
      if (!Number.isInteger(parsed) || parsed < 1 || parsed > 5000) {
        toast.error(copy.invalidMaxItems);
        return;
      }
      maxItems = parsed;
    }
    setSyncing(true);
    try {
      const res = await ingestRAGPlugin({
        plugin_id: activePlugin.id,
        prefix: prefix.trim() || undefined,
        max_items: maxItems,
      });
      toast.success(copy.syncedToast.replace("{plugin}", activePlugin.display_name || activePlugin.id));
      await onSynced?.(res);
    } catch (err) {
      toast.error(copy.syncError, { description: formatPluginApiError(err, copy.syncError) });
    } finally {
      setSyncing(false);
    }
  };

  return { plugins, activePlugin, setSelectedId, prefix, setPrefix, maxItemsInput, setMaxItemsInput, syncing, handleSubmit };
}

export function KnowledgeRAGPluginSync({
  isLive = true,
  canManage = true,
  initialPlugins,
  onSynced,
}: KnowledgeRAGPluginSyncProps) {
  const [locale] = useLocale();
  const copy = PLUGIN_SYNC_COPY[locale];
  const ctrl = useRAGPluginSyncController({ isLive, canManage, initialPlugins, copy, onSynced });

  if (!canManage || !isLive || ctrl.plugins.length === 0 || !ctrl.activePlugin) {
    return null;
  }

  return (
    <form
      data-rag-plugin-sync="true"
      onSubmit={(e) => void ctrl.handleSubmit(e)}
      aria-busy={ctrl.syncing}
      className="space-y-2 rounded-xl border border-border-subtle bg-surface-subtle/50 p-3"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="inline-flex items-center gap-1.5 text-[11.5px] font-semibold text-foreground">
          <Plug className="size-3.5 text-l1-fg" />
          {copy.heading}
        </span>
        <div className="flex items-center gap-1.5">
          <Badge variant="neutral" mono>{SOURCE_PROVIDE_CAPABILITY}</Badge>
          <Badge variant="warning" data-rag-plugin-trust="untrusted">untrusted</Badge>
        </div>
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <select
          data-rag-plugin-select="true"
          aria-label={copy.pluginAria}
          value={ctrl.activePlugin.id}
          disabled={ctrl.syncing}
          onChange={(e) => ctrl.setSelectedId(e.target.value)}
          className={cn(selectCls, "min-w-44")}
        >
          {ctrl.plugins.map((plugin) => (
            <option key={plugin.id} value={plugin.id}>
              {plugin.display_name !== plugin.id ? `${plugin.display_name} (${plugin.id})` : plugin.id}
            </option>
          ))}
        </select>
        <Input
          data-rag-plugin-prefix="true"
          value={ctrl.prefix}
          disabled={ctrl.syncing}
          onInput={(e) => ctrl.setPrefix(e.currentTarget.value)}
          onChange={(e) => ctrl.setPrefix(e.target.value)}
          placeholder={copy.prefixPlaceholder}
          aria-label={copy.prefixAria}
          className="h-8 min-w-36 flex-1 font-mono text-[12px]"
        />
        <Input
          data-rag-plugin-max-items="true"
          type="number"
          min={1}
          max={5000}
          value={ctrl.maxItemsInput}
          disabled={ctrl.syncing}
          onInput={(e) => ctrl.setMaxItemsInput(e.currentTarget.value)}
          onChange={(e) => ctrl.setMaxItemsInput(e.target.value)}
          placeholder={copy.maxItemsPlaceholder}
          aria-label={copy.maxItemsAria}
          className="h-8 w-24 font-mono text-[12px]"
        />
        <Button type="submit" variant="outline" size="xs" data-rag-plugin-submit="true" disabled={ctrl.syncing}>
          <RefreshCw className={cn("size-3", ctrl.syncing && "animate-spin")} />
          {ctrl.syncing ? copy.syncingBtn : copy.syncBtn}
        </Button>
      </div>
    </form>
  );
}
