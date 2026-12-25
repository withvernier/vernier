import type { StateSnapshot } from "@/api/generated/model";
import type { DeskDiffComment, RawDeskData } from "@/api/desk/types";
import type { DiffLine, InlineComment } from "@/components/ui/code-diff";
import type { MockDiffFile } from "@/data/mock-desk-types";
import { t } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";

export interface UnifiedRemark {
  id: string;
  source: "text" | "code";
  anchor: string;
  note: string;
  filePath?: string;
  lineNum?: number;
  lineKey?: string;
  commitSha?: string;
  sourceNoteId?: number;
}

export interface EntityGitDiffTarget {
  repo?: string;
  base?: string;
  head: string;
}

export interface EntityDiffTarget extends EntityGitDiffTarget {
  id: string;
  label: string;
  kind: "merge" | "oob" | "decision_delta" | "history" | "fallback";
  partKey?: string;
  requestId?: number;
  decision?: string;
  at?: string;
  priorDecision?: string;
  priorDecisionRequestId?: number;
  treeSha?: string;
  decisionBaselineBlobs?: Record<string, string>;
  currentFileBlobs?: Record<string, string>;
}

export interface DiffFocusTarget {
  partKey?: string;
  commitSha?: string;
  requestId?: number;
  filePath?: string;
  lineNum?: number;
  section?: "summary" | "diff";
  seq?: number;
}

export interface PendingPlanCheckParams {
  planRequestId: number;
  planRev: number;
  artifactRef: string;
}

const GIT_SHA_RE = /^[0-9a-f]{7,64}$/i;
const MIN_SHORT_SHA_LEN = 7;

function commitShaMatches(a?: string, b?: string): boolean {
  const left = a?.trim().toLowerCase() ?? "";
  const right = b?.trim().toLowerCase() ?? "";
  if (!left || !right) return false;
  if (left === right) return true;
  if (left.length < MIN_SHORT_SHA_LEN || right.length < MIN_SHORT_SHA_LEN) return false;
  if (left.length === right.length) return false;
  return left.length < right.length ? right.startsWith(left) : left.startsWith(right);
}

export function collectEntityDiffTargets(entity: StreamEntity): EntityDiffTarget[] {
  const targets: EntityDiffTarget[] = [];
  const seen = new Set<string>();

  const pushTarget = (t: EntityDiffTarget) => {
    const dedupeKey = `${t.kind}:${t.partKey ?? ""}:${t.base?.toLowerCase() ?? ""}..${t.head.toLowerCase()}`;
    if (seen.has(dedupeKey)) return;
    seen.add(dedupeKey);
    targets.push(t);
  };

  const merge = entity.liveRef?.merge;
  if (merge?.sha && GIT_SHA_RE.test(merge.sha.trim())) {
    const head = merge.sha.trim();
    const isThreeWayDiverged =
      (merge.mergeMode ?? "").trim().toLowerCase() === "three_way" &&
      (merge.commits?.length ?? 0) <= 1;
    const matchedHistBase = entity.history
      .find((h) => h.commitSha?.trim().toLowerCase() === head.toLowerCase())
      ?.baseSha?.trim();
    const rawBase = isThreeWayDiverged
      ? matchedHistBase
      : merge.targetHead?.trim();
    const base = rawBase && GIT_SHA_RE.test(rawBase) ? rawBase : undefined;
    pushTarget({
      id: `merge:${head}`,
      label: "Слияние A4",
      kind: "merge",
      repo: merge.repo || undefined,
      base,
      head,
    });
  }

  if (entity.oobCommit?.commitSha && GIT_SHA_RE.test(entity.oobCommit.commitSha.trim())) {
    const head = entity.oobCommit.commitSha.trim();
    const rawBase = entity.oobCommit.parentSha?.trim();
    const base = rawBase && GIT_SHA_RE.test(rawBase) ? rawBase : undefined;
    pushTarget({
      id: `oob:${head}`,
      label: `OOB · ${head.slice(0, 7)}`,
      kind: "oob",
      repo: entity.oobCommit.repo || undefined,
      base,
      head,
    });
  }

  appendHistoryDiffTargets(entity.history, pushTarget);

  if (targets.length === 0) {
    const fallbackSha = entity.sha?.trim();
    if (fallbackSha && GIT_SHA_RE.test(fallbackSha)) {
      pushTarget({
        id: `sha:${fallbackSha}`,
        label: fallbackSha.slice(0, 7),
        kind: "fallback",
        head: fallbackSha,
      });
    }
  }

  return targets;
}

function appendHistoryDiffTargets(
  history: StreamEntity["history"],
  pushTarget: (t: EntityDiffTarget) => void,
) {
  const validHistory = history.filter(
    (h) => Boolean(h.commitSha && GIT_SHA_RE.test(h.commitSha.trim())),
  );
  const partKeyCounts = new Map<string, number>();
  for (const h of validHistory) {
    if (h.key) {
      partKeyCounts.set(h.key, (partKeyCounts.get(h.key) ?? 0) + 1);
    }
  }

  const latestByPart = new Set<string>();
  for (const h of validHistory) {
    const head = h.commitSha!.trim();
    const rawBase = h.baseSha?.trim();
    const base = rawBase && GIT_SHA_RE.test(rawBase) ? rawBase : undefined;
    const partKey = h.key?.trim() || undefined;
    const duplicateKey = partKey ? (partKeyCounts.get(partKey) ?? 0) > 1 : false;
    const label = partKey
      ? duplicateKey
        ? `${partKey} · ${head.slice(0, 7)}`
        : partKey
      : head.slice(0, 7);

    const priorDecided = partKey
      ? validHistory.find(
          (cand) =>
            cand.id < h.id &&
            cand.key?.trim() === partKey &&
            (cand.decision === "return" || cand.decision === "approve") &&
            Boolean(cand.gitSnapshot?.treeSha),
        )
      : undefined;

    const isLatestForPart = partKey ? !latestByPart.has(partKey) : false;
    if (partKey) latestByPart.add(partKey);

    if (
      isLatestForPart &&
      !h.decision &&
      priorDecided?.gitSnapshot?.treeSha &&
      h.gitSnapshot?.treeSha &&
      GIT_SHA_RE.test(priorDecided.gitSnapshot.treeSha) &&
      GIT_SHA_RE.test(h.gitSnapshot.treeSha)
    ) {
      pushTarget({
        id: `since-decision:${h.id}:${priorDecided.id}`,
        label: `${partKey} · Δ`,
        kind: "decision_delta",
        partKey,
        requestId: h.id,
        decision: h.decision || undefined,
        at: h.at || undefined,
        repo: h.repo || h.gitSnapshot.repo || undefined,
        base: priorDecided.gitSnapshot.treeSha,
        head: h.gitSnapshot.treeSha,
        priorDecision: priorDecided.decision,
        priorDecisionRequestId: priorDecided.id,
        treeSha: h.gitSnapshot.treeSha,
        decisionBaselineBlobs: priorDecided.gitSnapshot.fileBlobs,
        currentFileBlobs: h.gitSnapshot.fileBlobs,
      });
    }

    pushTarget({
      id: `hist:${h.id}:${partKey ?? head.slice(0, 7)}`,
      label,
      kind: "history",
      partKey,
      requestId: h.id,
      decision: h.decision || undefined,
      at: h.at || undefined,
      repo: h.repo || undefined,
      base,
      head,
      priorDecision: priorDecided?.decision,
      priorDecisionRequestId: priorDecided?.id,
      treeSha: h.gitSnapshot?.treeSha,
      decisionBaselineBlobs: priorDecided?.gitSnapshot?.fileBlobs,
      currentFileBlobs: h.gitSnapshot?.fileBlobs,
    });
  }
}

export function computeStaleFileSet(target: EntityDiffTarget | null | undefined): Set<string> {
  const stale = new Set<string>();
  const baseline = target?.decisionBaselineBlobs;
  const current = target?.currentFileBlobs;
  if (!baseline || !current) return stale;
  const allPaths = new Set([...Object.keys(baseline), ...Object.keys(current)]);
  for (const rawPath of allPaths) {
    if (baseline[rawPath] !== current[rawPath]) {
      stale.add(rawPath.replace(/^(\.\/)+/, "").replace(/^\/+/, ""));
    }
  }
  return stale;
}

export function resolveTargetBlobOid(
  target: EntityDiffTarget | null | undefined,
  filePath: string,
): string | undefined {
  const blobs = target?.currentFileBlobs;
  if (!blobs) return undefined;
  const normalized = filePath.trim().replace(/\\/g, "/").replace(/^(\.\/)+/, "").replace(/^\/+/, "");
  if (!normalized) return undefined;
  if (blobs[normalized]) return blobs[normalized];
  for (const [key, val] of Object.entries(blobs)) {
    const cleanKey = key.trim().replace(/\\/g, "/").replace(/^(\.\/)+/, "").replace(/^\/+/, "");
    if (cleanKey === normalized && val) return val;
  }
  return undefined;
}

export function parseLineNumberFromLineKey(lineKey: string | undefined): number | undefined {
  if (!lineKey) return undefined;
  const trimmed = lineKey.trim();
  const nMatch = /^n-(\d+)$/.exec(trimmed);
  if (nMatch) {
    const parsed = Number.parseInt(nMatch[1], 10);
    return parsed > 0 ? parsed : undefined;
  }
  const idx = trimmed.lastIndexOf(":");
  if (idx < 0 || idx + 1 >= trimmed.length) return undefined;
  const parsed = Number.parseInt(trimmed.slice(idx + 1).trim(), 10);
  return Number.isInteger(parsed) && parsed > 0 ? parsed : undefined;
}

export function resolveEntityGitDiffTarget(entity: StreamEntity): EntityGitDiffTarget | null {
  const first = collectEntityDiffTargets(entity)[0];
  if (!first) return null;
  const out: EntityGitDiffTarget = { head: first.head };
  if (first.repo) out.repo = first.repo;
  if (first.base) out.base = first.base;
  return out;
}

export function matchFocusTarget(
  targets: EntityDiffTarget[],
  focus?: DiffFocusTarget,
): EntityDiffTarget | undefined {
  if (!focus || targets.length === 0) return undefined;
  if (typeof focus.requestId === "number") {
    const byReq = targets.find((t) => t.requestId === focus.requestId);
    if (byReq) return byReq;
  }
  const keyUpper = focus.partKey?.trim().toUpperCase();
  if (focus.commitSha) {
    const shaMatches = targets.filter((t) => commitShaMatches(t.head, focus.commitSha));
    if (shaMatches.length > 0) {
      if (keyUpper) {
        const byShaAndPart = shaMatches.find(
          (t) => t.partKey?.trim().toUpperCase() === keyUpper,
        );
        if (byShaAndPart) return byShaAndPart;
      }
      return shaMatches[0];
    }
  }
  if (keyUpper) {
    const byPart = targets.find((t) => t.partKey?.trim().toUpperCase() === keyUpper);
    if (byPart) return byPart;
  }
  return undefined;
}

function matchesDiffLineNumber(line: DiffLine, lineNumber: number): boolean {
  if (line.type === "hunk") return false;
  return line.newLine === lineNumber || line.oldLine === lineNumber;
}

function resolveCommentLineKey(
  filePath: string,
  lineNumber: number,
  lineKey: string | undefined,
  files: MockDiffFile[],
): string {
  const file = files.find((f) => f.filePath === filePath);
  if (file) {
    if (lineKey && lineKey.startsWith(`${filePath}:`)) {
      const idx = Number(lineKey.slice(filePath.length + 1));
      if (
        Number.isInteger(idx) &&
        idx >= 0 &&
        idx < file.lines.length &&
        matchesDiffLineNumber(file.lines[idx], lineNumber)
      ) {
        return lineKey;
      }
    }
    const byNew = file.lines.findIndex(
      (l) => l.type !== "hunk" && l.newLine === lineNumber,
    );
    if (byNew >= 0) return `${filePath}:${byNew}`;
    const byOld = file.lines.findIndex(
      (l) => l.type !== "hunk" && l.oldLine === lineNumber,
    );
    if (byOld >= 0) return `${filePath}:${byOld}`;
    return `n-${lineNumber}`;
  }
  return lineKey || `n-${lineNumber}`;
}

export function buildDiffCommentsByFile(
  remarks: UnifiedRemark[],
  entity: StreamEntity,
  activeTarget: EntityDiffTarget | null,
  diffFiles: MockDiffFile[],
): Record<string, InlineComment[]> {
  const map: Record<string, InlineComment[]> = {};
  const persisted: DeskDiffComment[] = [];
  const activeHead = activeTarget?.head?.trim().toLowerCase();
  for (const h of entity.history) {
    if (!h.diffComments?.length) continue;
    const matchReq = activeTarget?.requestId !== undefined && h.id === activeTarget.requestId;
    const matchSha = Boolean(activeHead && commitShaMatches(h.commitSha, activeHead));
    if (matchReq || matchSha || !activeTarget) persisted.push(...h.diffComments);
  }
  for (const dc of persisted) {
    const list = map[dc.filePath] ?? [];
    list.push({
      id: `srv-${dc.id}`,
      filePath: dc.filePath,
      lineKey: resolveCommentLineKey(dc.filePath, dc.lineNumber, dc.lineKey, diffFiles),
      lineNumber: dc.lineNumber,
      commitSha: dc.commitSha,
      readOnly: true,
      author: dc.author || "Вы",
      text: dc.body,
      time: t("diff.commentReturnA3"),
    });
    map[dc.filePath] = list;
  }
  for (const r of remarks) {
    if (r.source !== "code" || !r.filePath) continue;
    const remarkSha = r.commitSha?.trim();
    if (remarkSha && activeHead && !commitShaMatches(remarkSha, activeHead)) continue;
    const list = map[r.filePath] ?? [];
    list.push({
      id: r.id,
      filePath: r.filePath,
      lineKey: resolveCommentLineKey(r.filePath, r.lineNum ?? 1, r.lineKey, diffFiles),
      lineNumber: r.lineNum ?? 1,
      commitSha: r.commitSha ?? activeTarget?.head,
      author: "Вы",
      text: r.note,
      time: "черновик",
    });
    map[r.filePath] = list;
  }
  return map;
}

export function resolvePendingPlanCheckParams(
  entity: StreamEntity,
  snapshot?: StateSnapshot,
): PendingPlanCheckParams | null {
  const rawTasks = ((snapshot?.data as RawDeskData | undefined)?.tasks ?? []) as Array<{
    id?: string;
    number?: number;
    plan?: number | null;
    request?: number | null;
    verdict?: string | null;
    history?: Array<{
      id?: number | null;
      plan?: number | null;
      key?: string | null;
      decision?: string | null;
      ref?: string | null;
    }> | null;
  }>;
  if (rawTasks.length === 0) return null;
  const taskId = entity.taskItem?.id || entity.liveRef?.taskId;
  const rawTask = rawTasks.find(
    (t) =>
      (taskId && t.id === taskId) ||
      (typeof t.number === "number" && `VRN-${t.number}` === entity.code),
  );
  if (!rawTask || rawTask.verdict) return null;

  const planRequestId =
    typeof rawTask.request === "number" && rawTask.request > 0 ? rawTask.request : 0;
  const planEntry = (rawTask.history ?? []).find(
    (h) => h.id === planRequestId && !h.key && !h.decision,
  );
  const planRev =
    typeof rawTask.plan === "number" && rawTask.plan > 0
      ? rawTask.plan
      : typeof planEntry?.plan === "number" && planEntry.plan > 0
        ? planEntry.plan
        : 0;
  const artifactRef = planEntry?.ref?.trim() ?? "";
  if (planRequestId <= 0 || planRev <= 0 || !artifactRef) return null;

  return { planRequestId, planRev, artifactRef };
}
