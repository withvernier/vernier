import * as React from "react";
import { useQueryClient } from "@tanstack/react-query";
import { BookOpen, PanelLeftClose, X } from "lucide-react";
import { toast } from "sonner";
import {
  getGetContextZonesQueryKey,
  useGetContextZones,
  usePostContextZone,
  usePostSearch,
} from "@/api/generated/desk";
import { Button } from "@/components/ui/button";
import { OverlayHeader } from "@/components/ui/overlay-shell";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
import { Tooltip } from "@/components/ui/tooltip";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import { KnowledgeAddZoneDialog } from "@/features/desk/knowledge-add-zone-dialog";
import { KnowledgeRAGSection } from "@/features/desk/knowledge-rag-section";
import { t, useT } from "@/lib/i18n";
import {
  KnowledgeCatalogTab,
  KnowledgeSearchTab,
  KnowledgeZonesTab,
  searchModeLabel,
  shortCommitSha,
  ZONE_META,
  type KnowledgeTab,
  type ZoneKind,
} from "@/features/desk/knowledge-sheet-sections";

export type KnowledgeSheetTab = KnowledgeTab | "rag";

function KnowledgeSheetHeader({
  docsCount,
  isOverlay,
  tab,
  onTabChange,
  onFoldSheet,
  onCloseSheet,
}: {
  docsCount: number;
  isOverlay: boolean;
  tab: KnowledgeSheetTab;
  onTabChange: (next: KnowledgeSheetTab) => void;
  onFoldSheet?: () => void;
  onCloseSheet: () => void;
}) {
  const tr = useT();
  const tabsNode = (
    <SegmentedTrack role="tablist" aria-label={tr("knowledge.sectionsAria")}>
      {(
        [
          { id: "catalog", label: tr("knowledge.catalog") },
          { id: "search", label: tr("nav.search") },
          { id: "zones", label: tr("knowledge.zones") },
          { id: "rag", label: "RAG" },
        ] as const
      ).map((item) => (
        <SegmentedItem
          key={item.id}
          active={tab === item.id}
          role="tab"
          aria-selected={tab === item.id}
          onClick={() => onTabChange(item.id)}
        >
          {item.label}
        </SegmentedItem>
      ))}
    </SegmentedTrack>
  );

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
    <header className="shrink-0 flex flex-wrap items-center justify-between gap-2 gap-y-1.5 min-h-[48px] border-b border-border-subtle px-4 py-1.5">
      <div className="flex items-center gap-2 min-w-0">
        <BookOpen className="size-4 text-l1-fg shrink-0" />
        <span className="text-[14px] font-semibold text-foreground">{tr("knowledge.title")}</span>
        <span className="font-mono text-[11px] text-muted-foreground">{docsCount}</span>
      </div>

      <div className="flex items-center gap-1.5 shrink-0">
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

export interface KnowledgeNavigatorSheetProps {
  docs: KnowledgeDoc[];
  isLive: boolean;
  initialMode?: KnowledgeSheetTab;
  openDocIds: string[];
  onOpenDoc: (docQuery: string) => void;
  onFoldSheet?: () => void;
  onCloseSheet: () => void;
  layout?: "sheet" | "overlay";
}

/**
 * Single-column Knowledge Navigator sheet designed natively for Sliding Panes:
 * clicking any Spec, ADR, C4 map, or Search result glides its DocSheet open right beside this sheet!
 */
export function KnowledgeNavigatorSheet({
  docs,
  isLive,
  initialMode = "catalog",
  openDocIds,
  onOpenDoc,
  onFoldSheet,
  onCloseSheet,
  layout = "sheet",
}: KnowledgeNavigatorSheetProps) {
  const [tab, setTab] = React.useState<KnowledgeSheetTab>(initialMode);
  const [filter, setFilter] = React.useState("");
  const [searchQuery, setSearchQuery] = React.useState("");
  const [zoneKind, setZoneKind] = React.useState<ZoneKind>("private");

  React.useEffect(() => {
    setTab(initialMode);
  }, [initialMode]);

  const searchMutation = usePostSearch();
  const zonesQuery = useGetContextZones(
    { zone: zoneKind },
    { query: { enabled: isLive && tab === "zones", retry: false } },
  );
  const upsertZone = usePostContextZone();
  const draft = useKnowledgeZoneDraft(isLive, zoneKind, upsertZone);

  const filteredDocs = React.useMemo(() => {
    const q = filter.trim().toLowerCase();
    if (!q) return docs;
    return docs.filter((d) =>
      `${d.code} ${d.title} ${d.summary}`.toLowerCase().includes(q),
    );
  }, [docs, filter]);

  const handleSemanticSearch = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!searchQuery.trim()) return;
    if (!isLive) {
      toast.info(t("knowledge.searchOfflineToast"));
      return;
    }
    try {
      await searchMutation.mutateAsync({ data: { query: searchQuery.trim() } });
    } catch (err) {
      toast.error(t("knowledge.searchErrorToast"), {
        description: err instanceof Error ? err.message : String(err),
      });
    }
  };

  const isOverlay = layout === "overlay";

  return (
    <div className="flex h-full min-h-0 flex-col overflow-hidden">
      <KnowledgeSheetHeader
        docsCount={docs.length}
        isOverlay={isOverlay}
        tab={tab}
        onTabChange={setTab}
        onFoldSheet={onFoldSheet}
        onCloseSheet={onCloseSheet}
      />
      {tab === "catalog" && (
        <KnowledgeCatalogTab
          filteredDocs={filteredDocs}
          openDocIds={openDocIds}
          filter={filter}
          isOverlay={isOverlay}
          onFilterChange={setFilter}
          onOpenDoc={onOpenDoc}
        />
      )}
      {tab === "search" && (
        <KnowledgeSearchTab
          searchQuery={searchQuery}
          isPending={searchMutation.isPending}
          isOverlay={isOverlay}
          hasSearchData={Boolean(searchMutation.data)}
          searchModeRaw={searchMutation.data?.mode}
          activeSearchMode={searchModeLabel(searchMutation.data?.mode)}
          searchRefSha={shortCommitSha(searchMutation.data?.git_ref?.sha)}
          degraded={searchMutation.data?.degraded}
          limitation={searchMutation.data?.limitation}
          searchHits={searchMutation.data?.hits ?? []}
          onSearchQueryChange={setSearchQuery}
          onSubmit={handleSemanticSearch}
          onOpenDoc={onOpenDoc}
        />
      )}
      {tab === "zones" && (
        <KnowledgeZonesTab
          zoneKind={zoneKind}
          zoneRecords={zonesQuery.data?.records ?? []}
          isOverlay={isOverlay}
          onZoneKindChange={setZoneKind}
          onOpenAddDialog={() => draft.setAddZoneOpen(true)}
        />
      )}
      {tab === "rag" && <KnowledgeRAGSection isLive={isLive} isOverlay={isOverlay} />}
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
