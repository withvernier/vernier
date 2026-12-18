import * as React from "react";
import { useVirtualizer } from "@tanstack/react-virtual";
import { cn } from "@/lib/cn";

const DEFAULT_THRESHOLD = 30;
const DEFAULT_OVERSCAN = 8;
const useIsomorphicLayoutEffect =
  typeof window !== "undefined" ? React.useLayoutEffect : React.useEffect;

export type VirtualListElement = "div" | "pre";

export interface VirtualListProps<T>
  extends Omit<React.HTMLAttributes<HTMLElement>, "children"> {
  items: readonly T[];
  estimateSize: number;
  threshold?: number;
  overscan?: number;
  maxHeightClassName?: string;
  className?: string;
  itemClassName?: string;
  getItemKey?: (item: T, index: number) => string | number;
  renderItem: (item: T, index: number) => React.ReactNode;
  scrollRef?: React.RefObject<HTMLElement | null>;
  measureDynamic?: boolean;
  as?: VirtualListElement;
  [dataAttr: `data-${string}`]: string | number | boolean | undefined;
}

interface RenderSliceItem {
  index: number;
  key: string | number;
  start: number;
}

function buildFallbackSlice<T>(
  items: readonly T[],
  estimateSize: number,
  threshold: number,
  getItemKey?: (item: T, index: number) => string | number,
): RenderSliceItem[] {
  const limit = Math.min(items.length, Math.max(Math.min(threshold, 40), 20));
  return Array.from({ length: limit }, (_, i) => ({
    index: i,
    key: getItemKey ? getItemKey(items[i], i) : i,
    start: i * estimateSize,
  }));
}

function useExternalScrollMargin(
  scrollRef: React.RefObject<HTMLElement | null> | undefined,
  listRef: React.RefObject<HTMLElement | null>,
  enabled: boolean,
): number {
  const [scrollMargin, setScrollMargin] = React.useState(0);

  useIsomorphicLayoutEffect(() => {
    if (!enabled || !scrollRef) {
      setScrollMargin(0);
      return;
    }
    const updateMargin = () => {
      const scrollEl = scrollRef.current;
      const listEl = listRef.current;
      if (!scrollEl || !listEl) return;
      const topDelta =
        listEl.getBoundingClientRect().top - scrollEl.getBoundingClientRect().top + scrollEl.scrollTop;
      const next = Math.max(0, Math.round(topDelta));
      setScrollMargin((prev) => (prev === next ? prev : next));
    };

    updateMargin();
    if (typeof ResizeObserver === "undefined" || !scrollRef.current) return;
    const scrollEl = scrollRef.current;
    const ro = new ResizeObserver(updateMargin);
    ro.observe(scrollEl);
    if (listRef.current) ro.observe(listRef.current);
    for (const child of Array.from(scrollEl.children)) ro.observe(child);
    return () => ro.disconnect();
  }, [scrollRef, listRef, enabled]);

  return scrollMargin;
}

/**
 * Reusable virtualized list powered by @tanstack/react-virtual.
 * Below threshold it renders items directly with zero virtualization overhead.
 */
export function VirtualList<T>({
  items, estimateSize, threshold = DEFAULT_THRESHOLD, overscan = DEFAULT_OVERSCAN,
  maxHeightClassName, className, itemClassName, getItemKey, renderItem,
  scrollRef, measureDynamic = false, as = "div", ...rest
}: VirtualListProps<T>) {
  const shouldVirtualize = items.length > threshold;
  const internalScrollRef = React.useRef<HTMLElement | null>(null);
  const listRef = React.useRef<HTMLElement | null>(null);
  const scrollMargin = useExternalScrollMargin(scrollRef, listRef, shouldVirtualize);
  const initialHeight = Math.min(Math.max(estimateSize * 12, 320), 640);

  const virtualizer = useVirtualizer({
    count: shouldVirtualize ? items.length : 0,
    enabled: shouldVirtualize,
    getScrollElement: () => (scrollRef ? scrollRef.current : internalScrollRef.current),
    estimateSize: () => estimateSize,
    overscan,
    scrollMargin,
    initialRect: { width: 0, height: initialHeight },
    getItemKey: getItemKey ? (index) => getItemKey(items[index], index) : undefined,
  });

  const RowTag = as === "pre" ? "span" : "div";
  const setContainerRef = React.useCallback(
    (node: HTMLElement | null) => {
      if (scrollRef) listRef.current = node;
      else internalScrollRef.current = node;
    },
    [scrollRef],
  );

  if (!shouldVirtualize) {
    const content = items.map((item, index) => {
      const key = getItemKey ? getItemKey(item, index) : index;
      return itemClassName ? (
        <RowTag key={key} className={itemClassName}>{renderItem(item, index)}</RowTag>
      ) : (
        <React.Fragment key={key}>{renderItem(item, index)}</React.Fragment>
      );
    });
    return React.createElement(
      as,
      {
        ...rest,
        "data-virtual-list": "false",
        "data-virtual-count": items.length,
        className: cn(maxHeightClassName, className),
      },
      content,
    );
  }

  const rawVirtualItems = virtualizer.getVirtualItems();
  const useFallback = rawVirtualItems.length === 0 && items.length > 0;
  const rowsToRender = useFallback
    ? buildFallbackSlice(items, estimateSize, threshold, getItemKey)
    : rawVirtualItems.map((vi) => ({ index: vi.index, key: vi.key, start: vi.start }));
  const totalSize = useFallback ? items.length * estimateSize : virtualizer.getTotalSize();
  const offsetMargin = useFallback ? 0 : virtualizer.options.scrollMargin;

  return React.createElement(
    as,
    {
      ...rest,
      ref: setContainerRef,
      "data-virtual-list": "true",
      "data-virtual-count": items.length,
      className: cn(!scrollRef && "overflow-y-auto", maxHeightClassName, className),
    },
    <RowTag data-virtual-spacer="true" className="relative block w-full" style={{ height: `${totalSize}px` }}>
      {rowsToRender.map((row) => (
        <RowTag
          key={row.key}
          data-index={row.index}
          data-virtual-item={row.index}
          ref={measureDynamic && !useFallback ? virtualizer.measureElement : undefined}
          className={cn("absolute left-0 top-0 block w-full", itemClassName)}
          style={{ transform: `translateY(${row.start - offsetMargin}px)` }}
        >
          {renderItem(items[row.index], row.index)}
        </RowTag>
      ))}
    </RowTag>,
  );
}
