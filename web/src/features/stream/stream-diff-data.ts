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

export function parsePatchToLines(
  patchText: string,
): { lines: DiffLine[]; additions: number; deletions: number } {
  const lines: DiffLine[] = [];
  let oldLine = 1;
  let newLine = 1;
  let additions = 0;
  let deletions = 0;

  for (const line of patchText.split("\n")) {
    const hunkMatch = line.match(/^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/);
    if (hunkMatch) {
      oldLine = Number(hunkMatch[1]);
      newLine = Number(hunkMatch[2]);
      lines.push({ type: "hunk", text: line });
      continue;
    }
    // Each patch covers one file. After the first hunk header, +++ and --- are content.
    if (lines.length === 0) continue;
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

  if (gitDiff?.files?.length) {
    for (const f of gitDiff.files) {
      seenPaths.add(f.path);
      const parsed = parsePatchToLines(f.patch ?? "");
      const lines: DiffLine[] = [...parsed.lines];
      if (f.binary && lines.length === 0) {
        lines.push({ type: "hunk", text: "@@ Бинарный файл (изменён) @@" });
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

  if (out.length === 0 && openspecFiles.length > 0) {
    for (const f of openspecFiles) {
      const rawLines = f.body.split("\n").slice(0, 140);
      out.push({
        filePath: f.path,
        additions: rawLines.length,
        deletions: 0,
        tag: "OpenSpec",
        lines: [
          { type: "hunk", text: `@@ -0,0 +1,${rawLines.length} @@ OpenSpec` },
          ...rawLines.map((text, idx) => ({
            type: "add" as const,
            newLine: idx + 1,
            text,
          })),
        ],
      });
    }
  }

  if (!isLive && out.length === 0 && demoDiffFixtures) {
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
  if (allowed.length === 0 || rawDiffFiles.length === 0) return null;
  const outside: string[] = [];
  for (const f of rawDiffFiles) {
    const ok = allowed.some((rule) => matchesPlannedPath(f.filePath, rule));
    if (!ok) outside.push(f.filePath);
  }
  return {
    base: activeTarget?.base ?? "",
    pinned: 0,
    sha: activeTarget?.head ?? "",
    changed: rawDiffFiles.length,
    outside,
    mismatches: [],
    directories: allowed,
  };
}
