import * as React from "react";
import { useQueryClient } from "@tanstack/react-query";
import { BookOpen, Database, PanelLeftClose, X } from "lucide-react";
import { toast } from "sonner";
import {
  getGetContextZonesQueryKey,
  useGetContextZones,
  usePostContextZone,
} from "@/api/generated/desk";
import type { KnowledgeSpecDocument } from "@/api/generated/model";
import { Button } from "@/components/ui/button";
import { OverlayHeader } from "@/components/ui/overlay-shell";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
import { Tooltip } from "@/components/ui/tooltip";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import { KnowledgeAddZoneDialog } from "@/features/desk/knowledge-add-zone-dialog";
import {
  collectCatalogInvariants,
  useKnowledgeSpecs,
} from "@/features/desk/knowledge-invariants-section";
import { KnowledgeRAGSection } from "@/features/desk/knowledge-rag-section";
import { t, useT } from "@/lib/i18n";
import { normalizeShortcutKey } from "@/lib/keyboard";
import {
  KnowledgeCatalogTab,
  KnowledgeZonesTab,
  ZONE_META,
  type KnowledgeTab,
  type ZoneKind,
} from "@/features/desk/knowledge-sheet-sections";

export type KnowledgeSheetTab = KnowledgeTab | "rag";

function normalizePrimaryTab(
  mode?: KnowledgeSheetTab | "search",
): KnowledgeTab {
  return mode === "zones" ? "zones" : "catalog";
}

function KnowledgeIndexStatusButton({
  indexOpen,
  onToggleIndex,
}: {
  indexOpen: boolean;
  onToggleIndex: () => void;
}) {
  const tr = useT();
  return (
    <Tooltip content={tr("knowledge.indexStatusTooltip")}>
      <Button
        type="button"
        variant={indexOpen ? "secondary" : "outline"}
        size="xs"
        data-knowledge-index-toggle="true"
        aria-pressed={indexOpen}
        aria-label={tr("knowledge.indexStatusAria")}
        onClick={onToggleIndex}
      >
        <Database className="size-3 opacity-80" />
        <span>{tr("knowledge.indexStatus")}</span>
      </Button>
    </Tooltip>
  );
}

function KnowledgeSheetHeader({
  docsCount,
  isOverlay,
  tab,
  indexOpen,
  onTabChange,
  onToggleIndex,
  onFoldSheet,
  onCloseSheet,
}: {
  docsCount: number;
  isOverlay: boolean;
  tab: KnowledgeTab;
  indexOpen: boolean;
  onTabChange: (next: KnowledgeTab) => void;
  onToggleIndex: () => void;
  onFoldSheet?: () => void;
  onCloseSheet: () => void;
}) {
  const tr = useT();
  const tabsNode = (
    <SegmentedTrack role="tablist" aria-label={tr("knowledge.sectionsAria")}>
      {(
        [
          { id: "catalog", label: tr("knowledge.catalog") },
          { id: "zones", label: tr("knowledge.zones") },
        ] as const
      ).map((item) => {
        const isActive = !indexOpen && tab === item.id;
        return (
          <SegmentedItem
            key={item.id}
            active={isActive}
            role="tab"
            aria-selected={isActive}
            onClick={() => onTabChange(item.id)}
          >
            {item.label}
          </SegmentedItem>
        );
      })}
    </SegmentedTrack>
  );

  const indexStatusButton = (
    <KnowledgeIndexStatusButton indexOpen={indexOpen} onToggleIndex={onToggleIndex} />
  );

  if (isOverlay) {
    return (
      <OverlayHeader
        icon={<BookOpen className="size-4 text-l1-fg" />}
        title={tr("knowledge.title")}
        meta={<span className="font-mono text-[11px] text-muted-foreground">{docsCount}</span>}
        hint={tr("knowledge.hintClickDoc")}
        tabs={tabsNode}
        actions={indexStatusButton}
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

      <div className="flex items-center gap-1.5 shrink-0">
        {tabsNode}
        {indexStatusButton}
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
  openDocIds: string[];
  onOpenDoc: (docQuery: string) => void;
  onOpenFile?: (filePath: string) => void;
  onFoldSheet?: () => void;
  onCloseSheet: () => void;
  layout?: "sheet" | "overlay";
}

/**
 * Single-column Knowledge Navigator sheet designed natively for Sliding Panes:
 * clicking any Spec, ADR, or C4 map glides its DocSheet open right beside this sheet.
 */
export function KnowledgeNavigatorSheet({
  docs,
  specs,
  isLive,
  initialMode = "catalog",
  openDocIds,
  onOpenDoc,
  onOpenFile,
  onFoldSheet,
  onCloseSheet,
  layout = "sheet",
}: KnowledgeNavigatorSheetProps) {
  const [tab, setTab] = React.useState<KnowledgeTab>(() =>
    normalizePrimaryTab(initialMode),
  );
  const [indexOpen, setIndexOpen] = React.useState(initialMode === "rag");
  const [filter, setFilter] = React.useState("");
  const [zoneKind, setZoneKind] = React.useState<ZoneKind>("private");
  const searchInputRef = React.useRef<HTMLInputElement>(null);

  React.useEffect(() => {
    setTab(normalizePrimaryTab(initialMode));
    setIndexOpen(initialMode === "rag");
  }, [initialMode]);

  const handleSelectTab = React.useCallback((next: KnowledgeTab) => {
    setTab(next);
    setIndexOpen(false);
  }, []);

  const zonesQuery = useGetContextZones(
    { zone: zoneKind },
    { query: { enabled: isLive && !indexOpen && tab === "zones", retry: false } },
  );
  const upsertZone = usePostContextZone();
  const draft = useKnowledgeZoneDraft(isLive, zoneKind, upsertZone);
  useKnowledgeSearchFocusHotkey(!draft.addZoneOpen && !indexOpen && tab === "catalog", searchInputRef);

  const resolvedSpecs = useKnowledgeSpecs(specs, isLive);

  const filteredDocs = React.useMemo(() => {
    const q = filter.trim().toLowerCase();
    if (!q) return docs;
    return docs.filter((d) =>
      `${d.code} ${d.title} ${d.summary}`.toLowerCase().includes(q),
    );
  }, [docs, filter]);

  const filteredInvariants = React.useMemo(
    () => collectCatalogInvariants(resolvedSpecs, filter),
    [resolvedSpecs, filter],
  );

  const isOverlay = layout === "overlay";

  return (
    <div className="flex h-full min-h-0 flex-col overflow-hidden">
      <KnowledgeSheetHeader
        docsCount={docs.length}
        isOverlay={isOverlay}
        tab={tab}
        indexOpen={indexOpen}
        onTabChange={handleSelectTab}
        onToggleIndex={() => setIndexOpen((v) => !v)}
        onFoldSheet={onFoldSheet}
        onCloseSheet={onCloseSheet}
      />
      {!indexOpen && tab === "catalog" && (
        <KnowledgeCatalogTab
          filteredDocs={filteredDocs}
          invariants={filteredInvariants}
          openDocIds={openDocIds}
          filter={filter}
          isOverlay={isOverlay}
          searchInputRef={searchInputRef}
          onFilterChange={setFilter}
          onOpenDoc={onOpenDoc}
          onOpenFile={onOpenFile}
          onCloseOverlay={isOverlay ? onCloseSheet : undefined}
        />
      )}
      {!indexOpen && tab === "zones" && (
        <KnowledgeZonesTab
          zoneKind={zoneKind}
          zoneRecords={zonesQuery.data?.records ?? []}
          isOverlay={isOverlay}
          onZoneKindChange={setZoneKind}
          onOpenAddDialog={() => draft.setAddZoneOpen(true)}
        />
      )}
      {indexOpen && (
        <div
          data-knowledge-index-panel="true"
          className="flex min-h-0 flex-1 flex-col overflow-hidden"
        >
          <KnowledgeRAGSection isLive={isLive} isOverlay={isOverlay} />
        </div>
      )}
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
