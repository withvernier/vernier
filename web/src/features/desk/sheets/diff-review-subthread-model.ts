import {
  MAX_REVIEW_SUBTHREAD_HISTORY_TURNS,
  MAX_REVIEW_SUBTHREAD_TURN_TEXT_CHARS,
  type ReviewSubthreadAnchor,
  type ReviewSubthreadObservedFact,
  type ReviewSubthreadRequest,
  type ReviewSubthreadResponse,
  type ReviewSubthreadScope,
  type ReviewSubthreadTurn,
} from "@/api/desk/review-subthread";
import type { MockDiffFile } from "@/data/mock-desk-types";
import {
  type EntityDiffTarget,
  resolveTargetBlobOid,
} from "@/features/stream/stream-diff-comments";
import { normalizeDiffPath } from "./diff-flow-order";
import {
  type DiffHunkOption,
  extractDiffFileHunks,
  resolveNoteJumpLine,
} from "./diff-hunk-notes-model";

const FULL_GIT_SHA_RE = /^[0-9a-f]{40}([0-9a-f]{24})?$/i;
const FULL_FINGERPRINT_RE = /^[0-9a-f]{64}$/i;

export const CANONICAL_GROUNDING_SOURCES = [
  "git_snapshot",
  "decision_delta",
  "fact_sheet",
  "episode_trace",
  "write_blob_snapshot",
  "live_snapshot",
  "hunk_provenance",
  "evaluator",
  "specs",
] as const;

export const GROUNDING_SOURCE_DISPLAY_NAMES: Record<string, string> = {
  git_snapshot: "git_snapshot",
  decision_delta: "decision_delta",
  fact_sheet: "FactSheet",
  episode_trace: "EpisodeTrace",
  write_blob_snapshot: "write_blob",
  live_snapshot: "live_snapshot",
  hunk_provenance: "HunkProvenance",
  evaluator: "Evaluator",
  specs: "OpenSpec/ADR",
  spec: "OpenSpec/ADR",
};

export interface ReviewSubthreadAnchorDraft {
  scopeKind: ReviewSubthreadScope;
  part?: string;
  requestId?: number;
  compareRequestId?: number;
  repo?: string;
  treeSha?: string;
  filePath: string;
  blobOid?: string;
  hunkId: string;
  hunkHeader?: string;
  lineKey?: string;
}

export interface ReviewSubthreadExchange {
  id: string;
  question: string;
  dryRun: boolean;
  response: ReviewSubthreadResponse;
  createdAt: string;
}

export interface GroundingSourceStatusItem {
  key: string;
  displayName: string;
  status: string;
  observed: boolean;
}

export interface AnchorReadiness {
  ok: boolean;
  reason?: "missing_snapshot" | "missing_file";
}

export function isFullGitSha(value: string | undefined): boolean {
  return Boolean(value && FULL_GIT_SHA_RE.test(value.trim()));
}

export function shortSha(sha: string | undefined): string {
  const clean = sha?.trim() ?? "";
  return clean.length > 7 ? clean.slice(0, 7) : clean;
}

export function supportsDecisionDelta(
  target: EntityDiffTarget | null | undefined,
): boolean {
  if (!target) return false;
  return (
    target.kind === "decision_delta" ||
    (typeof target.priorDecisionRequestId === "number" &&
      target.priorDecisionRequestId > 0)
  );
}

export function resolveDefaultSubthreadFilePath(
  diffFiles: readonly MockDiffFile[],
  activeFilePath?: string,
): string {
  if (activeFilePath) {
    const clean = normalizeDiffPath(activeFilePath);
    const matched = diffFiles.find(
      (file) => normalizeDiffPath(file.filePath) === clean,
    );
    if (matched) return normalizeDiffPath(matched.filePath);
  }
  return diffFiles[0] ? normalizeDiffPath(diffFiles[0].filePath) : "";
}

export function resolveDefaultScopeKind(
  target: EntityDiffTarget | null | undefined,
  diffFiles: readonly MockDiffFile[],
  activeFilePath?: string,
): ReviewSubthreadScope {
  if (target?.kind === "decision_delta") return "decision_delta";
  const defaultPath = resolveDefaultSubthreadFilePath(diffFiles, activeFilePath);
  if (defaultPath) {
    const file = diffFiles.find(
      (candidate) => normalizeDiffPath(candidate.filePath) === defaultPath,
    );
    if (file && extractDiffFileHunks(file).length > 0) return "hunk";
    return "file";
  }
  return supportsDecisionDelta(target) ? "decision_delta" : "file";
}

export function resolveSubthreadAnchorDraft(params: {
  scopeKind: ReviewSubthreadScope;
  activeTarget: EntityDiffTarget | null;
  filePath: string;
  hunks: readonly DiffHunkOption[];
  selectedHunkId: string;
}): ReviewSubthreadAnchorDraft {
  const { scopeKind, activeTarget, filePath, hunks, selectedHunkId } = params;
  const cleanPath = normalizeDiffPath(filePath);
  const chosenHunk =
    scopeKind === "hunk"
      ? hunks.find((h) => h.id === selectedHunkId)
      : undefined;
  const rawTreeSha = activeTarget?.treeSha?.trim();
  const validTreeSha = isFullGitSha(rawTreeSha)
    ? rawTreeSha!.toLowerCase()
    : undefined;
  const rawBlob = cleanPath
    ? resolveTargetBlobOid(activeTarget, cleanPath)
    : undefined;
  const validBlob = isFullGitSha(rawBlob) ? rawBlob!.toLowerCase() : undefined;

  return {
    scopeKind,
    part: activeTarget?.partKey?.trim() || undefined,
    requestId:
      typeof activeTarget?.requestId === "number" && activeTarget.requestId > 0
        ? activeTarget.requestId
        : undefined,
    compareRequestId:
      typeof activeTarget?.priorDecisionRequestId === "number" &&
      activeTarget.priorDecisionRequestId > 0
        ? activeTarget.priorDecisionRequestId
        : undefined,
    repo: activeTarget?.repo?.trim() || undefined,
    treeSha: validTreeSha,
    filePath: cleanPath,
    blobOid: validBlob,
    hunkId: chosenHunk?.id ?? "",
    hunkHeader: chosenHunk?.hunkHeader,
    lineKey: chosenHunk?.lineKey,
  };
}

export function checkAnchorReadiness(
  draft: Pick<
    ReviewSubthreadAnchorDraft,
    "scopeKind" | "filePath" | "requestId" | "treeSha"
  >,
): AnchorReadiness {
  const hasSnapshot = Boolean(
    (typeof draft.requestId === "number" && draft.requestId > 0) ||
      isFullGitSha(draft.treeSha),
  );
  if (!hasSnapshot) {
    return { ok: false, reason: "missing_snapshot" };
  }
  if (
    (draft.scopeKind === "hunk" || draft.scopeKind === "file") &&
    !draft.filePath.trim()
  ) {
    return { ok: false, reason: "missing_file" };
  }
  return { ok: true };
}

export function buildEphemeralHistory(
  exchanges: readonly ReviewSubthreadExchange[],
  maxTurns = MAX_REVIEW_SUBTHREAD_HISTORY_TURNS,
): ReviewSubthreadTurn[] {
  const turns: ReviewSubthreadTurn[] = [];
  for (const exchange of exchanges) {
    if (exchange.dryRun || !exchange.response.executed) continue;
    const question = exchange.question
      .trim()
      .slice(0, MAX_REVIEW_SUBTHREAD_TURN_TEXT_CHARS);
    const summary = exchange.response.summary
      .trim()
      .slice(0, MAX_REVIEW_SUBTHREAD_TURN_TEXT_CHARS);
    if (question) turns.push({ role: "operator", text: question });
    if (summary) turns.push({ role: "advisor", text: summary });
  }
  if (maxTurns <= 0) return [];
  return turns.slice(-maxTurns);
}

export function buildReviewSubthreadRequestPayload(params: {
  draft: ReviewSubthreadAnchorDraft;
  question: string;
  exchanges: readonly ReviewSubthreadExchange[];
  dryRun?: boolean;
  hunkFingerprint?: string;
}): ReviewSubthreadRequest {
  const { draft, question, exchanges, dryRun, hunkFingerprint } = params;
  const payload: ReviewSubthreadRequest = {
    scope_kind: draft.scopeKind,
    question: question.trim(),
  };

  if (draft.part) payload.part = draft.part;
  if (draft.requestId) payload.request_id = draft.requestId;
  if (draft.repo) payload.repo = draft.repo;
  if (draft.treeSha && isFullGitSha(draft.treeSha)) {
    payload.tree_sha = draft.treeSha.toLowerCase();
  }

  if (draft.scopeKind === "decision_delta") {
    if (draft.compareRequestId) {
      payload.compare_request_id = draft.compareRequestId;
    }
    if (draft.filePath) {
      payload.file_path = draft.filePath;
      if (draft.blobOid && isFullGitSha(draft.blobOid)) {
        payload.blob_oid = draft.blobOid.toLowerCase();
      }
    }
  } else {
    if (draft.filePath) {
      payload.file_path = draft.filePath;
      if (draft.blobOid && isFullGitSha(draft.blobOid)) {
        payload.blob_oid = draft.blobOid.toLowerCase();
      }
    }
    if (draft.scopeKind === "hunk") {
      if (draft.hunkHeader) payload.hunk_header = draft.hunkHeader;
      if (draft.lineKey) payload.line_key = draft.lineKey;
      if (hunkFingerprint && FULL_FINGERPRINT_RE.test(hunkFingerprint.trim())) {
        payload.hunk_fingerprint = hunkFingerprint.trim().toLowerCase();
      }
    }
  }

  const history = buildEphemeralHistory(exchanges);
  if (history.length > 0) {
    payload.history = history;
  }
  if (dryRun) {
    payload.dry_run = true;
  }

  return payload;
}

export function formatGroundingSourceName(sourceKey: string): string {
  return GROUNDING_SOURCE_DISPLAY_NAMES[sourceKey] ?? sourceKey;
}

export function summarizeGroundingStatus(
  statusMap: Record<string, string> | undefined,
): GroundingSourceStatusItem[] {
  if (!statusMap) return [];
  const items: GroundingSourceStatusItem[] = [];
  const seen = new Set<string>();

  for (const key of CANONICAL_GROUNDING_SOURCES) {
    if (Object.hasOwn(statusMap, key)) {
      seen.add(key);
      const status = statusMap[key];
      items.push({
        key,
        displayName: formatGroundingSourceName(key),
        status,
        observed: status === "observed",
      });
    }
  }

  const extras = Object.keys(statusMap)
    .filter((key) => !seen.has(key))
    .sort((a, b) => a.localeCompare(b));
  for (const key of extras) {
    const status = statusMap[key];
    items.push({
      key,
      displayName: formatGroundingSourceName(key),
      status,
      observed: status === "observed",
    });
  }

  return items;
}

export function partitionObservedFacts(
  facts: readonly ReviewSubthreadObservedFact[],
): {
  cited: ReviewSubthreadObservedFact[];
  uncited: ReviewSubthreadObservedFact[];
} {
  const cited: ReviewSubthreadObservedFact[] = [];
  const uncited: ReviewSubthreadObservedFact[] = [];
  for (const fact of facts) {
    if (fact.cited) cited.push(fact);
    else uncited.push(fact);
  }
  return { cited, uncited };
}

export function formatAnchorSummary(
  anchor: ReviewSubthreadAnchor,
  wholeFileLabel: string,
): string {
  if (anchor.scope_kind === "decision_delta") {
    const deltaPart =
      anchor.compare_request_id && anchor.request_id
        ? `decision_delta #${anchor.compare_request_id} → #${anchor.request_id}`
        : anchor.request_id
          ? `decision_delta #${anchor.request_id}`
          : "decision_delta";
    return anchor.file_path ? `${deltaPart} · ${anchor.file_path}` : deltaPart;
  }
  if (anchor.file_path && anchor.hunk_header) {
    return `${anchor.file_path} · ${anchor.hunk_header}`;
  }
  if (anchor.file_path) {
    return `${anchor.file_path} (${wholeFileLabel})`;
  }
  if (anchor.request_id) {
    return `#${anchor.request_id}`;
  }
  return shortSha(anchor.tree_sha) || anchor.scope_kind;
}

export function resolveSubthreadJumpTarget(
  anchor: ReviewSubthreadAnchor,
  diffFiles: readonly MockDiffFile[],
): { filePath: string; lineNum?: number } | null {
  const cleanPath = anchor.file_path
    ? normalizeDiffPath(anchor.file_path)
    : "";
  if (!cleanPath) return null;
  const lineNum = resolveNoteJumpLine(
    {
      file_path: cleanPath,
      line_key: anchor.line_key,
      hunk_header: anchor.hunk_header,
    },
    diffFiles,
  );
  return { filePath: cleanPath, lineNum };
}
