import * as React from "react";
import { Loader2, Search, X } from "lucide-react";
import { Dialog } from "@base-ui/react/dialog";
import {
  SEARCH_FILTERS,
  type SearchFilter,
  type UniversalSearchActionInput,
  type UniversalSearchBridge,
  type UniversalSearchItem,
} from "@/features/search/types";
import { getUniversalSearchBridge } from "@/features/search/universal-search-bridge";
import { Kbd } from "@/components/ui/kbd";
import { UniversalSearchPreview } from "@/features/search/universal-search-preview";
import { ASK_ROW_ID, buildDisplaySections, UniversalSearchResultsList } from "@/features/search/universal-search-list";
import { mergeUniversalResults, parseSearchInput, stripLeadingSearchPrefix } from "@/features/search/universal-search-merge";
import { useUniversalSearch } from "@/features/search/use-universal-search";
import { cn } from "@/lib/cn";
import { type MessageKey, useT } from "@/lib/i18n";
import { usePaletteDrag } from "./use-palette-drag";

export type CommandAction = UniversalSearchActionInput;

export interface CommandPalettePanelProps {
  actions: CommandAction[];
  onClose: () => void;
  frameless?: boolean;
  className?: string;
  initialQuery?: string;
  initialFilter?: SearchFilter;
  universalSearch?: UniversalSearchBridge;
}

const filterLabel: Record<SearchFilter, MessageKey> = {
  all: "search.filterAll",
  tasks: "search.filterTasks",
  docs: "search.filterDocs",
  code: "search.filterCode",
  commands: "search.filterCommands",
};

function PaletteFilters({ activeFilter, onSelect }: {
  activeFilter: SearchFilter;
  onSelect: (filter: SearchFilter) => void;
}) {
  const tr = useT();
  return (
    <div role="group" aria-label={tr("search.filtersAria")} className="flex shrink-0 gap-1 overflow-x-auto border-b border-border-subtle px-3.5 py-2">
      {SEARCH_FILTERS.map(tab => (
        <button key={tab} type="button" aria-pressed={tab === activeFilter} data-search-filter={tab}
          onClick={() => onSelect(tab)}
          className={cn(
            "shrink-0 rounded-lg px-2.5 py-1 text-[11.5px] font-medium focus-visible:outline focus-visible:outline-2",
            tab === activeFilter ? "bg-foreground text-surface shadow-xs" : "text-muted-foreground hover:bg-surface-subtle hover:text-foreground",
          )}>
          {tr(filterLabel[tab])}
        </button>
      ))}
    </div>
  );
}

function SearchPaletteFooter() {
  const tr = useT();
  return (
    <div className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-t border-border-subtle bg-surface-subtle/40 px-4 py-2 text-[11px] text-muted-foreground">
      <span className="grid w-full grid-cols-2 items-center gap-y-1 sm:flex sm:w-auto sm:gap-x-2.5">
        <span className="inline-flex items-center gap-1">
          <Kbd>↑</Kbd>
          <Kbd>↓</Kbd>
          <span>{tr("search.footerNavigate")}</span>
        </span>
        <span className="hidden text-border-strong sm:inline" aria-hidden="true">·</span>
        <span className="inline-flex items-center gap-1">
          <Kbd>↵</Kbd>
          <span>{tr("search.footerOpen")}</span>
        </span>
        <span className="hidden text-border-strong sm:inline" aria-hidden="true">·</span>
        <span className="inline-flex items-center gap-1">
          <Kbd>Tab</Kbd>
          <span>{tr("search.footerFilter")}</span>
        </span>
        <span className="hidden text-border-strong sm:inline" aria-hidden="true">·</span>
        <span className="inline-flex items-center gap-1">
          <Kbd>Esc</Kbd>
          <span>{tr("search.footerClose")}</span>
        </span>
      </span>
      <span className="hidden sm:inline font-mono text-[10.5px] text-muted-foreground/80">Vernier</span>
    </div>
  );
}

function usePaletteResults(query: string, selectedFilter: SearchFilter, actions: CommandAction[], bridge?: UniversalSearchBridge) {
  const tr = useT();
  const { cleanQuery, effectiveFilter: filter } = parseSearchInput(query, selectedFilter);
  const { serverHits, isLoading, failed } = useUniversalSearch({
    cleanQuery,
    filter,
    isLive: Boolean(bridge?.isLive),
    fetchUniversal: bridge?.fetchUniversal,
    workspace: bridge?.workspace,
    code: bridge?.code,
  });
  const items = React.useMemo(
    () => mergeUniversalResults({
      clientActions: actions,
      code: bridge?.code,
      verifiedOnly: bridge?.isLive && !bridge.fetchUniversal && !failed,
      serverHits,
      cleanQuery,
      filter,
      onOpenHit: bridge?.onOpenHit ?? (() => {}),
      serverGroupLabel: tr("search.groupResults"),
    }),
    [actions, serverHits, cleanQuery, filter, bridge, tr, failed],
  );
  const heading = tr("search.groupResults");
  const sections = React.useMemo(
    () => buildDisplaySections(items, Boolean(cleanQuery), heading),
    [items, cleanQuery, heading],
  );
  const ordered = React.useMemo(() => sections.flatMap(section => section.entries.map(entry => entry.item)), [sections]);
  return { items: ordered, sections, filter, isLoading, failed, cleanQuery };
}

function usePaletteController({
  actions, onClose, initialQuery = "", initialFilter = "all", universalSearch,
}: CommandPalettePanelProps) {
  const inputRef = React.useRef<HTMLInputElement>(null);
  React.useEffect(() => {
    // Let the overlay record the opener before moving focus into the field.
    const frame = requestAnimationFrame(() => inputRef.current?.focus({ preventScroll: true }));
    return () => cancelAnimationFrame(frame);
  }, []);
  const listId = React.useId();
  const [query, setQuery] = React.useState(initialQuery);
  const [selectedFilter, setFilter] = React.useState<SearchFilter>(initialFilter);
  const [selection, setSelection] = React.useState<string>();
  const bridge = universalSearch ?? getUniversalSearchBridge(actions);
  const { items, sections, filter, isLoading, failed, cleanQuery } = usePaletteResults(
    query, selectedFilter, actions, bridge,
  );
  const canAsk = Boolean(cleanQuery && bridge?.onAskCoordinator);
  const count = items.length + Number(canAsk);
  // Keep the selected row even when remote matches arrive in a different order.
  const index = !count ? -1 : canAsk && selection === ASK_ROW_ID
    ? items.length : Math.max(0, items.findIndex(item => item.canonicalKey === selection));
  const active = items[index];
  const activeId = index < 0 ? undefined : active ? `${listId}-opt-${index}` : `${listId}-${ASK_ROW_ID}`;
  const selectIndex = React.useCallback((i: number) => {
    setSelection(items[i]?.canonicalKey ?? ASK_ROW_ID);
  }, [items]);
  const askCoordinator = () => {
    if (!bridge?.onAskCoordinator || !cleanQuery) return;
    onClose();
    bridge.onAskCoordinator(cleanQuery);
  };
  const changeQuery = (text: string) => {
    setSelection(undefined);
    setQuery(text);
  };
  const selectFilter = (next: SearchFilter) => {
    setFilter(next);
    changeQuery(stripLeadingSearchPrefix(query));
    inputRef.current?.focus();
  };
  const activate = React.useCallback((item: UniversalSearchItem) => {
    onClose();
    item.onSelect();
  }, [onClose]);
  const onKeyDown = (event: React.KeyboardEvent<HTMLInputElement>) => {
    if (event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) {
      event.stopPropagation();
      return;
    }
    if (event.key === "Escape") {
      event.preventDefault();
      event.stopPropagation();
      onClose();
    } else if (event.key === "Tab") {
      event.preventDefault();
      const next = SEARCH_FILTERS.indexOf(filter) + (event.shiftKey ? -1 : 1);
      selectFilter(SEARCH_FILTERS[(next + SEARCH_FILTERS.length) % SEARCH_FILTERS.length]);
    } else if (count && event.key === "Enter") {
      event.preventDefault();
      if (event.repeat) return;
      if (active) activate(active);
      else askCoordinator();
    } else if (count && (event.key === "Home" || event.key === "End")) {
      event.preventDefault();
      selectIndex(event.key === "Home" ? 0 : count - 1);
    } else if (count && (event.key === "ArrowDown" || event.key === "ArrowUp")) {
      event.preventDefault();
      selectIndex((index + (event.key === "ArrowDown" ? 1 : -1) + count) % count);
    }
  };

  return {
    inputRef, listId, activeId, query, changeQuery, onKeyDown, filter, selectFilter,
    items, sections, index, active, isLoading, failed, cleanQuery, canAsk, selectIndex, activate, askCoordinator,
  };
}

export function CommandPalettePanel(props: CommandPalettePanelProps) {
  const { frameless, className } = props;
  const tr = useT();
  const drag = usePaletteDrag();
  const {
    inputRef, listId, activeId, query, changeQuery, onKeyDown, filter, selectFilter,
    items, sections, index, active, isLoading, failed, cleanQuery, canAsk, selectIndex, activate, askCoordinator,
  } = usePaletteController(props);
  return (
    <div
      ref={drag.panelRef}
      data-slot="command-palette"
      data-universal-search="true"
      className={cn(
        "flex max-h-[84dvh] w-full flex-col overflow-hidden",
        frameless && "rounded-2xl border border-border-strong/75 bg-surface shadow-[0_20px_60px_-16px_oklch(0_0_0/32%)] dark:shadow-[0_20px_60px_-12px_oklch(0_0_0/65%)]",
        className,
      )}
    >
      <div className="flex h-[46px] shrink-0 items-center gap-2 border-b border-border-subtle px-3 sm:px-4">
        <div {...drag.handle} data-search-drag-handle="true"
          className="-ml-2 flex size-10 shrink-0 touch-none cursor-grab select-none items-center justify-center active:cursor-grabbing">
          <Search aria-hidden="true" strokeWidth={1.8} className="size-4 text-muted-foreground" />
        </div>
        <input
          ref={inputRef}
          type="text"
          role="combobox"
          aria-label={tr("nav.searchTitle")}
          aria-expanded="true"
          aria-controls={listId}
          aria-activedescendant={activeId}
          aria-autocomplete="list"
          aria-busy={isLoading}
          autoComplete="off"
          autoCorrect="off"
          autoCapitalize="off"
          spellCheck={false}
          enterKeyHint="search"
          value={query}
          onChange={event => changeQuery(event.target.value)}
          onKeyDown={onKeyDown}
          placeholder={tr("search.placeholder")}
          className="h-full min-w-0 flex-1 text-ellipsis bg-transparent text-[16px] max-sm:placeholder:text-[13px] text-foreground outline-none placeholder:text-muted-foreground/80 sm:text-[14px]"
        />
        {isLoading && <Loader2 aria-hidden="true" data-search-loading="true" className="size-4 shrink-0 animate-spin text-muted-foreground" />}
        {Boolean(query) && (
          <button type="button" aria-label={tr("search.clearQueryAria")}
            onMouseDown={event => event.preventDefault()}
            onClick={() => { changeQuery(""); inputRef.current?.focus(); }}
            className="-mr-2 inline-flex size-9 shrink-0 cursor-pointer items-center justify-center rounded-full text-muted-foreground hover:bg-surface-subtle hover:text-foreground">
            <X className="size-4" />
          </button>
        )}
        <Kbd className="hidden sm:inline-flex">Esc</Kbd>
      </div>
      <PaletteFilters activeFilter={filter} onSelect={selectFilter} />
      <div className="grid min-h-0 grid-cols-1 grid-rows-[minmax(0,1fr)] min-[900px]:grid-cols-[minmax(0,1fr)_320px]">
        <UniversalSearchResultsList
          listId={listId} frameless={Boolean(frameless)} sections={sections} itemsCount={items.length}
          clampedIndex={index} isLoading={isLoading} failed={failed} effectiveFilter={filter}
          cleanQuery={cleanQuery} showAskCoordinator={canAsk}
          onHoverIndex={selectIndex} onActivateItem={activate} onActivateAsk={askCoordinator}
        />
        <UniversalSearchPreview item={active ?? null} className="min-w-0 overflow-hidden" />
      </div>
      <SearchPaletteFooter />
    </div>
  );
}

export function CommandPalette({
  open, onOpenChange, actions, universalSearch,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  actions: CommandAction[];
  universalSearch?: UniversalSearchBridge;
}) {
  const tr = useT();
  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <Dialog.Portal>
        <Dialog.Popup
          aria-label={tr("nav.searchTitle")}
          data-slot="dialog-content"
          className="fixed left-1/2 top-[9dvh] z-50 w-[min(92vw,900px)] -translate-x-1/2 outline-none"
        >
          <CommandPalettePanel
            frameless
            actions={actions}
            universalSearch={universalSearch}
            onClose={() => onOpenChange(false)}
          />
        </Dialog.Popup>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
