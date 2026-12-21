import type { DiffLineAnnotation } from "@/components/ui/code-diff";
import type { StreamEntity } from "@/lib/stream-items";
import { normalizeDiffPath } from "./diff-flow-order";
import type { ReviewArtifact } from "./review-artifacts-model";

export type DiffMutationStatus = "killed" | "survived" | "timeout" | "error";
export type DiffMutationActionableStatus = "survived" | "timeout" | "error";

export interface DiffMutationFinding {
  id: string;
  file: string;
  line: number;
  kind: string;
  original: string;
  mutated: string;
  status: DiffMutationStatus;
}

export interface DiffMutationMarker {
  id: string;
  file: string;
  line: number;
  kind: string;
  original: string;
  mutated: string;
  status: DiffMutationActionableStatus;
}

export interface DiffMutationSummary {
  code?: string;
  baseRef?: string;
  score: number | null;
  generated: number;
  total: number;
  killed: number;
  survived: number;
  timedOut: number;
  errored: number;
  skipped: number;
  incomplete: boolean;
  failureReason: string;
  findings: DiffMutationFinding[];
  actionableFindings: DiffMutationMarker[];
  byFile: Map<string, Map<number, DiffMutationMarker[]>>;
}

const MUTATION_ARTIFACT_RE = /l4_mutation_failed|\bscenario=mutation\b|\bmutation_score\s*:/i;
const GO_FINDING_LINE_RE =
  /^-?\s*\[(killed|survived|timeout|error)\]\s+(.+?):(\d+)\s+\(([^)]+)\):\s*(.+)$/i;
const COMPACT_FINDING_LINE_RE =
  /^-?\s*(.+?):(\d+)\s+\[([^\]]+)\]\s+(.+?)\s+->\s+(.+?)\s+\((killed|survived|timeout|error)\)\s*$/i;
const SCORE_LINE_RE = /^mutation_score\s*:\s*([0-9]+(?:\.[0-9]+)?)(%?)/i;
const BASE_REF_LINE_RE = /^base_ref\s*:\s*(.+)$/i;
const FAILURE_REASON_LINE_RE = /^failure_reason\s*:\s*(.+)$/i;
const CODE_LINE_RE = /^code\s*:\s*(\S+)/i;
const FIRST_FAILURE_LINE_RE = /^first_failure\s*:\s*(.+)$/i;
const CAPTION_FIRST_FAILURE_RE = /\bfirst_failure=(.+)$/i;

const ACTIONABLE_PRIORITY: Record<DiffMutationActionableStatus, number> = {
  survived: 0,
  timeout: 1,
  error: 2,
};

function readQuotedSegment(
  src: string,
  start: number,
): { value: string; nextIndex: number } | null {
  if (src[start] !== '"') return null;
  let value = "";
  let i = start + 1;
  while (i < src.length) {
    const ch = src[i];
    if (ch === "\\") {
      const next = src[i + 1];
      if (next === undefined) return null;
      if (next === "n") value += "\n";
      else if (next === "r") value += "\r";
      else if (next === "t") value += "\t";
      else value += next;
      i += 2;
      continue;
    }
    if (ch === '"') return { value, nextIndex: i + 1 };
    value += ch;
    i += 1;
  }
  return null;
}

function unquoteToken(raw: string): string {
  const trimmed = raw.trim();
  if (trimmed.startsWith('"') && trimmed.endsWith('"') && trimmed.length >= 2) {
    const parsed = readQuotedSegment(trimmed, 0);
    if (parsed && parsed.nextIndex === trimmed.length) return parsed.value;
  }
  return trimmed;
}

function parseMutationOperatorPair(rest: string): [string, string] | null {
  const trimmed = rest.trim();
  if (trimmed.startsWith('"')) {
    const first = readQuotedSegment(trimmed, 0);
    if (first) {
      const afterArrow = trimmed.slice(first.nextIndex).trimStart();
      if (afterArrow.startsWith("->")) {
        const secondRaw = afterArrow.slice(2).trimStart();
        const second = readQuotedSegment(secondRaw, 0);
        if (second) return [first.value, second.value];
        return [first.value, unquoteToken(secondRaw)];
      }
    }
  }
  const arrowIdx = trimmed.indexOf(" -> ");
  if (arrowIdx >= 0) {
    return [unquoteToken(trimmed.slice(0, arrowIdx)), unquoteToken(trimmed.slice(arrowIdx + 4))];
  }
  return null;
}

function parseMutationFindingLine(line: string, index: number): DiffMutationFinding | null {
  const goMatch = GO_FINDING_LINE_RE.exec(line);
  if (goMatch) {
    const status = goMatch[1].toLowerCase() as DiffMutationStatus;
    const file = normalizeDiffPath(goMatch[2]);
    const lineNum = Number.parseInt(goMatch[3], 10);
    const kind = goMatch[4].trim();
    const pair = parseMutationOperatorPair(goMatch[5]);
    if (!file || !Number.isFinite(lineNum) || lineNum <= 0 || !pair) return null;
    return {
      id: `${file}:${lineNum}:${kind}:${status}:${index}`,
      file,
      line: lineNum,
      kind,
      original: pair[0],
      mutated: pair[1],
      status,
    };
  }

  const compactMatch = COMPACT_FINDING_LINE_RE.exec(line);
  if (!compactMatch) return null;
  const file = normalizeDiffPath(compactMatch[1]);
  const lineNum = Number.parseInt(compactMatch[2], 10);
  const kind = compactMatch[3].trim();
  const status = compactMatch[6].toLowerCase() as DiffMutationStatus;
  if (!file || !Number.isFinite(lineNum) || lineNum <= 0) return null;
  return {
    id: `${file}:${lineNum}:${kind}:${status}:${index}`,
    file,
    line: lineNum,
    kind,
    original: unquoteToken(compactMatch[4]),
    mutated: unquoteToken(compactMatch[5]),
    status,
  };
}

function normalizeScore(raw: number, isPercent: boolean): number | null {
  if (!Number.isFinite(raw) || raw < 0) return null;
  if (isPercent || raw > 1) return Math.min(1, raw / 100);
  return raw;
}

interface CounterPatch {
  score?: number | null;
  generated?: number;
  total?: number;
  killed?: number;
  survived?: number;
  timedOut?: number;
  errored?: number;
  skipped?: number;
  incomplete?: boolean;
}

function extractInlineCounters(line: string): CounterPatch | null {
  const patch: CounterPatch = {};
  let found = false;

  const numField = (pattern: RegExp): number | undefined => {
    const m = pattern.exec(line);
    if (!m) return undefined;
    const parsed = Number.parseInt(m[1], 10);
    return Number.isFinite(parsed) ? parsed : undefined;
  };

  const scoreMatch = /\bscore=([0-9]+(?:\.[0-9]+)?)(%?)/i.exec(line);
  if (scoreMatch) {
    patch.score = normalizeScore(Number.parseFloat(scoreMatch[1]), scoreMatch[2] === "%");
    found = true;
  }
  const generated = numField(/\bgenerated=(\d+)/i);
  if (generated !== undefined) { patch.generated = generated; found = true; }
  const total = numField(/\btotal=(\d+)/i);
  if (total !== undefined) { patch.total = total; found = true; }
  const killed = numField(/\bkilled=(\d+)/i);
  if (killed !== undefined) { patch.killed = killed; found = true; }
  const survived = numField(/\bsurvived=(\d+)/i);
  if (survived !== undefined) { patch.survived = survived; found = true; }
  const timedOut = numField(/\b(?:timed_out|timeout)=(\d+)/i);
  if (timedOut !== undefined) { patch.timedOut = timedOut; found = true; }
  const errored = numField(/\berrored=(\d+)/i);
  if (errored !== undefined) { patch.errored = errored; found = true; }
  const skipped = numField(/\bskipped=(\d+)/i);
  if (skipped !== undefined) { patch.skipped = skipped; found = true; }

  const incompleteMatch = /\bincomplete=(true|false)\b/i.exec(line);
  if (incompleteMatch) {
    patch.incomplete = incompleteMatch[1].toLowerCase() === "true";
    found = true;
  }
  return found ? patch : null;
}

function stripTrailingCounterSummary(rawReason: string): string {
  return rawReason.replace(/\s*\([^)]*\bkilled=\d+[^)]*\)\s*$/i, "").trim();
}

interface ParsedAcc {
  hasSignal: boolean;
  code?: string;
  baseRef?: string;
  score: number | null;
  generated?: number;
  total?: number;
  killed?: number;
  survived?: number;
  timedOut?: number;
  errored?: number;
  skipped?: number;
  incomplete: boolean;
  failureReason: string;
  firstFailureReason: string;
  findings: DiffMutationFinding[];
}

function applyCounterPatch(acc: ParsedAcc, patch: CounterPatch, overwrite: boolean) {
  if (patch.score !== undefined && (overwrite || acc.score === null)) acc.score = patch.score;
  if (patch.generated !== undefined && (overwrite || acc.generated === undefined)) acc.generated = patch.generated;
  if (patch.total !== undefined && (overwrite || acc.total === undefined)) acc.total = patch.total;
  if (patch.killed !== undefined && (overwrite || acc.killed === undefined)) acc.killed = patch.killed;
  if (patch.survived !== undefined && (overwrite || acc.survived === undefined)) acc.survived = patch.survived;
  if (patch.timedOut !== undefined && (overwrite || acc.timedOut === undefined)) acc.timedOut = patch.timedOut;
  if (patch.errored !== undefined && (overwrite || acc.errored === undefined)) acc.errored = patch.errored;
  if (patch.skipped !== undefined && (overwrite || acc.skipped === undefined)) acc.skipped = patch.skipped;
  if (patch.incomplete !== undefined && (overwrite || !acc.incomplete)) acc.incomplete = patch.incomplete;
}

function processMutationLine(acc: ParsedAcc, rawLine: string, inOutput: boolean) {
  const line = rawLine.trim();
  if (!line) return;

  if (!inOutput) {
    const codeMatch = CODE_LINE_RE.exec(line);
    if (codeMatch) {
      acc.code = codeMatch[1];
      if (codeMatch[1].toLowerCase() === "l4_mutation_failed") acc.hasSignal = true;
      return;
    }
    const ffMatch = FIRST_FAILURE_LINE_RE.exec(line);
    if (ffMatch) {
      acc.firstFailureReason = stripTrailingCounterSummary(ffMatch[1]);
      const patch = extractInlineCounters(ffMatch[1]);
      if (patch) applyCounterPatch(acc, patch, false);
      return;
    }
  }

  const scoreMatch = SCORE_LINE_RE.exec(line);
  if (scoreMatch) {
    acc.score = normalizeScore(Number.parseFloat(scoreMatch[1]), scoreMatch[2] === "%");
    acc.hasSignal = true;
    return;
  }

  const baseRefMatch = BASE_REF_LINE_RE.exec(line);
  if (baseRefMatch) {
    acc.baseRef = baseRefMatch[1].trim();
    return;
  }

  const reasonMatch = FAILURE_REASON_LINE_RE.exec(line);
  if (reasonMatch) {
    acc.failureReason = reasonMatch[1].trim();
    return;
  }

  const finding = parseMutationFindingLine(line, acc.findings.length);
  if (finding) {
    acc.findings.push(finding);
    acc.hasSignal = true;
    return;
  }

  const patch = extractInlineCounters(line);
  if (patch && (line.toLowerCase().startsWith("mutants:") || MUTATION_ARTIFACT_RE.test(line))) {
    applyCounterPatch(acc, patch, true);
    acc.hasSignal = true;
  }
}

function indexMutationFindings(findings: readonly DiffMutationFinding[]) {
  let derivedKilled = 0;
  let derivedSurvived = 0;
  let derivedTimedOut = 0;
  let derivedErrored = 0;
  const actionableFindings: DiffMutationMarker[] = [];
  const byFile = new Map<string, Map<number, DiffMutationMarker[]>>();

  for (const finding of findings) {
    if (finding.status === "killed") {
      derivedKilled += 1;
      continue;
    }
    if (finding.status === "survived") derivedSurvived += 1;
    else if (finding.status === "timeout") derivedTimedOut += 1;
    else derivedErrored += 1;

    const marker: DiffMutationMarker = { ...finding, status: finding.status };
    actionableFindings.push(marker);
    let fileLines = byFile.get(marker.file);
    if (!fileLines) {
      fileLines = new Map();
      byFile.set(marker.file, fileLines);
    }
    const lineList = fileLines.get(marker.line) ?? [];
    lineList.push(marker);
    fileLines.set(marker.line, lineList);
  }

  actionableFindings.sort((a, b) => {
    const prio = ACTIONABLE_PRIORITY[a.status] - ACTIONABLE_PRIORITY[b.status];
    if (prio !== 0) return prio;
    if (a.file !== b.file) return a.file < b.file ? -1 : 1;
    return a.line - b.line;
  });

  return { derivedKilled, derivedSurvived, derivedTimedOut, derivedErrored, actionableFindings, byFile };
}

export function parseMutationSummary(
  raw: string,
  fallbackCaption?: string,
): DiffMutationSummary | null {
  const acc: ParsedAcc = {
    hasSignal: false,
    score: null,
    incomplete: false,
    failureReason: "",
    firstFailureReason: "",
    findings: [],
  };

  let inOutput = false;
  for (const rawLine of raw.split(/\r?\n/)) {
    if (rawLine.trim() === "--- output ---") {
      inOutput = true;
      continue;
    }
    processMutationLine(acc, rawLine, inOutput);
  }

  if (fallbackCaption && MUTATION_ARTIFACT_RE.test(fallbackCaption)) {
    acc.hasSignal = true;
    if (!acc.code && /l4_mutation_failed/i.test(fallbackCaption)) {
      acc.code = "l4_mutation_failed";
    }
    const capFf = CAPTION_FIRST_FAILURE_RE.exec(fallbackCaption);
    if (capFf) {
      if (!acc.firstFailureReason) acc.firstFailureReason = stripTrailingCounterSummary(capFf[1]);
      const patch = extractInlineCounters(capFf[1]);
      if (patch) applyCounterPatch(acc, patch, false);
    }
  }

  if (!acc.hasSignal) return null;

  const indexed = indexMutationFindings(acc.findings);
  const killed = acc.killed ?? indexed.derivedKilled;
  const survived = acc.survived ?? indexed.derivedSurvived;
  const timedOut = acc.timedOut ?? indexed.derivedTimedOut;
  const errored = acc.errored ?? indexed.derivedErrored;
  const skipped = acc.skipped ?? 0;
  const total = acc.total ?? killed + survived + timedOut + errored;
  const generated = acc.generated ?? total + skipped;
  const score = acc.score ?? (generated > 0 ? killed / generated : null);

  return {
    code: acc.code,
    baseRef: acc.baseRef,
    score,
    generated,
    total,
    killed,
    survived,
    timedOut,
    errored,
    skipped,
    incomplete: acc.incomplete,
    failureReason: acc.failureReason || acc.firstFailureReason,
    findings: acc.findings,
    actionableFindings: indexed.actionableFindings,
    byFile: indexed.byFile,
  };
}

export function isMutationArtifact(artifact: Pick<ReviewArtifact, "kind" | "caption">): boolean {
  return artifact.kind !== "screenshot" && MUTATION_ARTIFACT_RE.test(artifact.caption ?? "");
}

export function extractInlineMutationText(
  entity: Pick<StreamEntity, "history" | "letters" | "markdownBody">,
): string | null {
  for (let i = entity.history.length - 1; i >= 0; i -= 1) {
    const reason = entity.history[i]?.reason ?? "";
    if (MUTATION_ARTIFACT_RE.test(reason)) return reason;
  }
  for (let i = entity.letters.length - 1; i >= 0; i -= 1) {
    const body = entity.letters[i]?.body ?? "";
    if (MUTATION_ARTIFACT_RE.test(body)) return body;
  }
  if (entity.markdownBody && MUTATION_ARTIFACT_RE.test(entity.markdownBody)) {
    return entity.markdownBody;
  }
  return null;
}

export function getMutationFileSet(summary: DiffMutationSummary | null): Set<string> {
  if (!summary) return new Set();
  return new Set(summary.byFile.keys());
}

export function buildMutationLineAnnotations(
  summary: DiffMutationSummary | null,
  badgeLabels: { survived: string; timeout: string; error: string },
): Map<string, Map<number, DiffLineAnnotation[]>> {
  const result = new Map<string, Map<number, DiffLineAnnotation[]>>();
  if (!summary) return result;

  for (const [filePath, linesMap] of summary.byFile.entries()) {
    const annByLine = new Map<number, DiffLineAnnotation[]>();
    for (const [lineNum, markers] of linesMap.entries()) {
      annByLine.set(
        lineNum,
        markers.map((marker) => ({
          id: marker.id,
          tone: marker.status === "survived" ? "danger" : "warning",
          label:
            marker.status === "survived"
              ? badgeLabels.survived
              : marker.status === "timeout"
                ? badgeLabels.timeout
                : badgeLabels.error,
          detail: `${marker.original} -> ${marker.mutated}`,
          status: marker.status,
          kind: marker.kind,
          original: marker.original,
          mutated: marker.mutated,
        })),
      );
    }
    if (annByLine.size > 0) result.set(filePath, annByLine);
  }
  return result;
}
