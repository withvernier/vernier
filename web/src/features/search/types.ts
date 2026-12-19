import type * as React from "react";
import type {
  UniversalSearchHit,
  UniversalSearchResponse,
} from "@/api/generated/model";

export type SearchFilter = "all" | "tasks" | "docs" | "code" | "commands";

export type SearchItemKind =
  | "task"
  | "adr"
  | "spec"
  | "c4"
  | "doc"
  | "note"
  | "code"
  | "command";

export const SEARCH_FILTERS: readonly SearchFilter[] = [
  "all",
  "tasks",
  "docs",
  "code",
  "commands",
];

export interface UniversalSearchActionInput {
  id: string;
  group: string;
  label: string;
  hint?: string;
  shortcut?: string;
  icon?: React.ReactNode;
  onSelect: () => void;
  category?: Exclude<SearchFilter, "all">;
  kind?: SearchItemKind;
  code?: string;
  title?: string;
  snippet?: string;
  path?: string;
  line?: number;
  status?: string;
  stale?: boolean;
  canonicalKey?: string;
  searchText?: string;
}

export interface UniversalSearchItem {
  id: string;
  canonicalKey: string;
  category: Exclude<SearchFilter, "all">;
  kind: SearchItemKind;
  group: string;
  label: string;
  title: string;
  code?: string;
  hint?: string;
  snippet?: string;
  path?: string;
  line?: number;
  status?: string;
  stale?: boolean;
  isPrivate?: boolean;
  shortcut?: string;
  icon?: React.ReactNode;
  source: "client" | "server";
  score: number;
  searchText: string;
  onSelect: () => void;
}

export interface UniversalSearchBridge {
  isLive: boolean;
  onOpenHit: (hit: UniversalSearchHit) => void;
  onAskCoordinator?: (query: string) => void;
  fetchUniversal?: (
    query: string,
    signal?: AbortSignal,
  ) => Promise<UniversalSearchResponse>;
}
