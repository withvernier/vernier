import type { GitDiffResponse, PlanCheck, PlanDiffResponse } from "@/api/generated/model";
import type { DiffLine } from "@/components/ui/code-diff";
import type { MockDiffFile } from "@/data/mock-desk-types";
import { matchesPlannedPath, normalizeDiffPath } from "@/features/desk/sheets/diff-flow-order";
import type { StreamEntity } from "@/lib/stream-items";
import type { EntityDiffTarget } from "./stream-diff-pane";

export function resolveActiveDiffPart(
  entity: StreamEntity,
  activeTarget: EntityDiffTarget | null,
): StreamEntity["parts"][number] | null {
  const key = (activeTarget?.partKey ?? entity.part ?? "").trim().toUpperCase();
  if (key) {
    const exact = entity.parts.find((p) => p.key.toUpperCase() === key);
    if (exact) return exact;
  }
  return entity.parts[0] ?? null;
}

export function resolveActivePartNumber(
  activePart: StreamEntity["parts"][number] | null,
): number {
  const m = (activePart?.key ?? "").match(/(\d+)/);
  return m ? Number(m[1]) : 1;
}

export function resolveEntityPlannedPaths(
  entity: StreamEntity,
  activeTarget: EntityDiffTarget | null,
  plannedPathsOverride?: readonly string[],
): string[] {
  if (plannedPathsOverride) return [...plannedPathsOverride];
  if (activeTarget?.kind === "merge") {
    const merged = new Set<string>(entity.paths);
    for (const part of entity.parts) {
      for (const p of part.paths ?? []) merged.add(p);
    }
    return [...merged];
  }
  const activePart = resolveActiveDiffPart(entity, activeTarget);
  return activePart?.paths?.length ? activePart.paths : entity.paths;
}

export function humanDiffFileTag(tag?: string): string {
  const s = (tag || "").trim().toLowerCase();
  if (s === "modified" || s === "m") return "изменён";
  if (s === "added" || s === "a" || s === "new") return "новый";
  if (s === "deleted" || s === "d" || s === "removed") return "удалён";
  if (s === "renamed" || s === "r") return "переим.";
  return tag || "изменён";
}

const OPENSPEC_PREVIEW_LIMIT = 140;
const referenceOpenSpecFiles = new WeakSet<MockDiffFile>();

function pluralLinesRu(n: number): string {
  const abs = Math.abs(n) % 100;
  const last = abs % 10;
  if (abs >= 11 && abs <= 14) return "строк";
  if (last === 1) return "строка";
  if (last >= 2 && last <= 4) return "строки";
  return "строк";
}

function splitOpenSpecLines(body: string): string[] {
  if (body.length === 0) return [];
  const normalized = body.replace(/\r\n/g, "\n");
  const withoutTrailingLf = normalized.endsWith("\n") ? normalized.slice(0, -1) : normalized;
  return withoutTrailingLf.split("\n");
}

function binaryDiffLabel(status?: string, patch?: string): string {
  const s = (status || "").trim().toLowerCase();
  if (s === "added" || s === "a" || s === "new") return "@@ Бинарный файл (добавлен) @@";
  if (s === "deleted" || s === "d" || s === "removed") return "@@ Бинарный файл (удалён) @@";
  if (s === "renamed" || s === "r") return "@@ Бинарный файл (переименован) @@";
  if (s === "modified" || s === "m") return "@@ Бинарный файл (изменён) @@";
  if (patch) {
    if (/^new file mode /m.test(patch) || /^Binary files \/dev\/null and /m.test(patch)) {
      return "@@ Бинарный файл (добавлен) @@";
    }
    if (/^deleted file mode /m.test(patch) || /^Binary files .+ and \/dev\/null differ/m.test(patch)) {
      return "@@ Бинарный файл (удалён) @@";
    }
  }
  return "@@ Бинарный файл @@";
}

interface PatchHeaderMetadata {
  oldMode?: string;
  newMode?: string;
  renameFrom?: string;
  renameTo?: string;
  copyFrom?: string;
  copyTo?: string;
}

function collectHeaderMetadataLine(meta: PatchHeaderMetadata, rawLine: string): void {
  const line = rawLine.replace(/\r$/, "");
  if (line.startsWith("old mode ")) {
    meta.oldMode = line.slice("old mode ".length).trim();
  } else if (line.startsWith("new mode ")) {
    meta.newMode = line.slice("new mode ".length).trim();
  } else if (line.startsWith("rename from ")) {
    meta.renameFrom = line.slice("rename from ".length);
  } else if (line.startsWith("rename to ")) {
    meta.renameTo = line.slice("rename to ".length);
  } else if (line.startsWith("copy from ")) {
    meta.copyFrom = line.slice("copy from ".length);
  } else if (line.startsWith("copy to ")) {
    meta.copyTo = line.slice("copy to ".length);
  }
}

function buildHeaderMetadataLines(meta: PatchHeaderMetadata): DiffLine[] {
  const out: DiffLine[] = [];
  if (meta.renameFrom !== undefined && meta.renameTo !== undefined) {
    out.push({ type: "hunk", text: `@@ переименование ${meta.renameFrom} → ${meta.renameTo} @@` });
  } else if (meta.renameFrom !== undefined) {
    out.push({ type: "hunk", text: `@@ rename from ${meta.renameFrom} @@` });
  } else if (meta.renameTo !== undefined) {
    out.push({ type: "hunk", text: `@@ rename to ${meta.renameTo} @@` });
  }
  if (meta.copyFrom !== undefined && meta.copyTo !== undefined) {
    out.push({ type: "hunk", text: `@@ копирование ${meta.copyFrom} → ${meta.copyTo} @@` });
  }
  if (meta.oldMode && meta.newMode) {
    out.push({ type: "hunk", text: `@@ режим ${meta.oldMode} → ${meta.newMode} @@` });
  } else if (meta.oldMode) {
    out.push({ type: "hunk", text: `@@ old mode ${meta.oldMode} @@` });
  } else if (meta.newMode) {
    out.push({ type: "hunk", text: `@@ new mode ${meta.newMode} @@` });
  }
  return out;
}

export function parsePatchToLines(
  patchText: string,
): { lines: DiffLine[]; additions: number; deletions: number } {
  const lines: DiffLine[] = [];
  const meta: PatchHeaderMetadata = {};
  let seenHunk = false;
  let oldLine = 1;
  let newLine = 1;
  let additions = 0;
  let deletions = 0;

  for (const line of patchText.split("\n")) {
    const hunkMatch = line.match(/^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/);
    if (hunkMatch) {
      if (!seenHunk) {
        lines.push(...buildHeaderMetadataLines(meta));
        seenHunk = true;
      }
      oldLine = Number(hunkMatch[1]);
      newLine = Number(hunkMatch[2]);
      lines.push({ type: "hunk", text: line });
      continue;
    }
    // Each patch covers one file. Before the first hunk, preserve substantive metadata only.
    if (!seenHunk) {
      collectHeaderMetadataLine(meta, line);
      continue;
    }
    if (line.startsWith("\\")) {
      const prev = lines[lines.length - 1];
      if (prev && prev.type !== "hunk") {
        prev.noNewline = true;
      }
      continue;
    }
    if (line.startsWith("+")) {
      additions++;
      lines.push({ type: "add", newLine: newLine++, text: line.slice(1) });
    } else if (line.startsWith("-")) {
      deletions++;
      lines.push({ type: "del", oldLine: oldLine++, text: line.slice(1) });
    } else if (line.startsWith(" ")) {
      lines.push({
        type: "ctx",
        oldLine: oldLine++,
        newLine: newLine++,
        text: line.slice(1),
      });
    }
  }

  if (!seenHunk) {
    lines.push(...buildHeaderMetadataLines(meta));
  }

  return { lines, additions, deletions };
}

export function buildRawDiffFiles({
  gitDiff,
  planDiff,
  openspecFiles,
  entityCode,
  isLive,
  demoDiffFixtures,
}: {
  gitDiff?: GitDiffResponse;
  planDiff?: PlanDiffResponse;
  openspecFiles: StreamEntity["openspecFiles"];
  entityCode: string;
  isLive: boolean;
  demoDiffFixtures: {
    diffs: MockDiffFile[];
    diffsByCode: Record<string, MockDiffFile[]>;
  } | null;
}): MockDiffFile[] {
  const out: MockDiffFile[] = [];
  const seenPaths = new Set<string>();
  const hasGitDiffResponse = Array.isArray(gitDiff?.files);

  if (gitDiff?.files?.length) {
    for (const f of gitDiff.files) {
      seenPaths.add(f.path);
      const parsed = parsePatchToLines(f.patch ?? "");
      const lines: DiffLine[] = [...parsed.lines];
      if (f.binary) {
        lines.push({ type: "hunk", text: binaryDiffLabel(f.status, f.patch) });
      } else if (f.truncated) {
        lines.push({
          type: "hunk",
          text: "@@ … патч файла усечён по лимиту размера @@",
        });
      } else if (lines.length === 0) {
        lines.push({ type: "hunk", text: `@@ ${humanDiffFileTag(f.status)} @@` });
      }
      out.push({
        filePath: f.path,
        additions: f.additions ?? parsed.additions,
        deletions: f.deletions ?? parsed.deletions,
        tag: humanDiffFileTag(f.status),
        lines,
      });
    }
  }

  if (planDiff?.files?.length) {
    for (const f of planDiff.files) {
      if (seenPaths.has(f.path)) continue;
      const parsed = parsePatchToLines(f.patch ?? "");
      if (parsed.lines.length > 0) {
        seenPaths.add(f.path);
        out.push({
          filePath: f.path,
          additions: parsed.additions,
          deletions: parsed.deletions,
          tag: humanDiffFileTag(f.status || "OpenSpec"),
          lines: parsed.lines,
        });
      }
    }
  }

  if (!hasGitDiffResponse && out.length === 0 && openspecFiles.length > 0) {
    for (const f of openspecFiles) {
      const allLines = splitOpenSpecLines(f.body);
      const totalLines = allLines.length;
      const previewLines = allLines.slice(0, OPENSPEC_PREVIEW_LIMIT);
      const hiddenLines = totalLines - previewLines.length;
      const headerText =
        totalLines > 0
          ? `@@ -0,0 +1,${totalLines} @@ OpenSpec`
          : "@@ -0,0 +0,0 @@ OpenSpec";
      const lines: DiffLine[] = [
        { type: "hunk", text: headerText },
        ...previewLines.map((text, idx) => ({
          type: "add" as const,
          newLine: idx + 1,
          text,
        })),
      ];
      if (hiddenLines > 0) {
        lines.push({
          type: "hunk",
          text: `@@ … скрыто ещё ${hiddenLines} ${pluralLinesRu(hiddenLines)} из ${totalLines} (полный текст во вкладке OpenSpec) @@`,
        });
      }
      const refFile: MockDiffFile = {
        filePath: f.path,
        additions: totalLines,
        deletions: 0,
        tag: "OpenSpec",
        lines,
      };
      referenceOpenSpecFiles.add(refFile);
      out.push(refFile);
    }
  }

  if (!isLive && !hasGitDiffResponse && out.length === 0 && demoDiffFixtures) {
    return demoDiffFixtures.diffsByCode[entityCode] ?? demoDiffFixtures.diffs;
  }

  return out;
}

export function computeEffectivePlanCheck({
  serverPlanCheck,
  activeTarget,
  activePartPaths,
  entityPaths,
  rawDiffFiles,
}: {
  serverPlanCheck?: PlanCheck;
  activeTarget: EntityDiffTarget | null;
  activePartPaths?: string[];
  entityPaths: string[];
  rawDiffFiles: MockDiffFile[];
}): PlanCheck | null {
  if (serverPlanCheck) return serverPlanCheck;
  if (activeTarget?.kind === "merge") return null;
  const allowed = (activePartPaths?.length ? activePartPaths : entityPaths)
    .map((p) => normalizeDiffPath(p))
    .filter(Boolean);
  const commitFiles = rawDiffFiles.filter((f) => !referenceOpenSpecFiles.has(f));
  if (allowed.length === 0 || commitFiles.length === 0) return null;
  const outside: string[] = [];
  for (const f of commitFiles) {
    const ok = allowed.some((rule) => matchesPlannedPath(f.filePath, rule));
    if (!ok) outside.push(f.filePath);
  }
  return {
    base: activeTarget?.base ?? "",
    pinned: 0,
    sha: activeTarget?.head ?? "",
    changed: commitFiles.length,
    outside,
    mismatches: [],
    directories: allowed,
  };
}
