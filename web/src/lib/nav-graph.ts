import * as React from "react";
import { taskKeyRegex } from "./task-prefix";

export type RepositoryFileTarget = {
  kind: "repository";
  path: string;
  line?: number;
  head?: string;
  repo?: string;
};

export type DeskFileTarget = RepositoryFileTarget | { kind: "attachment"; id: string; label?: string };

function hasInvalidRepositoryPathChars(path: string): boolean {
  if (/[\\%:?#]/.test(path)) return true;
  for (let i = 0; i < path.length; i += 1) {
    const code = path.charCodeAt(i);
    if (code <= 0x1f || code === 0x7f) return true;
  }
  return false;
}

export function parseRepositoryFileTarget(href: string): RepositoryFileTarget | undefined {
  const match = /^(?:\.\/)?([^#?]+)(?:#L([1-9]\d{0,7}))?$/.exec(href);
  if (!match) return;
  let path: string;
  try {
    path = decodeURIComponent(match[1]);
  } catch {
    return;
  }
  if (path.length > 1024 || hasInvalidRepositoryPathChars(path) ||
      path.split("/").some(part => !part || part === "." || part === ".." || part.toLowerCase() === ".git")) return;
  return { kind: "repository", path, ...(match[2] ? { line: Number(match[2]) } : {}) };
}

export function deskFileKey(source: DeskFileTarget): string {
  return source.kind === "attachment"
    ? `file:attachment:${source.id}`
    : `file:git:${[source.repo, source.head, source.path, source.line].map(value => encodeURIComponent(value ?? "")).join(":")}`;
}

export function deskFileLabel(source: DeskFileTarget): string {
  return source.kind === "repository" ? source.path : source.label || "file";
}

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
  openFile?: (source: DeskFileTarget, afterSheetId?: string) => void;
  loadTaskFile?: (id: string, signal: AbortSignal) => Promise<File>;
  openReview: (opts: { taskCode?: string; requestId?: number }) => void;
  openKnowledge: (opts: { docQuery?: string; mode?: "catalog" | "search" | "zones" }) => void;
}

export const DeskNavContext = React.createContext<DeskNavigator | null>(null);

export function useDeskNav(): DeskNavigator | null {
  return React.useContext(DeskNavContext);
}

const KNOWLEDGE_RESOURCE_PREFIX_RE = /^(?:vernier|viking):\/\/resources\/(?:git\/[^/\s]+|local)\/(.+)$/i;

export function normalizeKnowledgeDocQuery(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return "";
  const match = KNOWLEDGE_RESOURCE_PREFIX_RE.exec(trimmed);
  if (match && match[1]) {
    return match[1].replace(/^\/+/, "");
  }
  return trimmed;
}

export function isIndexedKnowledgeDocPath(raw: string): boolean {
  const rel = normalizeKnowledgeDocQuery(raw);
  if (!rel || rel.includes("://") || rel.startsWith("/") || rel.startsWith("~")) return false;
  if (rel.includes("\\") || rel.includes("?") || rel.includes("#")) return false;
  const segments = rel.split("/");
  if (segments.some((s) => !s || s === "." || s === ".." || s.startsWith("."))) return false;
  if (rel === "README.md" || rel === "openspec/architecture.yaml") return true;
  if (rel.startsWith("docs/") || rel.startsWith("openspec/specs/")) return true;
  if (rel.startsWith("openspec/changes/") && !rel.startsWith("openspec/changes/archive/")) {
    return true;
  }
  return false;
}

export function normalizeSpecSlug(raw: string): string {
  return raw
    .trim()
    .toLowerCase()
    .replace(/^openspec\/specs\//, "")
    .replace(/\/spec\.md$/, "")
    .replace(/^spec:/, "");
}

const RESERVED_NON_TASK_PREFIXES = new Set(["ADR", "MAIL"]);

/**
 * Extracts referenced task codes, ADR IDs, and OpenSpec capability paths
 * from arbitrary letter/plan text for 1-click cross-navigation.
 */
export function extractEntityLinks(
  text: string,
  taskPrefix?: string,
): {
  tasks: string[];
  docs: { label: string; query: string }[];
} {
  const tasks = new Set<string>();
  const trimmedPrefix = taskPrefix?.trim();
  const pattern = trimmedPrefix
    ? taskKeyRegex(trimmedPrefix)
    : /\b[A-Z][A-Z0-9]{1,9}-[1-9][0-9]*\b/g;
  for (const m of text.matchAll(pattern)) {
    const key = m[0].toUpperCase();
    if (!trimmedPrefix) {
      const prefix = key.slice(0, key.indexOf("-"));
      if (RESERVED_NON_TASK_PREFIXES.has(prefix)) continue;
    }
    tasks.add(key);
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
