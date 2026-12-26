import * as React from "react";
import { subscribeWithSelector } from "zustand/middleware";
import { createStore } from "zustand/vanilla";
import { getRevision, postAction, postWorkspace } from "@/api/generated/desk";
import type {
  Command,
  WorkspaceAction,
  WorkspaceEditor,
  WorkspaceResponse,
  WorkspaceRow,
} from "@/api/generated/model";
import { readScopedStorageItem, writeScopedStorageItem } from "@/lib/scoped-storage";
import { isConflictError, makeCommand } from "./commands";

export const WORKSPACE_EDITOR_PREF_KEY = "vernier.workspace.editor";

export function readPreferredEditor(): string {
  return readScopedStorageItem(WORKSPACE_EDITOR_PREF_KEY) ?? "";
}

export function writePreferredEditor(id: string): void {
  writeScopedStorageItem(WORKSPACE_EDITOR_PREF_KEY, id);
}

export interface RunHoldState {
  runId: number;
  taskCode?: string;
  part?: string;
  holdActive: boolean;
  leaseFingerprint?: string;
  checkpointTreeSha?: string;
  lastReleasedTreeSha?: string;
  lastChangedFiles?: string[];
  a0Invalidated?: boolean;
}

export interface RunHoldStoreState {
  byRunId: ReadonlyMap<number, RunHoldState>;
  version: number;
  setHold: (next: RunHoldState) => void;
  clearHold: (runId?: number) => void;
}

export const runHoldStore = createStore<RunHoldStoreState>()(
  subscribeWithSelector((set) => ({
    byRunId: new Map<number, RunHoldState>(),
    version: 0,
    setHold: (next) => {
      if (!Number.isSafeInteger(next.runId) || next.runId <= 0) return;
      set((state) => {
        const byRunId = new Map(state.byRunId);
        byRunId.set(next.runId, { ...byRunId.get(next.runId), ...next });
        return { byRunId, version: state.version + 1 };
      });
    },
    clearHold: (runId) =>
      set((state) => {
        if (runId === undefined) {
          if (state.byRunId.size === 0) return state;
          return { byRunId: new Map<number, RunHoldState>(), version: state.version + 1 };
        }
        if (!state.byRunId.has(runId)) return state;
        const byRunId = new Map(state.byRunId);
        byRunId.delete(runId);
        return { byRunId, version: state.version + 1 };
      }),
  })),
);

export function subscribeRunHoldStore(listener: () => void): () => void {
  return runHoldStore.subscribe((state) => state.version, () => listener());
}

export function getRunHoldState(runId: number): RunHoldState | undefined {
  return runHoldStore.getState().byRunId.get(runId);
}

export function isRunHeld(runId: number, serverHoldActive?: boolean): boolean {
  const override = getRunHoldState(runId);
  return override !== undefined ? override.holdActive : Boolean(serverHoldActive);
}

export function setRunHoldState(next: RunHoldState): void {
  runHoldStore.getState().setHold(next);
}

export function clearRunHoldState(runId?: number): void {
  runHoldStore.getState().clearHold(runId);
}

export function applyHoldLeaseSSEEvent(event: {
  kind?: string;
  run?: number;
  task?: string;
  part?: string;
  lease_fingerprint?: string;
  reason?: string;
}): boolean {
  const kind = (event.kind ?? "").trim().toLowerCase();
  const runId = event.run ?? 0;
  if (kind !== "policy_lease_invalidated" || !Number.isSafeInteger(runId) || runId <= 0) {
    return false;
  }
  const reason = (event.reason ?? "").trim().toLowerCase();
  const fp = event.lease_fingerprint?.trim() || undefined;
  if (reason === "run_inactive") {
    clearRunHoldState(runId);
    return true;
  }
  const prev = getRunHoldState(runId);
  const nextHoldActive =
    reason === "hold_active"
      ? true
      : reason === "hold_released"
        ? false
        : prev?.holdActive ?? false;
  setRunHoldState({
    runId,
    taskCode: event.task?.trim() || prev?.taskCode,
    part: event.part?.trim() || prev?.part,
    holdActive: nextHoldActive,
    leaseFingerprint: fp ?? prev?.leaseFingerprint,
  });
  return true;
}

export function useRunHoldStoreVersion(): number {
  return React.useSyncExternalStore(
    subscribeRunHoldStore,
    () => runHoldStore.getState().version,
    () => runHoldStore.getState().version,
  );
}

export function useRunHoldState(
  runId: number | null | undefined,
  serverHoldActive?: boolean,
  serverLeaseFingerprint?: string | null,
): RunHoldState | null {
  const validRunId =
    runId && Number.isSafeInteger(runId) && runId > 0 ? runId : null;
  const getSlice = React.useCallback(
    () => (validRunId ? runHoldStore.getState().byRunId.get(validRunId) : undefined),
    [validRunId],
  );
  const override = React.useSyncExternalStore(
    subscribeRunHoldStore,
    getSlice,
    getSlice,
  );
  return React.useMemo(() => {
    if (!validRunId) return null;
    return {
      runId: validRunId,
      taskCode: override?.taskCode,
      part: override?.part,
      holdActive: override !== undefined ? override.holdActive : Boolean(serverHoldActive),
      leaseFingerprint: override?.leaseFingerprint ?? (serverLeaseFingerprint?.trim() || undefined),
      checkpointTreeSha: override?.checkpointTreeSha,
      lastReleasedTreeSha: override?.lastReleasedTreeSha,
      lastChangedFiles: override?.lastChangedFiles,
      a0Invalidated: override?.a0Invalidated,
    };
  }, [validRunId, override, serverHoldActive, serverLeaseFingerprint]);
}

export interface HoldCommandParams {
  task: string;
  part: string;
  run: number;
  rev: number;
  reason?: string;
  commandId?: string;
}

export function buildHoldEnterCommand(params: HoldCommandParams): Command {
  return makeCommand({
    Action: "hold_enter",
    Task: params.task.trim(),
    Part: params.part.trim(),
    Run: params.run,
    Rev: params.rev,
    Body: params.reason?.trim() ?? "",
    reason: params.reason?.trim() || undefined,
    command_id: params.commandId,
  });
}

export function buildHoldReleaseCommand(params: HoldCommandParams): Command {
  return makeCommand({
    Action: "hold_release",
    Task: params.task.trim(),
    Part: params.part.trim(),
    Run: params.run,
    Rev: params.rev,
    Body: params.reason?.trim() ?? "",
    reason: params.reason?.trim() || undefined,
    command_id: params.commandId,
  });
}

export class HoldEditorLaunchError extends Error {
  readonly holdActive = true;
  readonly runId: number;
  readonly part: string;
  readonly editorId: string;
  readonly rev: number;

  constructor(
    message: string,
    meta: { runId: number; part: string; editorId: string; rev: number },
  ) {
    super(message);
    this.name = "HoldEditorLaunchError";
    this.runId = meta.runId;
    this.part = meta.part;
    this.editorId = meta.editorId;
    this.rev = meta.rev;
  }
}

function extractStringField(res: unknown, keys: readonly string[]): string | undefined {
  if (!res || typeof res !== "object") return undefined;
  const rec = res as Record<string, unknown>;
  for (const key of keys) {
    const val = rec[key];
    if (typeof val === "string" && val.trim()) return val.trim();
  }
  return undefined;
}

function extractStringListField(res: unknown, keys: readonly string[]): string[] | undefined {
  if (!res || typeof res !== "object") return undefined;
  const rec = res as Record<string, unknown>;
  for (const key of keys) {
    const val = rec[key];
    if (Array.isArray(val)) {
      const items = val.filter((v): v is string => typeof v === "string" && v.trim().length > 0);
      return items;
    }
  }
  return undefined;
}

function extractNumberField(res: unknown, key: string): number | undefined {
  if (!res || typeof res !== "object") return undefined;
  const val = (res as Record<string, unknown>)[key];
  return typeof val === "number" && Number.isFinite(val) ? val : undefined;
}

function extractBooleanField(res: unknown, key: string): boolean | undefined {
  if (!res || typeof res !== "object") return undefined;
  const val = (res as Record<string, unknown>)[key];
  return typeof val === "boolean" ? val : undefined;
}

async function postHoldActionWithRetry(params: {
  build: (rev: number) => Command;
  initialRev?: number;
  executeAction: (cmd: Command) => Promise<unknown>;
  fetchRevision: () => Promise<number>;
}): Promise<{ response: unknown; rev: number }> {
  let rev = params.initialRev !== undefined ? params.initialRev : await params.fetchRevision();
  try {
    const response = await params.executeAction(params.build(rev));
    return { response, rev: extractNumberField(response, "rev") ?? rev + 1 };
  } catch (err) {
    if (!isConflictError(err)) throw err;
    rev = await params.fetchRevision();
    const response = await params.executeAction(params.build(rev));
    return { response, rev: extractNumberField(response, "rev") ?? rev + 1 };
  }
}

export function selectWorkspaceEditor(
  editors: readonly WorkspaceEditor[],
  preferred?: string,
): WorkspaceEditor | undefined {
  const codeEditors = editors.filter((e) => e.id !== "folder");
  const pool = codeEditors.length > 0 ? codeEditors : editors;
  const pref = preferred?.trim();
  if (pref) {
    const matched = pool.find((e) => e.id === pref) ?? editors.find((e) => e.id === pref);
    if (matched) return matched;
  }
  return pool[0];
}

export function selectWorkspaceRow(
  rows: readonly WorkspaceRow[],
  filter: { runId?: number; part?: string; branch?: string },
): WorkspaceRow | undefined {
  if (filter.runId && filter.runId > 0) {
    return rows.find(
      (r) =>
        r.run === filter.runId &&
        (!filter.part || r.part === filter.part) &&
        (!filter.branch || r.branch === filter.branch),
    );
  }
  if (filter.part) {
    const exact = rows.find((r) => r.part === filter.part && Boolean(r.head) && !r.blocked);
    if (exact) return exact;
    return rows.find((r) => r.part === filter.part);
  }
  return rows.find((r) => Boolean(r.head) && !r.blocked) ?? rows[0];
}

export interface OpenInEditorWithHoldParams {
  taskNumber: number;
  taskCode: string;
  part?: string;
  runId?: number;
  branch?: string;
  file?: string;
  line?: number;
  editorId?: string;
  preferredEditor?: string;
  currentRev?: number;
  alreadyHeld?: boolean;
  persistPreference?: boolean;
  requestWorkspace?: (action: WorkspaceAction) => Promise<WorkspaceResponse>;
  executeAction?: (cmd: Command) => Promise<unknown>;
  fetchRevision?: () => Promise<number>;
}

export interface OpenInEditorWithHoldResult {
  run: number;
  part: string;
  branch: string;
  editorId: string;
  editorName: string;
  file?: string;
  line?: number;
  rev: number;
  holdActive: true;
  holdEntered: boolean;
  leaseFingerprint?: string;
  checkpointTreeSha?: string;
  workspace: WorkspaceResponse;
}

async function ensureRunHoldEntered(params: {
  taskCode: string;
  row: WorkspaceRow;
  alreadyHeld: boolean;
  cleanFile?: string;
  validLine?: number;
  currentRev?: number;
  executeAction: (cmd: Command) => Promise<unknown>;
  fetchRevision: () => Promise<number>;
}): Promise<{
  rev: number;
  holdEntered: boolean;
  leaseFingerprint?: string;
  checkpointTreeSha?: string;
}> {
  const { taskCode, row, alreadyHeld, cleanFile, validLine, currentRev, executeAction, fetchRevision } = params;
  const prevState = getRunHoldState(row.run);
  let leaseFingerprint = prevState?.leaseFingerprint;
  let checkpointTreeSha = prevState?.checkpointTreeSha;
  const heldBefore = alreadyHeld || Boolean(row.holdActive) || isRunHeld(row.run, row.holdActive);

  if (heldBefore) {
    setRunHoldState({
      runId: row.run,
      taskCode,
      part: row.part,
      holdActive: true,
      leaseFingerprint,
      checkpointTreeSha,
    });
    return { rev: currentRev ?? 0, holdEntered: false, leaseFingerprint, checkpointTreeSha };
  }

  const enterReason = cleanFile
    ? validLine
      ? `open_in_editor:${cleanFile}:${validLine}`
      : `open_in_editor:${cleanFile}`
    : "open_in_editor";
  const entered = await postHoldActionWithRetry({
    initialRev: currentRev,
    executeAction,
    fetchRevision,
    build: (r) =>
      buildHoldEnterCommand({
        task: taskCode,
        part: row.part,
        run: row.run,
        rev: r,
        reason: enterReason,
      }),
  });
  leaseFingerprint =
    extractStringField(entered.response, ["lease_fingerprint", "leaseFingerprint"]) ??
    leaseFingerprint;
  checkpointTreeSha =
    extractStringField(entered.response, [
      "checkpoint_tree_sha",
      "tree_sha",
      "worktree_tree_sha",
    ]) ?? checkpointTreeSha;
  setRunHoldState({
    runId: row.run,
    taskCode,
    part: row.part,
    holdActive: true,
    leaseFingerprint,
    checkpointTreeSha,
  });
  return { rev: entered.rev, holdEntered: true, leaseFingerprint, checkpointTreeSha };
}

export async function openInEditorWithHold(
  params: OpenInEditorWithHoldParams,
): Promise<OpenInEditorWithHoldResult> {
  const {
    taskNumber, taskCode, part, runId, branch, file, line, editorId,
    preferredEditor = readPreferredEditor(), currentRev, alreadyHeld = false,
    persistPreference = true, requestWorkspace = postWorkspace,
    executeAction = postAction, fetchRevision = () => getRevision(),
  } = params;

  if (!Number.isSafeInteger(taskNumber) || taskNumber <= 0) {
    throw new Error("Invalid task number");
  }
  const cleanFile = file?.trim() || undefined;
  const validLine =
    cleanFile && typeof line === "number" && Number.isInteger(line) && line > 0 ? line : undefined;

  const listData = await requestWorkspace({ action: "list", task: taskNumber });
  const row = selectWorkspaceRow(listData.rows ?? [], { runId, part, branch });
  if (!row) throw new Error("Active worktree run is no longer available");
  if (row.blocked) throw new Error("Run requires operator review");
  if (!row.head) throw new Error("Worktree is unavailable");

  const tool = selectWorkspaceEditor(listData.editors ?? [], editorId || preferredEditor);
  if (!tool) throw new Error("No local editor is configured");

  const entered = await ensureRunHoldEntered({
    taskCode, row, alreadyHeld, cleanFile, validLine, currentRev, executeAction, fetchRevision,
  });

  let workspace: WorkspaceResponse;
  try {
    workspace = await requestWorkspace({
      action: "editor",
      task: taskNumber,
      run: row.run,
      head: row.head,
      editor: tool.id,
      ...(cleanFile ? { file: cleanFile } : {}),
      ...(validLine ? { line: validLine } : {}),
    });
  } catch (err) {
    const msg = err instanceof Error ? err.message : String(err);
    throw new HoldEditorLaunchError(msg, {
      runId: row.run,
      part: row.part,
      editorId: tool.id,
      rev: entered.rev,
    });
  }

  if (persistPreference) writePreferredEditor(tool.id);

  return {
    run: row.run,
    part: row.part,
    branch: row.branch,
    editorId: tool.id,
    editorName: tool.name,
    file: cleanFile,
    line: validLine,
    rev: entered.rev,
    holdActive: true,
    holdEntered: entered.holdEntered,
    leaseFingerprint: entered.leaseFingerprint,
    checkpointTreeSha: entered.checkpointTreeSha,
    workspace,
  };
}

export interface ReleaseRunHoldParams {
  taskCode: string;
  part: string;
  runId: number;
  currentRev?: number;
  reason?: string;
  executeAction?: (cmd: Command) => Promise<unknown>;
  fetchRevision?: () => Promise<number>;
}

export interface ReleaseRunHoldResult {
  run: number;
  part: string;
  rev: number;
  holdActive: false;
  checkpointTreeSha?: string;
  changedFiles: string[];
  leaseFingerprint?: string;
  a0Invalidated: boolean;
}

export async function releaseRunHold(
  params: ReleaseRunHoldParams,
): Promise<ReleaseRunHoldResult> {
  const {
    taskCode,
    part,
    runId,
    currentRev,
    reason,
    executeAction = postAction,
    fetchRevision = () => getRevision(),
  } = params;
  if (!Number.isSafeInteger(runId) || runId <= 0) {
    throw new Error("Invalid run id");
  }
  const released = await postHoldActionWithRetry({
    initialRev: currentRev,
    executeAction,
    fetchRevision,
    build: (rev) =>
      buildHoldReleaseCommand({
        task: taskCode,
        part,
        run: runId,
        rev,
        reason,
      }),
  });
  const checkpointTreeSha = extractStringField(released.response, [
    "checkpoint_tree_sha",
    "tree_sha",
    "worktree_tree_sha",
  ]);
  const changedFiles =
    extractStringListField(released.response, ["changed_files", "files", "paths"]) ?? [];
  const leaseFingerprint = extractStringField(released.response, [
    "lease_fingerprint",
    "leaseFingerprint",
  ]);
  const a0Invalidated =
    extractBooleanField(released.response, "a0_invalidated") ?? changedFiles.length > 0;

  setRunHoldState({
    runId,
    taskCode,
    part,
    holdActive: false,
    leaseFingerprint,
    lastReleasedTreeSha: checkpointTreeSha,
    lastChangedFiles: changedFiles,
    a0Invalidated,
  });

  return {
    run: runId,
    part,
    rev: released.rev,
    holdActive: false,
    checkpointTreeSha,
    changedFiles,
    leaseFingerprint,
    a0Invalidated,
  };
}
