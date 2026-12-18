import * as React from "react";

export interface DeskNavTarget {
  section: "inbox" | "day" | "tasks" | "review" | "knowledge" | "design-system";
  label: string;
  mailId?: string;
  taskCode?: string;
  requestId?: number;
  knowledgeDoc?: string;
  knowledgeMode?: "catalog" | "search" | "zones";
}

export interface DeskNavigator {
  openTask: (taskCode: string) => void;
  openTaskThread: (taskCode: string) => void;
  openReview: (opts: { taskCode?: string; requestId?: number }) => void;
  openKnowledge: (opts: { docQuery?: string; mode?: "catalog" | "search" | "zones" }) => void;
}

export const DeskNavContext = React.createContext<DeskNavigator | null>(null);

export function useDeskNav(): DeskNavigator | null {
  return React.useContext(DeskNavContext);
}

export function normalizeSpecSlug(raw: string): string {
  return raw
    .trim()
    .toLowerCase()
    .replace(/^openspec\/specs\//, "")
    .replace(/\/spec\.md$/, "")
    .replace(/^spec:/, "");
}

/**
 * Extracts referenced CTX task codes, ADR IDs, and OpenSpec capability paths
 * from arbitrary letter/plan text for 1-click cross-navigation.
 */
export function extractEntityLinks(text: string): {
  tasks: string[];
  docs: { label: string; query: string }[];
} {
  const tasks = new Set<string>();
  for (const m of text.matchAll(/\bVRN-\d+\b/gi)) {
    tasks.add(m[0].toUpperCase());
  }

  const docsMap = new Map<string, string>();
  for (const m of text.matchAll(/\bADR-\d{3,4}\b/gi)) {
    const id = m[0].toUpperCase();
    docsMap.set(id, id);
  }
  for (const m of text.matchAll(/openspec\/specs\/([a-z0-9-]+)(?:\/spec\.md)?/gi)) {
    const cap = m[1].toLowerCase();
    docsMap.set(`openspec/specs/${cap}`, cap);
  }

  return {
    tasks: Array.from(tasks),
    docs: Array.from(docsMap.entries()).map(([label, query]) => ({ label, query })),
  };
}
