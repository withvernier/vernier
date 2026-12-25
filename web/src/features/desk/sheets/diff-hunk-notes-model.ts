import type { OperatorHunkNote } from "@/api/desk/hunk-notes";
import type {
  DiffLineAnnotation,
  DiffLineAnnotationsByFile,
} from "@/components/ui/code-diff";
import type { MockDiffFile } from "@/data/mock-desk-types";
import { parseLineNumberFromLineKey } from "@/features/stream/stream-diff-comments";
import { normalizeDiffPath } from "./diff-flow-order";

export type HunkNoteFilter = "all" | "active" | "stale" | "resolved" | "promoted";

export interface DiffHunkOption {
  id: string;
  filePath: string;
  hunkHeader: string;
  firstLineNum?: number;
  lineKey?: string;
  contextText: string;
}

export interface HunkNoteTreeNode {
  note: OperatorHunkNote;
  depth: number;
  replies: HunkNoteTreeNode[];
  hasStaleInSubtree: boolean;
  totalCount: number;
}

export interface HunkNoteHunkGroup {
  hunkKey: string;
  hunkHeader: string;
  threads: HunkNoteTreeNode[];
  staleCount: number;
  activeCount: number;
}

export interface HunkNoteFileGroup {
  filePath: string;
  hunks: HunkNoteHunkGroup[];
  totalNotes: number;
  staleCount: number;
}

export interface HunkNoteSummaryCounts {
  total: number;
  active: number;
  resolved: number;
  promoted: number;
  stale: number;
  threads: number;
}

const HUNK_HEADER_LINE_RE = /@@\s*-\d+(?:,\d+)?\s+\+(\d+)(?:,\d+)?\s*@@/;

export function parseHunkStartLine(hunkHeader: string | undefined): number | undefined {
  if (!hunkHeader) return undefined;
  const match = HUNK_HEADER_LINE_RE.exec(hunkHeader);
  if (!match) return undefined;
  const parsed = Number.parseInt(match[1], 10);
  return Number.isInteger(parsed) && parsed > 0 ? parsed : undefined;
}

export function extractDiffFileHunks(file: MockDiffFile): DiffHunkOption[] {
  const cleanPath = normalizeDiffPath(file.filePath);
  const options: DiffHunkOption[] = [];
  let current: DiffHunkOption | null = null;
  let contextLines: string[] = [];

  const flush = () => {
    if (!current) return;
    current.contextText = contextLines.join("\n");
    options.push(current);
    current = null;
    contextLines = [];
  };

  file.lines.forEach((line, idx) => {
    if (line.type === "hunk") {
      flush();
      const header = line.text.trim();
      current = {
        id: `${cleanPath}:hunk:${options.length}`,
        filePath: cleanPath,
        hunkHeader: header,
        firstLineNum: parseHunkStartLine(header),
        lineKey: undefined,
        contextText: "",
      };
      contextLines = [header];
      return;
    }
    if (!current) return;
    if (current.lineKey === undefined) {
      const lineNum = line.newLine ?? line.oldLine;
      if (typeof lineNum === "number" && lineNum > 0) {
        current.firstLineNum = lineNum;
        current.lineKey = `${cleanPath}:${idx}`;
      }
    }
    if (contextLines.length < 16) {
      contextLines.push(`${line.type}:${line.text}`);
    }
  });
  flush();
  return options;
}

export async function computeHunkFingerprint(contextText: string): Promise<string> {
  const normalized = contextText.replace(/\r\n/g, "\n").trim();
  if (!normalized || typeof crypto === "undefined" || !crypto.subtle) {
    return "";
  }
  try {
    const data = new TextEncoder().encode(normalized);
    const digest = await crypto.subtle.digest("SHA-256", data);
    return Array.from(new Uint8Array(digest))
      .map((byte) => byte.toString(16).padStart(2, "0"))
      .join("");
  } catch {
    return "";
  }
}

function compareNotes(a: OperatorHunkNote, b: OperatorHunkNote): number {
  if (a.created_at !== b.created_at) {
    return a.created_at < b.created_at ? -1 : 1;
  }
  return a.id - b.id;
}

function buildNodeRecursive(
  note: OperatorHunkNote,
  childrenByParent: ReadonlyMap<number, OperatorHunkNote[]>,
  depth: number,
  visited: Set<number>,
): HunkNoteTreeNode {
  visited.add(note.id);
  const children = (childrenByParent.get(note.id) ?? []).slice().sort(compareNotes);
  const replies: HunkNoteTreeNode[] = [];
  for (const child of children) {
    if (visited.has(child.id)) continue;
    replies.push(buildNodeRecursive(child, childrenByParent, depth + 1, visited));
  }
  const hasStaleInSubtree =
    note.stale || replies.some((reply) => reply.hasStaleInSubtree);
  const totalCount =
    1 + replies.reduce((sum, reply) => sum + reply.totalCount, 0);
  return { note, depth, replies, hasStaleInSubtree, totalCount };
}

export function buildHunkNoteTree(
  notes: readonly OperatorHunkNote[],
): HunkNoteTreeNode[] {
  if (notes.length === 0) return [];
  const byId = new Map<number, OperatorHunkNote>();
  for (const note of notes) {
    byId.set(note.id, note);
  }

  const roots: OperatorHunkNote[] = [];
  const childrenByParent = new Map<number, OperatorHunkNote[]>();
  for (const note of notes) {
    const parentId = note.parent_note_id;
    if (parentId && parentId !== note.id && byId.has(parentId)) {
      const list = childrenByParent.get(parentId) ?? [];
      list.push(note);
      childrenByParent.set(parentId, list);
    } else {
      roots.push(note);
    }
  }

  roots.sort(compareNotes);
  const visited = new Set<number>();
  const forest: HunkNoteTreeNode[] = [];
  for (const root of roots) {
    if (visited.has(root.id)) continue;
    forest.push(buildNodeRecursive(root, childrenByParent, 0, visited));
  }

  // Promote any unvisited cyclic component deterministically so no note is lost.
  const remaining = notes
    .filter((note) => !visited.has(note.id))
    .sort(compareNotes);
  for (const orphan of remaining) {
    if (visited.has(orphan.id)) continue;
    forest.push(buildNodeRecursive(orphan, childrenByParent, 0, visited));
  }
  return forest;
}

export function computeHunkNoteCounts(
  notes: readonly OperatorHunkNote[],
): HunkNoteSummaryCounts {
  let active = 0;
  let resolved = 0;
  let promoted = 0;
  let stale = 0;
  let threads = 0;
  const ids = new Set(notes.map((n) => n.id));
  for (const note of notes) {
    if (note.status === "active") active += 1;
    else if (note.status === "resolved") resolved += 1;
    else if (note.status === "promoted") promoted += 1;
    if (note.stale) stale += 1;
    if (!note.parent_note_id || !ids.has(note.parent_note_id)) {
      threads += 1;
    }
  }
  return { total: notes.length, active, resolved, promoted, stale, threads };
}

function matchesNoteFilter(
  note: OperatorHunkNote,
  filter: HunkNoteFilter,
): boolean {
  if (filter === "all") return true;
  if (filter === "stale") return note.stale;
  return note.status === filter;
}

function subtreeMatchesFilter(
  node: HunkNoteTreeNode,
  filter: HunkNoteFilter,
): boolean {
  if (matchesNoteFilter(node.note, filter)) return true;
  return node.replies.some((reply) => subtreeMatchesFilter(reply, filter));
}

export function filterHunkNoteThreads(
  roots: readonly HunkNoteTreeNode[],
  filter: HunkNoteFilter,
): HunkNoteTreeNode[] {
  if (filter === "all") return [...roots];
  return roots.filter((root) => subtreeMatchesFilter(root, filter));
}

function countStatusInTree(node: HunkNoteTreeNode): { stale: number; active: number } {
  let stale = node.note.stale ? 1 : 0;
  let active = node.note.status === "active" ? 1 : 0;
  for (const reply of node.replies) {
    const sub = countStatusInTree(reply);
    stale += sub.stale;
    active += sub.active;
  }
  return { stale, active };
}

export function groupThreadsByFileAndHunk(
  roots: readonly HunkNoteTreeNode[],
): HunkNoteFileGroup[] {
  const byFile = new Map<string, Map<string, HunkNoteHunkGroup>>();
  for (const root of roots) {
    const filePath = normalizeDiffPath(root.note.file_path) || root.note.file_path;
    const hunkHeader = root.note.hunk_header?.trim() ?? "";
    const hunkKey = hunkHeader || "__file__";
    let fileHunks = byFile.get(filePath);
    if (!fileHunks) {
      fileHunks = new Map<string, HunkNoteHunkGroup>();
      byFile.set(filePath, fileHunks);
    }
    let group = fileHunks.get(hunkKey);
    if (!group) {
      group = { hunkKey, hunkHeader, threads: [], staleCount: 0, activeCount: 0 };
      fileHunks.set(hunkKey, group);
    }
    const counts = countStatusInTree(root);
    group.threads.push(root);
    group.staleCount += counts.stale;
    group.activeCount += counts.active;
  }

  return Array.from(byFile.entries())
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([filePath, hunkMap]) => {
      const hunks = Array.from(hunkMap.values());
      const totalNotes = hunks.reduce(
        (sum, h) => sum + h.threads.reduce((ts, t) => ts + t.totalCount, 0),
        0,
      );
      const staleCount = hunks.reduce((sum, h) => sum + h.staleCount, 0);
      return { filePath, hunks, totalNotes, staleCount };
    });
}

export function resolveNoteJumpLine(
  note: Pick<OperatorHunkNote, "file_path" | "line_key" | "hunk_header">,
  diffFiles: readonly MockDiffFile[],
): number | undefined {
  const cleanPath = normalizeDiffPath(note.file_path);
  const file = diffFiles.find(
    (candidate) => normalizeDiffPath(candidate.filePath) === cleanPath,
  );
  if (file && note.line_key) {
    const cleanKey = note.line_key.trim();
    const prefix = `${cleanPath}:`;
    if (cleanKey.startsWith(prefix)) {
      const rawIdx = Number.parseInt(cleanKey.slice(prefix.length), 10);
      if (Number.isInteger(rawIdx) && rawIdx >= 0 && rawIdx < file.lines.length) {
        const matched = file.lines[rawIdx];
        const lineNum = matched?.newLine ?? matched?.oldLine;
        if (typeof lineNum === "number" && lineNum > 0) return lineNum;
      }
    }
    if (note.hunk_header) {
      const targetHeader = note.hunk_header.trim();
      const hunkIdx = file.lines.findIndex(
        (line) => line.type === "hunk" && line.text.trim() === targetHeader,
      );
      if (hunkIdx >= 0) {
        for (let i = hunkIdx + 1; i < file.lines.length; i += 1) {
          const line = file.lines[i];
          if (line.type === "hunk") break;
          const lineNum = line.newLine ?? line.oldLine;
          if (typeof lineNum === "number" && lineNum > 0) return lineNum;
        }
      }
    }
  }
  return (
    parseLineNumberFromLineKey(note.line_key) ??
    parseHunkStartLine(note.hunk_header)
  );
}

export function buildHunkNoteLineAnnotations(
  notes: readonly OperatorHunkNote[],
  diffFiles: readonly MockDiffFile[],
  labels: { privateBadge: string; staleBadge: string; promotedBadge: string },
): DiffLineAnnotationsByFile {
  const byFile = new Map<string, Map<number, DiffLineAnnotation[]>>();
  for (const note of notes) {
    if (note.parent_note_id) continue;
    const cleanPath = normalizeDiffPath(note.file_path);
    const lineNum = resolveNoteJumpLine(note, diffFiles);
    if (!cleanPath || !lineNum) continue;

    let fileMap = byFile.get(cleanPath);
    if (!fileMap) {
      fileMap = new Map<number, DiffLineAnnotation[]>();
      byFile.set(cleanPath, fileMap);
    }
    const list = fileMap.get(lineNum) ?? [];
    const label = note.stale
      ? `${labels.privateBadge} · ${labels.staleBadge}`
      : note.status === "promoted"
        ? labels.promotedBadge
        : labels.privateBadge;
    list.push({
      id: `hunk-note-${note.id}`,
      label,
      detail: note.body.length > 72 ? `${note.body.slice(0, 71)}…` : note.body,
      tone: note.stale ? "warning" : "info",
      status: note.status,
      kind: "hunk_note",
    });
    fileMap.set(lineNum, list);
  }
  return byFile;
}

export function mergeDiffLineAnnotations(
  primary: DiffLineAnnotationsByFile | null | undefined,
  secondary: DiffLineAnnotationsByFile | null | undefined,
): DiffLineAnnotationsByFile | null {
  const hasPrimary = Boolean(primary && primary.size > 0);
  const hasSecondary = Boolean(secondary && secondary.size > 0);
  if (!hasPrimary && !hasSecondary) return null;
  if (!hasPrimary) return secondary ?? null;
  if (!hasSecondary) return primary ?? null;

  const merged = new Map<string, Map<number, DiffLineAnnotation[]>>();
  const appendAll = (source: DiffLineAnnotationsByFile) => {
    for (const [filePath, lineMap] of source.entries()) {
      let targetLines = merged.get(filePath);
      if (!targetLines) {
        targetLines = new Map<number, DiffLineAnnotation[]>();
        merged.set(filePath, targetLines);
      }
      for (const [lineNum, annotations] of lineMap.entries()) {
        const list = targetLines.get(lineNum) ?? [];
        list.push(...annotations);
        targetLines.set(lineNum, list);
      }
    }
  };
  appendAll(primary!);
  appendAll(secondary!);
  return merged;
}
