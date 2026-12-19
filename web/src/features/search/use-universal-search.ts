import * as React from "react";
import { postSearchUniversal } from "@/api/generated/desk";
import type {
  UniversalSearchHit,
  UniversalSearchResponse,
} from "@/api/generated/model";
import type { SearchFilter } from "./types";

const DEFAULT_DEBOUNCE_MS = 160;
const DEFAULT_LIMIT = 24;

export interface UseUniversalSearchOptions {
  cleanQuery: string;
  filter: SearchFilter;
  isLive: boolean;
  debounceMs?: number;
  fetchUniversal?: (
    query: string,
    signal?: AbortSignal,
  ) => Promise<UniversalSearchResponse>;
}

export interface UseUniversalSearchResult {
  serverHits: UniversalSearchHit[];
  isLoading: boolean;
  resolvedQuery: string;
  failed: boolean;
}

const NO_HITS: UniversalSearchHit[] = [];

function fetchProject(query: string, signal?: AbortSignal) {
  return postSearchUniversal({ query, limit: DEFAULT_LIMIT }, { signal });
}

interface SearchRequest {
  cleanQuery: string;
  run: NonNullable<UseUniversalSearchOptions["fetchUniversal"]>;
}

interface SearchResult {
  request: SearchRequest;
  hits: UniversalSearchHit[];
  failed: boolean;
}

export function currentSearchResult(request: SearchRequest | null, result?: SearchResult): UseUniversalSearchResult {
  const current = result?.request === request ? result : undefined;
  return {
    serverHits: current?.hits ?? NO_HITS,
    isLoading: Boolean(request && !current),
    resolvedQuery: current && !current.failed ? current.request.cleanQuery : "",
    failed: current?.failed ?? false,
  };
}

export function useUniversalSearch({
  cleanQuery,
  filter,
  isLive,
  debounceMs = DEFAULT_DEBOUNCE_MS,
  fetchUniversal,
}: UseUniversalSearchOptions): UseUniversalSearchResult {
  // Every transition has its own identity, even when going from A to B back to A.
  // Never expose the previous result while waiting for effect cleanup or debounce.
  const request = React.useMemo(
    () => isLive && filter !== "commands" && cleanQuery.length >= 2
      ? { cleanQuery, run: fetchUniversal ?? fetchProject }
      : null,
    [cleanQuery, filter, isLive, fetchUniversal],
  );
  const [result, setResult] = React.useState<SearchResult>();

  React.useEffect(() => {
    if (!request) return;
    const controller = new AbortController();
    const { signal } = controller;
    const timer = globalThis.setTimeout(async () => {
      try {
        const response = await request.run(request.cleanQuery, signal);
        if (!signal.aborted) {
          setResult({ request, hits: Array.isArray(response.hits) ? response.hits : NO_HITS, failed: false });
        }
      } catch {
        if (!signal.aborted) setResult({ request, hits: NO_HITS, failed: true });
      }
    }, debounceMs);
    return () => {
      globalThis.clearTimeout(timer);
      controller.abort();
    };
  }, [request, debounceMs]);

  return currentSearchResult(request, result);
}
