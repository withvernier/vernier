import * as React from "react";
import { Loader2, Search, X } from "lucide-react";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Kbd } from "@/components/ui/kbd";
import {
  SEARCH_FILTERS,
  type SearchFilter,
  type UniversalSearchActionInput,
  type UniversalSearchBridge,
  type UniversalSearchItem,
} from "@/features/search/types";
import { getUniversalSearchBridge } from "@/features/search/universal-search-bridge";
import {
  ASK_ROW_ID,
  buildDisplaySections,
  UniversalSearchResultsList,
} from "@/features/search/universal-search-list";
import {
  mergeUniversalResults,
  parseSearchInput,
  stripLeadingSearchPrefix,
} from "@/features/search/universal-search-merge";
import { UniversalSearchPreview } from "@/features/search/universal-search-preview";
import { useUniversalSearch } from "@/features/search/use-universal-search";
import { cn } from "@/lib/cn";
import { type MessageKey, useT } from "@/lib/i18n";

export type CommandAction = UniversalSearchActionInput;

const FILTER_LABEL_KEY: Record<SearchFilter, MessageKey> = {
  all: "search.filterAll",
  tasks: "search.filterTasks",
  docs: "search.filterDocs",
  code: "search.filterCode",
  commands: "search.filterCommands",
};

function SearchInputHeader({
  query,
  isLoading,
  listId,
  activeOptionId,
  onQueryChange,
  onKeyDown,
}: {
  query: string;
  isLoading: boolean;
  listId: string;
  activeOptionId?: string;
  onQueryChange: (next: string) => void;
  onKeyDown: (e: React.KeyboardEvent<HTMLInputElement>) => void;
}) {
  const tr = useT();
  return (
    <div className="flex items-center gap-2.5 border-b border-border-subtle px-4 py-3">
      {isLoading ? (
        <Loader2
          data-search-loading="true"
          className="size-4 shrink-0 animate-spin text-muted-foreground"
        />
      ) : (
        <Search className="size-4 shrink-0 text-muted-foreground" />
      )}
      <input
        type="text"
        role="combobox"
        aria-expanded="true"
        aria-controls={listId}
        aria-activedescendant={activeOptionId}
        aria-autocomplete="list"
        aria-busy={isLoading}
        autoFocus
        value={query}
        onChange={(e) => onQueryChange(e.target.value)}
        onKeyDown={onKeyDown}
        placeholder={tr("search.placeholder")}
        className="w-full bg-transparent text-[14px] text-foreground placeholder:text-muted-foreground/75 outline-none"
      />
      {query.length > 0 && (
        <button
          type="button"
          aria-label={tr("search.clearQueryAria")}
          onClick={() => onQueryChange("")}
          className="rounded-md p-1 text-muted-foreground hover:bg-surface-subtle hover:text-foreground cursor-pointer"
        >
          <X className="size-3.5" />
        </button>
      )}
      <Kbd>Esc</Kbd>
    </div>
  );
}

function SearchFilterBar({
  activeFilter,
  onSelectFilter,
}: {
  activeFilter: SearchFilter;
  onSelectFilter: (next: SearchFilter) => void;
}) {
  const tr = useT();
  return (
    <div
      role="tablist"
      aria-label={tr("search.filtersAria")}
      data-search-filters="true"
      className="flex flex-wrap items-center gap-1 border-b border-border-subtle px-3.5 py-2"
    >
      {SEARCH_FILTERS.map((filter) => {
        const active = activeFilter === filter;
        return (
          <button
            key={filter}
            type="button"
            role="tab"
            aria-selected={active}
            data-search-filter={filter}
            onClick={() => onSelectFilter(filter)}
            className={cn(
              "rounded-lg px-2.5 py-1 text-[11.5px] font-medium transition-colors cursor-pointer select-none outline-none",
              active
                ? "bg-foreground text-surface shadow-xs"
                : "text-muted-foreground hover:bg-surface-subtle hover:text-foreground",
            )}
          >
            {tr(FILTER_LABEL_KEY[filter])}
          </button>
        );
      })}
    </div>
  );
}

function SearchPaletteFooter() {
  const tr = useT();
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border-subtle bg-surface-subtle/40 px-4 py-2 text-[11px] text-muted-foreground">
      <span className="flex flex-wrap items-center gap-2.5">
        <span className="inline-flex items-center gap-1">
          <Kbd>↑</Kbd>
          <Kbd>↓</Kbd>
          <span>{tr("search.footerNavigate")}</span>
        </span>
        <span className="text-border-strong" aria-hidden="true">·</span>
        <span className="inline-flex items-center gap-1">
          <Kbd>↵</Kbd>
          <span>{tr("search.footerOpen")}</span>
        </span>
        <span className="text-border-strong" aria-hidden="true">·</span>
        <span className="inline-flex items-center gap-1">
          <Kbd>Tab</Kbd>
          <span>{tr("search.footerFilter")}</span>
        </span>
        <span className="text-border-strong" aria-hidden="true">·</span>
        <span className="inline-flex items-center gap-1">
          <Kbd>Esc</Kbd>
          <span>{tr("search.footerClose")}</span>
        </span>
      </span>
      <span className="font-mono text-[10.5px] text-muted-foreground/80">Vernier</span>
    </div>
  );
}

export interface CommandPalettePanelProps {
  actions: CommandAction[];
  onClose: () => void;
  frameless?: boolean;
  className?: string;
  initialQuery?: string;
  initialFilter?: SearchFilter;
  universalSearch?: UniversalSearchBridge;
}

function useCommandPaletteController(props: CommandPalettePanelProps) {
  const { actions, onClose, initialQuery = "", initialFilter = "all", universalSearch } = props;
  const tr = useT();
  const listId = React.useId();
  const [query, setQuery] = React.useState(initialQuery);
  const [selectedFilter, setSelectedFilter] = React.useState<SearchFilter>(initialFilter);
  const [activeIndex, setActiveIndex] = React.useState(0);

  const bridge = universalSearch ?? getUniversalSearchBridge(actions);
  const parsed = React.useMemo(() => parseSearchInput(query, selectedFilter), [query, selectedFilter]);
  const { serverHits, isLoading } = useUniversalSearch({
    cleanQuery: parsed.cleanQuery,
    filter: parsed.effectiveFilter,
    isLive: Boolean(bridge?.isLive),
    fetchUniversal: bridge?.fetchUniversal,
  });

  const items = React.useMemo(
    () =>
      mergeUniversalResults({
        clientActions: actions,
        serverHits,
        cleanQuery: parsed.cleanQuery,
        filter: parsed.effectiveFilter,
        onOpenHit: bridge?.onOpenHit ?? (() => {}),
        serverGroupLabel: tr("search.groupResults"),
      }),
    [actions, serverHits, parsed.cleanQuery, parsed.effectiveFilter, bridge, tr],
  );

  const showAskCoordinator = Boolean(parsed.cleanQuery.length > 0 && bridge?.onAskCoordinator);
  const totalSelectable = items.length + (showAskCoordinator ? 1 : 0);
  const clampedIndex = totalSelectable > 0 ? Math.min(activeIndex, totalSelectable - 1) : -1;

  React.useEffect(() => {
    setActiveIndex(0);
  }, [parsed.cleanQuery, parsed.effectiveFilter]);

  const activeItem = clampedIndex >= 0 && clampedIndex < items.length ? items[clampedIndex] : null;
  const activeOptionId =
    clampedIndex < 0
      ? undefined
      : clampedIndex < items.length
        ? `${listId}-opt-${clampedIndex}`
        : `${listId}-${ASK_ROW_ID}`;
  const sections = React.useMemo(
    () => buildDisplaySections(items, parsed.cleanQuery.length > 0, tr("search.groupResults")),
    [items, parsed.cleanQuery.length, tr],
  );

  const selectFilter = (next: SearchFilter) => {
    setSelectedFilter(next);
    if (parsed.prefixChar) setQuery(stripLeadingSearchPrefix(query));
  };
  const activateItem = (item: UniversalSearchItem) => {
    onClose();
    item.onSelect();
  };
  const activateAskCoordinator = () => {
    if (!bridge?.onAskCoordinator || !parsed.cleanQuery) return;
    const q = parsed.cleanQuery;
    onClose();
    bridge.onAskCoordinator(q);
  };

  const handleKeyDown = (e: React.KeyboardEvent<HTMLInputElement>) => {
    if (e.key === "ArrowDown" && totalSelectable > 0) {
      e.preventDefault();
      setActiveIndex((i) => (i + 1) % totalSelectable);
    } else if (e.key === "ArrowUp" && totalSelectable > 0) {
      e.preventDefault();
      setActiveIndex((i) => (i - 1 + totalSelectable) % totalSelectable);
    } else if (e.key === "Home" && totalSelectable > 0) {
      e.preventDefault();
      setActiveIndex(0);
    } else if (e.key === "End" && totalSelectable > 0) {
      e.preventDefault();
      setActiveIndex(totalSelectable - 1);
    } else if (e.key === "Tab") {
      e.preventDefault();
      const idx = SEARCH_FILTERS.indexOf(parsed.effectiveFilter);
      const next =
        SEARCH_FILTERS[(idx + (e.shiftKey ? -1 : 1) + SEARCH_FILTERS.length) % SEARCH_FILTERS.length];
      selectFilter(next);
    } else if (e.key === "Enter" && clampedIndex >= 0) {
      e.preventDefault();
      if (clampedIndex < items.length && items[clampedIndex]) activateItem(items[clampedIndex]);
      else if (showAskCoordinator) activateAskCoordinator();
    } else if (e.key === "Escape") {
      e.preventDefault();
      onClose();
    }
  };

  return {
    listId, query, setQuery, parsed, isLoading, items, sections,
    showAskCoordinator, clampedIndex, activeItem, activeOptionId,
    setActiveIndex, selectFilter, activateItem, activateAskCoordinator, handleKeyDown,
  };
}

export function CommandPalettePanel(props: CommandPalettePanelProps) {
  const { frameless = false, className } = props;
  const ctl = useCommandPaletteController(props);

  return (
    <div
      data-slot="command-palette"
      data-universal-search="true"
      className={cn(
        "flex flex-col overflow-hidden",
        frameless &&
          "relative min-[900px]:left-1/2 min-[900px]:w-[min(92vw,900px)] min-[900px]:-translate-x-1/2 rounded-2xl border border-border-strong/85 bg-surface/96 shadow-[0_18px_48px_-16px_oklch(0_0_0/22%)] dark:shadow-[0_20px_52px_-14px_oklch(0_0_0/70%)]",
        className,
      )}
    >
      <SearchInputHeader
        query={ctl.query}
        isLoading={ctl.isLoading}
        listId={ctl.listId}
        activeOptionId={ctl.activeOptionId}
        onQueryChange={ctl.setQuery}
        onKeyDown={ctl.handleKeyDown}
      />
      <SearchFilterBar
        activeFilter={ctl.parsed.effectiveFilter}
        onSelectFilter={ctl.selectFilter}
      />
      <div className="grid min-h-0 grid-cols-1 min-[900px]:grid-cols-[minmax(0,1fr)_320px]">
        <UniversalSearchResultsList
          listId={ctl.listId}
          frameless={frameless}
          sections={ctl.sections}
          itemsCount={ctl.items.length}
          clampedIndex={ctl.clampedIndex}
          isLoading={ctl.isLoading}
          effectiveFilter={ctl.parsed.effectiveFilter}
          cleanQuery={ctl.parsed.cleanQuery}
          showAskCoordinator={ctl.showAskCoordinator}
          onHoverIndex={ctl.setActiveIndex}
          onActivateItem={ctl.activateItem}
          onActivateAsk={ctl.activateAskCoordinator}
        />
        <UniversalSearchPreview
          item={ctl.activeItem}
          className={frameless ? "h-[min(56vh,460px)]" : "h-[min(52vh,400px)]"}
        />
      </div>
      <SearchPaletteFooter />
    </div>
  );
}

export function CommandPalette({
  open,
  onOpenChange,
  actions,
  universalSearch,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  actions: CommandAction[];
  universalSearch?: UniversalSearchBridge;
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        hideClose
        data-slot="command-palette"
        className="top-[42%] w-[min(92vw,900px)] overflow-hidden p-0"
      >
        <CommandPalettePanel
          actions={actions}
          universalSearch={universalSearch}
          onClose={() => onOpenChange(false)}
        />
      </DialogContent>
    </Dialog>
  );
}
