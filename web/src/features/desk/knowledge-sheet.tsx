import * as React from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { debounce } from "es-toolkit";
import { BookOpen, PanelLeftClose, Search, X } from "lucide-react";
import { toast } from "sonner";
import { useServerCapabilitiesSnapshot } from "@/api/desk/capabilities";
import { getRAGSearch } from "@/api/desk/rag";
import {
  getGetContextZonesQueryKey,
  useGetContextZones,
  usePostContextZone,
} from "@/api/generated/desk";
import type { KnowledgeSpecDocument } from "@/api/generated/model";
import { Button } from "@/components/ui/button";
import { EmptyState } from "@/components/ui/empty-state";
import { OverlayHeader } from "@/components/ui/overlay-shell";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
import { Tooltip } from "@/components/ui/tooltip";
import { VernierURIBadge } from "@/components/ui/vernier-uri-badge";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import { KnowledgeAddZoneDialog } from "@/features/desk/knowledge-add-zone-dialog";
import {
  collectCatalogInvariants,
  useKnowledgeSpecs,
} from "@/features/desk/knowledge-invariants-section";
import { KnowledgeRAGSearchResults, KnowledgeRAGSection } from "@/features/desk/knowledge-rag-section";
import { KnowledgeDropHighlight, KnowledgeIngestControls, useKnowledgeIngest } from "@/features/desk/knowledge-unified-dropzone";
import { ragResourceFromUri } from "@/features/desk/rag-search-hit-card";
import { cn } from "@/lib/cn";
import { type Locale, t, useLocale, useT } from "@/lib/i18n";
import { normalizeShortcutKey } from "@/lib/keyboard";
import { ScrollFade } from "@/lib/use-scroll-fade";
import { findKnowledgeDoc } from "@/features/desk/sliding/desk-sheets";
import {
  filterKnowledgeDocuments,
  filterKnowledgeZones,
  KnowledgeCatalogResults,
  KnowledgeCatalogSearchBar,
  KnowledgeCatalogTab,
  KnowledgeZoneRecordCard,
  KnowledgeZonesTab,
  ZONE_META,
  type KnowledgeTab,
  type ZoneKind,
} from "@/features/desk/knowledge-sheet-sections";

export type KnowledgeSheetTab = KnowledgeTab;

function ragDocQuery(uri: string, docs: KnowledgeDoc[]): string {
  if (uri === uri.toLowerCase() && !findKnowledgeDoc(docs, uri)) return uri;
  // Escape every byte to avoid fuzzy catalog matches and case-insensitive sheet IDs.
  // The leading slash keeps the query out of the catalog's keyword lookup.
  const bytes = new TextEncoder().encode(uri);
  return `/${Array.from(bytes, (byte) => `%${byte.toString(16).padStart(2, "0")}`).join("")}`;
}

function normalizePrimaryTab(mode?: KnowledgeSheetTab | "search"): KnowledgeTab {
  return mode && mode !== "search" ? mode : "catalog";
}

const RAG_SEARCH_KEY = ["/api/rag/search"] as const;

const KNOWLEDGE_LABELS = {
  en: { join: " and ", zones: "Zones", search: "Search documents, zones and RAG" },
  ru: { join: " и ", zones: "Зоны", search: "Поиск по документам, зонам и RAG" },
  de: { join: " und ", zones: "Zonen", search: "Dokumente, Zonen und RAG durchsuchen" },
  es: { join: " y ", zones: "Zonas", search: "Buscar en documentos, zonas y RAG" },
  fr: { join: " et ", zones: "Zones", search: "Rechercher dans les documents, les zones et le RAG" },
  ja: { join: "と", zones: "ゾーン", search: "ドキュメント、ゾーン、RAGを検索" },
  ko: { join: " 및 ", zones: "영역", search: "문서, 영역 및 RAG 검색" },
  "pt-BR": { join: " e ", zones: "Zonas", search: "Pesquisar documentos, zonas e RAG" },
  "zh-CN": { join: "和", zones: "分区", search: "搜索文档、分区和 RAG" },
} satisfies Record<Locale, { join: string; zones: string; search: string }>;

function useKnowledgeLabels() {
  const [locale] = useLocale();
  const tr = useT();
  const { join, zones, search } = KNOWLEDGE_LABELS[locale];
  return { catalog: `${tr("knowledge.catalog")}${join}C4`, rag: `${tr("rag.sourcesHeading")}${join}RAG`, zones, search };
}

function KnowledgeSheetTabs({ id, tab, onTabChange }: {
  id: string; tab: KnowledgeTab; onTabChange: (tab: KnowledgeTab) => void;
}) {
  const tr = useT();
  const labels = useKnowledgeLabels();
  const tabs = ["catalog", "rag", "zones"] as const;
  const onKeyDown = (event: React.KeyboardEvent<HTMLDivElement>) => {
    const current = tabs.indexOf(tab);
    const next = {
      ArrowLeft: (current + tabs.length - 1) % tabs.length,
      ArrowRight: (current + 1) % tabs.length,
      Home: 0,
      End: tabs.length - 1,
    }[event.key];
    if (typeof next !== "number") return;
    event.preventDefault();
    event.stopPropagation();
    onTabChange(tabs[next]);
    event.currentTarget.querySelectorAll<HTMLButtonElement>('[role="tab"]')[next]?.focus();
  };
  return (
    <SegmentedTrack role="tablist" aria-label={tr("knowledge.sectionsAria")}
      className="max-w-full" onKeyDown={onKeyDown}>
      {tabs.map((item) => (
        <SegmentedItem
          key={item}
          id={`${id}-${item}`}
          className="whitespace-nowrap px-2.5"
          active={tab === item}
          role="tab"
          tabIndex={tab === item ? 0 : -1}
          aria-selected={tab === item}
          aria-controls={`${id}-panel`}
          data-knowledge-index-toggle={item === "rag" ? "true" : undefined}
          title={item === "zones" ? tr("knowledge.zones") : undefined}
          onClick={() => onTabChange(item)}
        >
          {labels[item]}
        </SegmentedItem>
      ))}
    </SegmentedTrack>
  );
}

function KnowledgeSheetHeader({
  docsCount,
  isOverlay,
  tab,
  tabsId,
  onTabChange,
  onFoldSheet,
  onCloseSheet,
}: {
  docsCount: number;
  isOverlay: boolean;
  tab: KnowledgeTab;
  tabsId: string;
  onTabChange: (next: KnowledgeTab) => void;
  onFoldSheet?: () => void;
  onCloseSheet: () => void;
}) {
  const tr = useT();
  const tabsNode = <KnowledgeSheetTabs id={tabsId} tab={tab} onTabChange={onTabChange} />;

  if (isOverlay) {
    return (
      <OverlayHeader
        icon={<BookOpen className="size-4 text-l1-fg" />}
        title={tr("knowledge.title")}
        meta={<span className="font-mono text-[11px] text-muted-foreground">{docsCount}</span>}
        hint={tr("knowledge.hintClickDoc")}
        tabs={tabsNode}
        onClose={onCloseSheet}
      />
    );
  }

  return (
    <header className="shrink-0 flex flex-wrap items-center justify-between gap-2 gap-y-1.5 min-h-11 border-b border-border-subtle px-5 py-1.5">
      <div className="flex items-center gap-2 min-w-0">
        <BookOpen className="size-4 text-l1-fg shrink-0" />
        <span className="text-[14px] font-semibold text-foreground">{tr("knowledge.title")}</span>
        <span className="font-mono text-[11px] text-muted-foreground">{docsCount}</span>
      </div>

      <div className="flex min-w-0 max-w-full flex-wrap items-center gap-1.5">
        {tabsNode}
        {onFoldSheet && (
          <Tooltip content={tr("common.foldSheetTooltip")}>
            <Button
              variant="ghost"
              size="icon-sm"
              data-fold-trigger="true"
              aria-label={tr("common.foldSheetAria")}
              onMouseDown={(e) => e.stopPropagation()}
              onClick={(e) => {
                e.stopPropagation();
                onFoldSheet();
              }}
            >
              <PanelLeftClose className="size-3.5" />
            </Button>
          </Tooltip>
        )}
        <Tooltip content={tr("common.closeSheetTooltip")}>
          <Button
            variant="ghost"
            size="icon-sm"
            data-sheet-close="true"
            aria-label={tr("nav.closeSheet")}
            onMouseDown={(e) => e.stopPropagation()}
            onClick={(e) => {
              e.stopPropagation();
              onCloseSheet();
            }}
          >
            <X className="size-3.5" />
          </Button>
        </Tooltip>
      </div>
    </header>
  );
}

function useKnowledgeZoneDraft(
  isLive: boolean,
  zoneKind: ZoneKind,
  upsertZone: ReturnType<typeof usePostContextZone>,
) {
  const queryClient = useQueryClient();
  const [addZoneOpen, setAddZoneOpen] = React.useState(false);
  const [newZoneTitle, setNewZoneTitle] = React.useState("");
  const [newZoneBody, setNewZoneBody] = React.useState("");
  const [newZoneSource, setNewZoneSource] = React.useState("");

  const resetDraft = () => {
    setAddZoneOpen(false);
    setNewZoneTitle("");
    setNewZoneBody("");
    setNewZoneSource("");
  };

  const handleSaveZone = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!newZoneTitle.trim() || !newZoneBody.trim()) return;
    const zoneLabel = ZONE_META[zoneKind].label;
    const sourceTrimmed = newZoneSource.trim();
    if (!isLive) {
      toast.success(t("knowledge.zoneSavedDemo", { title: newZoneTitle, label: zoneLabel }));
      resetDraft();
      return;
    }
    try {
      await upsertZone.mutateAsync({
        data: {
          zone: zoneKind,
          entity_type: "note",
          entity_key: `note-${Date.now()}`,
          title: newZoneTitle.trim(),
          body: newZoneBody.trim(),
          ...(sourceTrimmed ? { metadata: { source: sourceTrimmed } } : {}),
        },
      });
      queryClient.invalidateQueries({ queryKey: getGetContextZonesQueryKey() });
      toast.success(t("knowledge.zoneSaved", { label: zoneLabel }));
      resetDraft();
    } catch (err) {
      toast.error(t("knowledge.zoneSaveError"), {
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  return {
    addZoneOpen,
    setAddZoneOpen,
    newZoneTitle,
    setNewZoneTitle,
    newZoneBody,
    setNewZoneBody,
    newZoneSource,
    setNewZoneSource,
    handleSaveZone,
  };
}

function useKnowledgeSearchFocusHotkey(
  enabled: boolean,
  searchInputRef: React.RefObject<HTMLInputElement | null>,
) {
  React.useEffect(() => {
    if (!enabled || typeof window === "undefined") return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.isComposing || event.repeat) return;
      if (event.metaKey || event.ctrlKey || event.altKey) return;
      const target = event.target as HTMLElement | null;
      if (
        target &&
        (target.tagName === "INPUT" ||
          target.tagName === "TEXTAREA" ||
          target.tagName === "SELECT" ||
          target.isContentEditable)
      ) {
        return;
      }
      if (typeof document !== "undefined" && typeof document.querySelector === "function") {
        if (document.querySelector('[data-slot="dialog-content"], [data-popup-open], [role="menu"]')) return;
      }
      if (normalizeShortcutKey(event) !== "/") return;
      const input = searchInputRef.current;
      if (!input) return;
      event.preventDefault();
      event.stopPropagation();
      input.focus();
    };
    window.addEventListener("keydown", onKeyDown, true);
    return () => window.removeEventListener("keydown", onKeyDown, true);
  }, [enabled, searchInputRef]);
}

export interface KnowledgeNavigatorSheetProps {
  docs: KnowledgeDoc[];
  specs?: readonly KnowledgeSpecDocument[] | null;
  isLive: boolean;
  initialMode?: KnowledgeSheetTab | "search";
  controlledTab?: KnowledgeSheetTab;
  onTabChange?: (next: KnowledgeSheetTab) => void;
  hideHeader?: boolean;
  openDocIds: string[];
  onOpenDoc: (docQuery: string) => void;
  onOpenFile?: (filePath: string) => void;
  onFoldSheet?: () => void;
  onCloseSheet: () => void;
  layout?: "sheet" | "overlay";
}

function KnowledgeSearchResults({ query, isLive, catalog, onOpenRAGDoc }: {
  query: string; isLive: boolean; catalog: Omit<React.ComponentProps<typeof KnowledgeCatalogResults>, "invariants">;
  onOpenRAGDoc: (uri: string) => void;
}) {
  const tr = useT();
  const labels = useKnowledgeLabels();
  const [debounced, setDebounced] = React.useState("");
  const scheduleDebounced = React.useMemo(
    () => debounce((next: string) => setDebounced(next), 250),
    [],
  );
  React.useEffect(() => {
    scheduleDebounced(query);
    return () => scheduleDebounced.cancel();
  }, [query, scheduleDebounced]);
  const zones = useGetContextZones(undefined, { query: { enabled: isLive, retry: false } });
  const rag = useQuery({
    queryKey: [...RAG_SEARCH_KEY, debounced],
    queryFn: () => getRAGSearch({ q: debounced }),
    enabled: isLive && debounced === query,
    retry: false,
  });
  const zoneMatches = filterKnowledgeZones(zones.data?.records ?? [], query);
  const docsMatch = catalog.filteredDocs.length > 0;
  const ragReady = debounced === query;
  const ragResult = ragReady ? rag.data : undefined;
  const loading = isLive && (zones.isPending || !ragReady || rag.isPending);
  const ragError = ragReady && rag.isError;
  const failed = isLive && (zones.isError || ragError);
  const hasMatches = docsMatch || zoneMatches.length > 0 || Boolean(ragResult?.hits.length);

  return (
    <ScrollFade className={cn(
      "min-h-0 flex-1 space-y-4 overflow-y-auto",
      catalog.isOverlay ? "bg-canvas/35 p-4 sm:p-5 pb-8" : "px-4 py-3 pb-5",
    )}>
      <div role="region" aria-label={labels.search} data-knowledge-search-results="true" className="space-y-4">
        {docsMatch && <KnowledgeCatalogResults {...catalog} showSource />}
        {zoneMatches.length > 0 && (
          <section className="space-y-2">
            <h3 className="flex items-center justify-between px-0.5 text-[10.5px] font-semibold uppercase tracking-wider text-muted-foreground">
              <span>{labels.zones}</span>
              <span className="font-mono">{zoneMatches.length}</span>
            </h3>
            <div className={cn(catalog.isOverlay ? "grid grid-cols-1 gap-2 md:grid-cols-2" : "space-y-1.5")}>
              {zoneMatches.map((rec) => <KnowledgeZoneRecordCard key={rec.id} rec={rec} showSource />)}
            </div>
          </section>
        )}
        {Boolean(ragResult?.hits.length) && ragResult && (
          <section className="space-y-2">
            <h3 className="flex items-center justify-between px-0.5 text-[10.5px] font-semibold uppercase tracking-wider text-muted-foreground">
              <span>RAG</span>
              <span className="font-mono">{ragResult.hits.length}</span>
            </h3>
            <KnowledgeRAGSearchResults
              key={query}
              result={ragResult}
              isOverlay={catalog.isOverlay}
              onOpenDoc={onOpenRAGDoc}
            />
          </section>
        )}
        {loading && <p role="status" className="text-xs text-muted-foreground">{tr("common.loading")}</p>}
        {failed && <p role="alert" className="text-xs text-muted-foreground">{tr("rag.searchError")}</p>}
        {!hasMatches && !loading && !failed && (
          <EmptyState data-knowledge-catalog-empty="true" icon={<Search className="size-5 opacity-60" />}
            title={tr("stream.noMatches")} description={query} />
        )}
      </div>
    </ScrollFade>
  );
}

/** Knowledge Navigator for sliding panes and overlays. */
export function KnowledgeNavigatorSheet({
  docs, specs, isLive, initialMode = "catalog", controlledTab, onTabChange, hideHeader = false,
  openDocIds, onOpenDoc, onOpenFile, onFoldSheet, onCloseSheet, layout = "sheet",
}: KnowledgeNavigatorSheetProps) {
  const [localTab, setLocalTab] = React.useState(() => normalizePrimaryTab(controlledTab ?? initialMode));
  const tab = controlledTab ?? localTab;
  const [filter, setFilter] = React.useState("");
  const [zoneKind, setZoneKind] = React.useState<ZoneKind>("private");
  const [sourceRevision, bumpSourceRevision] = React.useReducer((revision: number) => revision + 1, 0);
  const tabsId = React.useId();
  const searchInputRef = React.useRef<HTMLInputElement>(null);
  const labels = useKnowledgeLabels();
  const queryClient = useQueryClient();
  const capabilities = useServerCapabilitiesSnapshot();
  const canManage = capabilities.can_admin && capabilities.can_manage_rag;
  const localTools = capabilities.local_workspace_tools;
  const onImported = React.useCallback(() => {
    bumpSourceRevision();
    void queryClient.invalidateQueries({ queryKey: RAG_SEARCH_KEY });
  }, [queryClient]);
  const ingest = useKnowledgeIngest(isLive && canManage, localTools, onImported);
  const activeQuery = filter.trim();
  const resource = ragResourceFromUri(activeQuery);
  const onOpenRAGDoc = (uri: string) => onOpenDoc(ragDocQuery(uri, docs));
  const isOverlay = layout === "overlay";

  React.useEffect(() => {
    setLocalTab(normalizePrimaryTab(controlledTab ?? initialMode));
    setFilter("");
  }, [initialMode, controlledTab]);

  const zonesQuery = useGetContextZones(
    { zone: zoneKind },
    { query: { enabled: isLive && tab === "zones" && !activeQuery, retry: false } },
  );
  const upsertZone = usePostContextZone();
  const draft = useKnowledgeZoneDraft(isLive, zoneKind, upsertZone);
  useKnowledgeSearchFocusHotkey(!draft.addZoneOpen, searchInputRef);
  const resolvedSpecs = useKnowledgeSpecs(specs, isLive);
  const filteredDocs = React.useMemo(
    () => activeQuery ? filterKnowledgeDocuments(docs, activeQuery) : docs,
    [docs, activeQuery],
  );
  const invariants = React.useMemo(
    () => collectCatalogInvariants(resolvedSpecs),
    [resolvedSpecs],
  );
  const searchCatalog = {
    filteredDocs, openDocIds, isOverlay, onOpenDoc, onOpenFile,
    onCloseOverlay: isOverlay ? onCloseSheet : undefined,
  };
  const catalog = { ...searchCatalog, invariants };

  return (
    <div ref={ingest.rootRef} {...ingest.dropHandlers}
      className="relative flex h-full min-h-0 flex-1 flex-col overflow-hidden">
      {!hideHeader && (
        <KnowledgeSheetHeader
          docsCount={docs.length} isOverlay={isOverlay} tab={tab} tabsId={tabsId}
          onTabChange={(next) => {
            if (controlledTab === undefined) setLocalTab(next);
            onTabChange?.(next);
            setFilter("");
          }}
          onFoldSheet={onFoldSheet} onCloseSheet={onCloseSheet}
        />
      )}
      <KnowledgeCatalogSearchBar filter={filter} isOverlay={isOverlay} searchInputRef={searchInputRef}
        onFilterChange={setFilter} placeholder={labels.search} />
      <div id={`${tabsId}-panel`} className="flex min-h-0 flex-1 flex-col overflow-hidden"
        role={activeQuery || hideHeader ? undefined : "tabpanel"} aria-labelledby={activeQuery || hideHeader ? undefined : `${tabsId}-${tab}`}
        data-knowledge-index-panel={!activeQuery && tab === "rag" ? "true" : undefined}>
        {resource ? (
          <div className={isOverlay ? "px-1 py-1" : "px-4 py-3"}>
            <VernierURIBadge resource={resource} />
          </div>
        ) : activeQuery ? (
          <KnowledgeSearchResults query={activeQuery} isLive={isLive} catalog={searchCatalog} onOpenRAGDoc={onOpenRAGDoc} />
        ) : (
          <>
            {tab === "catalog" && <KnowledgeCatalogTab {...catalog} filter="" onFilterChange={setFilter} showSearch={false} />}
            {tab === "zones" && (
              <KnowledgeZonesTab
                zoneKind={zoneKind} zoneRecords={zonesQuery.data?.records ?? []} isOverlay={isOverlay}
                onZoneKindChange={setZoneKind} onOpenAddDialog={() => draft.setAddZoneOpen(true)}
              />
            )}
            {tab === "rag" && (
              <KnowledgeRAGSection isLive={isLive} isOverlay={isOverlay} showSearch={false}
                onOpenDoc={onOpenRAGDoc}
                sourceRevision={sourceRevision} ingest={<KnowledgeIngestControls ingest={ingest} localTools={localTools} />} />
            )}
          </>
        )}
      </div>
      <KnowledgeDropHighlight ingest={ingest} />
      <KnowledgeAddZoneDialog
        open={draft.addZoneOpen}
        onOpenChange={draft.setAddZoneOpen}
        zoneLabel={ZONE_META[zoneKind].label}
        zoneHint={ZONE_META[zoneKind].hint}
        title={draft.newZoneTitle}
        body={draft.newZoneBody}
        source={draft.newZoneSource}
        isPending={upsertZone.isPending}
        onTitleChange={draft.setNewZoneTitle}
        onBodyChange={draft.setNewZoneBody}
        onSourceChange={draft.setNewZoneSource}
        onSubmit={draft.handleSaveZone}
      />
    </div>
  );
}
