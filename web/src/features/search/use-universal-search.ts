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
}

export function useUniversalSearch({
  cleanQuery,
  filter,
  isLive,
  debounceMs = DEFAULT_DEBOUNCE_MS,
  fetchUniversal,
}: UseUniversalSearchOptions): UseUniversalSearchResult {
  const [serverHits, setServerHits] = React.useState<UniversalSearchHit[]>([]);
  const [isLoading, setIsLoading] = React.useState(false);
  const [resolvedQuery, setResolvedQuery] = React.useState("");
  const seqRef = React.useRef(0);
  const fetcherRef = React.useRef(fetchUniversal);
  fetcherRef.current = fetchUniversal;

  const shouldQueryServer =
    isLive && filter !== "commands" && cleanQuery.length >= 2;

  React.useEffect(() => {
    if (!shouldQueryServer) {
      seqRef.current += 1;
      setIsLoading(false);
      if (cleanQuery.length < 2) {
        setServerHits([]);
        setResolvedQuery("");
      }
      return;
    }

    const reqSeq = ++seqRef.current;
    const controller = new AbortController();
    setIsLoading(true);

    const timer = globalThis.setTimeout(async () => {
      try {
        const runFetch =
          fetcherRef.current ??
          ((q: string, signal?: AbortSignal) =>
            postSearchUniversal({ query: q, limit: DEFAULT_LIMIT }, { signal }));
        const resp = await runFetch(cleanQuery, controller.signal);
        if (controller.signal.aborted || seqRef.current !== reqSeq) return;
        setServerHits(Array.isArray(resp.hits) ? resp.hits : []);
        setResolvedQuery(cleanQuery);
        setIsLoading(false);
      } catch {
        if (controller.signal.aborted || seqRef.current !== reqSeq) return;
        setIsLoading(false);
      }
    }, debounceMs);

    return () => {
      globalThis.clearTimeout(timer);
      controller.abort();
    };
  }, [cleanQuery, shouldQueryServer, debounceMs]);

  return { serverHits, isLoading, resolvedQuery };
}
