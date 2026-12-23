export const CHIEF_STREAM_EVENT_TYPES = [
  "connected", "turn_start", "step", "text_delta", "usage", "turn_end",
] as const;

export type ChiefStreamEventType = (typeof CHIEF_STREAM_EVENT_TYPES)[number];

export type ChiefStreamStepKind =
  | "thinking" | "tool_start" | "tool_end" | "progress" | "cards_generating";

export interface ChiefStreamEvent {
  type: ChiefStreamEventType;
  seq?: number;
  turn_id?: number;
  session_id?: number;
  profile_id?: string;
  kind?: ChiefStreamStepKind;
  tool_name?: string;
  tool_use_id?: string;
  call_id?: string;
  id?: string;
  summary?: string;
  delta?: string;
  is_error?: boolean;
  input_tokens?: number;
  output_tokens?: number;
  model?: string;
  status?: string;
  turn_summary?: string;
  error_message?: string;
  ts?: string;
}

export type ChiefLivePhase =
  | "thinking" | "tools" | "streaming" | "cards_generating" | "cancelling" | "done";

export interface ChiefLiveStep {
  id: string;
  kind: "thinking" | "tool" | "progress" | "cards_generating";
  status: "running" | "done" | "error";
  callId?: string;
  toolName?: string;
  summary: string;
  rawText?: string;
  startedAt?: string;
  endedAt?: string;
  seq: number;
}

export interface ChiefLiveUsage {
  inputTokens: number;
  outputTokens: number;
  model?: string;
}

export interface ChiefLiveTurnState {
  turnId: number;
  sessionId?: number;
  profileId?: string;
  phase: ChiefLivePhase;
  status: "running" | "completed" | "failed" | "cancelled";
  steps: ChiefLiveStep[];
  streamedText: string;
  usage: ChiefLiveUsage | null;
  startedAtMs: number;
  endedAtMs?: number;
  errorMessage?: string;
  lastSeq: number;
}

export interface ChiefStreamReducerState {
  connected: boolean;
  activeTurnId: number | null;
  replayingTurnId: number | null;
  turns: Record<number, ChiefLiveTurnState>;
  lastSeqByTurn: Record<number, number>;
}

const VALID_EVENT_TYPES = new Set<string>(CHIEF_STREAM_EVENT_TYPES);
const VALID_STEP_KINDS = new Set<string>([
  "thinking", "tool_start", "tool_end", "progress", "cards_generating",
]);

function parseTsOrNow(iso: string | undefined, fallbackMs: number): number {
  if (!iso) return fallbackMs;
  const parsed = Date.parse(iso);
  return Number.isFinite(parsed) ? parsed : fallbackMs;
}

function normalizeFinishedStatus(raw?: string): "completed" | "failed" | "cancelled" {
  const value = (raw || "").trim().toLowerCase();
  if (value === "cancelled" || value === "canceled") return "cancelled";
  if (value === "failed" || value === "timed_out" || value === "error") return "failed";
  return "completed";
}

function mergeReplayedDelta(existing: string, delta: string, isReplaying: boolean): string {
  if (!isReplaying || !existing || !delta) return `${existing}${delta}`;
  if (delta.startsWith(existing)) return delta;
  const maxOverlap = Math.min(existing.length, delta.length);
  for (
    let idx = existing.indexOf(delta[0], existing.length - maxOverlap);
    idx !== -1;
    idx = existing.indexOf(delta[0], idx + 1)
  ) {
    if (delta.startsWith(existing.slice(idx))) {
      return `${existing}${delta.slice(existing.length - idx)}`;
    }
  }
  return `${existing}${delta}`;
}

function deriveActivePhase(
  steps: ReadonlyArray<ChiefLiveStep>,
  streamedText: string,
): Exclude<ChiefLivePhase, "cancelling" | "done"> {
  if (steps.some((s) => s.kind === "cards_generating" && s.status === "running")) {
    return "cards_generating";
  }
  if (steps.some((s) => s.kind === "tool" && s.status === "running")) return "tools";
  return streamedText.length > 0 ? "streaming" : "thinking";
}

function resolveLivePhase(
  phase: ChiefLivePhase,
  steps: ReadonlyArray<ChiefLiveStep>,
  streamedText: string,
): ChiefLivePhase {
  return phase === "cancelling" ? "cancelling" : deriveActivePhase(steps, streamedText);
}

function resolveToolCallId(ev: ChiefStreamEvent): string {
  for (const raw of [ev.tool_use_id, ev.call_id, ev.id]) {
    const trimmed = typeof raw === "string" ? raw.trim() : "";
    if (trimmed) return trimmed;
  }
  return "";
}

function findMatchingRunningToolIndex(
  steps: ReadonlyArray<ChiefLiveStep>,
  callId: string,
  toolName: string,
): number {
  let matchIdx = -1;
  for (let i = 0; i < steps.length; i += 1) {
    const item = steps[i];
    if (item.kind !== "tool" || item.status !== "running") continue;
    if (callId) {
      if (item.callId === callId) return i;
      continue;
    }
    if (toolName && item.toolName !== toolName) continue;
    if (matchIdx >= 0) return -1;
    matchIdx = i;
  }
  return matchIdx;
}

function closeRunningThinkingSteps(steps: ChiefLiveStep[], endedAt?: string): ChiefLiveStep[] {
  let changed = false;
  const next = steps.map((step) => {
    if (step.kind === "thinking" && step.status === "running") {
      changed = true;
      return { ...step, status: "done" as const, endedAt: endedAt || step.endedAt };
    }
    return step;
  });
  return changed ? next : steps;
}

function createTurnRecord(turnId: number, ev: ChiefStreamEvent, nowMs: number): ChiefLiveTurnState {
  return {
    turnId,
    sessionId: ev.session_id,
    profileId: ev.profile_id,
    phase: "thinking",
    status: "running",
    steps: [],
    streamedText: "",
    usage: null,
    startedAtMs: parseTsOrNow(ev.ts, nowMs),
    lastSeq: ev.seq ?? 0,
  };
}

function reduceThinkingStep(
  turn: ChiefLiveTurnState,
  ev: ChiefStreamEvent,
  seq: number,
  isReplaying: boolean,
): ChiefLiveTurnState {
  const delta = typeof ev.delta === "string" ? ev.delta : "";
  const incomingSummary = (ev.summary ?? "").trim();
  if (!delta && !incomingSummary) return turn;

  const steps = [...turn.steps];
  const last = steps[steps.length - 1];
  if (last && last.kind === "thinking" && last.status === "running") {
    let nextRaw = last.rawText ?? last.summary;
    if (delta) {
      nextRaw = mergeReplayedDelta(nextRaw, delta, isReplaying);
    } else if (incomingSummary) {
      nextRaw = incomingSummary;
    }
    steps[steps.length - 1] = {
      ...last,
      rawText: nextRaw,
      summary: nextRaw.trim() || incomingSummary || last.summary,
      seq: seq || last.seq,
    };
  } else {
    const raw = delta || incomingSummary;
    steps.push({
      id: `thinking-${seq || steps.length + 1}`,
      kind: "thinking",
      status: "running",
      summary: raw.trim(),
      rawText: raw,
      startedAt: ev.ts,
      seq,
    });
  }

  return { ...turn, steps, phase: resolveLivePhase(turn.phase, steps, turn.streamedText) };
}

function reduceToolEndStep(turn: ChiefLiveTurnState, ev: ChiefStreamEvent, seq: number): ChiefLiveTurnState {
  const steps = [...turn.steps];
  const callId = resolveToolCallId(ev);
  const toolName = (ev.tool_name ?? "").trim();
  const summary = (ev.summary ?? "").trim();
  const nextStatus: "done" | "error" = ev.is_error ? "error" : "done";
  const matchIdx = findMatchingRunningToolIndex(steps, callId, toolName);

  if (matchIdx >= 0) {
    const prev = steps[matchIdx];
    steps[matchIdx] = {
      ...prev,
      status: nextStatus,
      summary: summary && summary !== prev.toolName ? summary : prev.summary,
      endedAt: ev.ts,
    };
  } else {
    steps.push({
      id: `tool-${seq || steps.length + 1}`,
      kind: "tool",
      status: nextStatus,
      ...(callId ? { callId } : {}),
      toolName: toolName || undefined,
      summary: summary || toolName,
      startedAt: ev.ts,
      endedAt: ev.ts,
      seq,
    });
  }

  return { ...turn, steps, phase: resolveLivePhase(turn.phase, steps, turn.streamedText) };
}

function reduceStepEvent(
  turn: ChiefLiveTurnState,
  ev: ChiefStreamEvent,
  seq: number,
  isReplaying: boolean,
): ChiefLiveTurnState {
  if (ev.kind === "thinking") return reduceThinkingStep(turn, ev, seq, isReplaying);
  if (ev.kind === "tool_end") return reduceToolEndStep(turn, ev, seq);
  if (ev.kind === "tool_start") {
    const closed = closeRunningThinkingSteps(turn.steps, ev.ts);
    const callId = resolveToolCallId(ev);
    const toolName = (ev.tool_name ?? "").trim();
    const nextSteps: ChiefLiveStep[] = [
      ...closed,
      {
        id: `tool-${seq || closed.length + 1}`,
        kind: "tool",
        status: "running",
        ...(callId ? { callId } : {}),
        toolName: toolName || undefined,
        summary: (ev.summary ?? "").trim() || toolName,
        startedAt: ev.ts,
        seq,
      },
    ];
    return { ...turn, steps: nextSteps, phase: resolveLivePhase(turn.phase, nextSteps, turn.streamedText) };
  }
  if (ev.kind === "cards_generating") {
    const steps = [...closeRunningThinkingSteps(turn.steps, ev.ts)];
    const last = steps[steps.length - 1];
    const summary = (ev.summary ?? "").trim();
    if (last && last.kind === "cards_generating") {
      steps[steps.length - 1] = {
        ...last,
        status: "running",
        summary: summary || last.summary,
        seq: seq || last.seq,
      };
    } else {
      steps.push({
        id: `cards-${seq || steps.length + 1}`,
        kind: "cards_generating",
        status: "running",
        summary,
        startedAt: ev.ts,
        seq,
      });
    }
    return { ...turn, steps, phase: resolveLivePhase(turn.phase, steps, turn.streamedText) };
  }
  if (ev.kind === "progress") {
    const summary = (ev.summary ?? "").trim();
    if (!summary) return turn;
    return {
      ...turn,
      steps: [
        ...turn.steps,
        {
          id: `progress-${seq || turn.steps.length + 1}`,
          kind: "progress",
          status: ev.is_error ? "error" : "done",
          toolName: ev.tool_name?.trim() || undefined,
          summary,
          startedAt: ev.ts,
          endedAt: ev.ts,
          seq,
        },
      ],
    };
  }
  return turn;
}

export function buildChiefStreamUrl(params?: {
  turnId?: number | null;
  afterSeq?: number | null;
}): string {
  const sp = new URLSearchParams();
  if (params?.turnId && params.turnId > 0) sp.set("turn_id", String(params.turnId));
  if (params?.afterSeq && params.afterSeq > 0) sp.set("after_seq", String(params.afterSeq));
  const qs = sp.toString();
  return qs ? `/api/coordinator/chief/stream?${qs}` : "/api/coordinator/chief/stream";
}

export function parseChiefStreamEvent(
  rawData: unknown,
  fallbackType?: string,
): ChiefStreamEvent | null {
  if (typeof rawData !== "string" || !rawData.trim()) return null;
  try {
    const p = JSON.parse(rawData) as Record<string, unknown>;
    const rawType =
      typeof p.type === "string" && p.type.trim()
        ? p.type.trim()
        : (fallbackType ?? "").trim();
    if (!VALID_EVENT_TYPES.has(rawType)) return null;
    const rawKind = typeof p.kind === "string" ? p.kind.trim() : "";
    const toolUseId = typeof p.tool_use_id === "string" ? p.tool_use_id.trim() : "";
    const callId = typeof p.call_id === "string" ? p.call_id.trim() : "";
    const eventId = typeof p.id === "string" ? p.id.trim() : "";
    return {
      type: rawType as ChiefStreamEventType,
      seq: typeof p.seq === "number" ? p.seq : undefined,
      turn_id: typeof p.turn_id === "number" ? p.turn_id : undefined,
      session_id: typeof p.session_id === "number" ? p.session_id : undefined,
      profile_id: typeof p.profile_id === "string" ? p.profile_id : undefined,
      kind: VALID_STEP_KINDS.has(rawKind) ? (rawKind as ChiefStreamStepKind) : undefined,
      tool_name: typeof p.tool_name === "string" ? p.tool_name : undefined,
      ...(toolUseId ? { tool_use_id: toolUseId } : {}),
      ...(callId ? { call_id: callId } : {}),
      ...(eventId ? { id: eventId } : {}),
      summary: typeof p.summary === "string" ? p.summary : undefined,
      delta: typeof p.delta === "string" ? p.delta : undefined,
      is_error: typeof p.is_error === "boolean" ? p.is_error : undefined,
      input_tokens: typeof p.input_tokens === "number" ? p.input_tokens : undefined,
      output_tokens: typeof p.output_tokens === "number" ? p.output_tokens : undefined,
      model: typeof p.model === "string" ? p.model : undefined,
      status: typeof p.status === "string" ? p.status : undefined,
      turn_summary: typeof p.turn_summary === "string" ? p.turn_summary : undefined,
      error_message: typeof p.error_message === "string" ? p.error_message : undefined,
      ts: typeof p.ts === "string" ? p.ts : undefined,
    };
  } catch {
    return null;
  }
}

export function createInitialChiefStreamState(): ChiefStreamReducerState {
  return { connected: false, activeTurnId: null, replayingTurnId: null, turns: {}, lastSeqByTurn: {} };
}

export function reduceChiefStreamState(
  state: ChiefStreamReducerState,
  ev: ChiefStreamEvent,
  nowMs = Date.now(),
): ChiefStreamReducerState {
  if (ev.type === "connected") {
    const serverTurnId = typeof ev.turn_id === "number" && ev.turn_id > 0 ? ev.turn_id : null;
    const liveTurnId = serverTurnId !== null && state.turns[serverTurnId]?.phase === "done" ? null : serverTurnId;
    return {
      ...state,
      connected: true,
      activeTurnId: liveTurnId,
      replayingTurnId: liveTurnId !== null && Boolean(state.turns[liveTurnId]) ? liveTurnId : null,
    };
  }

  const turnId = typeof ev.turn_id === "number" && ev.turn_id > 0 ? ev.turn_id : (state.activeTurnId ?? 0);
  if (turnId <= 0) return state;

  const seq = typeof ev.seq === "number" && ev.seq > 0 ? ev.seq : 0;
  const prevSeq = state.lastSeqByTurn[turnId] ?? 0;
  const isReplaying = state.replayingTurnId === turnId;
  if (seq > 0 && seq <= prevSeq) {
    return seq === prevSeq && isReplaying ? { ...state, replayingTurnId: null } : state;
  }

  const prevTurn = state.turns[turnId];
  if (prevTurn?.phase === "done" && ev.type !== "turn_end" && ev.type !== "usage") {
    return isReplaying ? { ...state, replayingTurnId: null } : state;
  }

  const nextLastSeqByTurn =
    seq > 0 ? { ...state.lastSeqByTurn, [turnId]: seq } : state.lastSeqByTurn;
  const existing = prevTurn ?? createTurnRecord(turnId, ev, nowMs);
  let nextTurn: ChiefLiveTurnState = {
    ...existing,
    sessionId: ev.session_id || existing.sessionId,
    profileId: ev.profile_id || existing.profileId,
    lastSeq: seq > 0 ? seq : existing.lastSeq,
  };
  let nextActiveTurnId = state.activeTurnId;

  if (ev.type === "turn_start") {
    nextTurn = createTurnRecord(turnId, ev, nowMs);
    nextActiveTurnId = turnId;
  } else if (ev.type === "step") {
    nextTurn = reduceStepEvent(nextTurn, ev, seq, isReplaying);
    if (nextTurn.phase !== "done") nextActiveTurnId = turnId;
  } else if (ev.type === "text_delta" && ev.delta) {
    const closed = closeRunningThinkingSteps(nextTurn.steps, ev.ts);
    const streamedText = mergeReplayedDelta(nextTurn.streamedText, ev.delta, isReplaying);
    nextTurn = {
      ...nextTurn,
      steps: closed,
      streamedText,
      phase: resolveLivePhase(nextTurn.phase, closed, streamedText),
    };
    nextActiveTurnId = turnId;
  } else if (ev.type === "usage") {
    nextTurn = {
      ...nextTurn,
      usage: {
        inputTokens: ev.input_tokens ?? nextTurn.usage?.inputTokens ?? 0,
        outputTokens: ev.output_tokens ?? nextTurn.usage?.outputTokens ?? 0,
        model: ev.model || nextTurn.usage?.model,
      },
    };
  } else if (ev.type === "turn_end") {
    const finalSummary = ev.turn_summary?.trim();
    nextTurn = {
      ...nextTurn,
      phase: "done",
      status: normalizeFinishedStatus(ev.status),
      steps: nextTurn.steps.map((s) =>
        s.status === "running" ? { ...s, status: "done" as const, endedAt: ev.ts || s.endedAt } : s,
      ),
      streamedText: finalSummary || nextTurn.streamedText,
      errorMessage: ev.error_message || nextTurn.errorMessage,
      endedAtMs: parseTsOrNow(ev.ts, nowMs),
    };
    if (nextActiveTurnId === turnId) nextActiveTurnId = null;
  }

  return {
    ...state,
    activeTurnId: nextActiveTurnId,
    replayingTurnId: isReplaying ? null : state.replayingTurnId,
    turns: { ...state.turns, [turnId]: nextTurn },
    lastSeqByTurn: nextLastSeqByTurn,
  };
}

export function markTurnCancelling(
  state: ChiefStreamReducerState,
  turnId: number,
): ChiefStreamReducerState {
  const targetId = turnId > 0 ? turnId : (state.activeTurnId ?? 0);
  if (targetId <= 0) return state;
  const existing = state.turns[targetId];
  if (!existing || existing.phase === "done") return state;
  return {
    ...state,
    turns: { ...state.turns, [targetId]: { ...existing, phase: "cancelling" } },
  };
}

export function clearTurnCancelling(
  state: ChiefStreamReducerState,
  turnId: number,
): ChiefStreamReducerState {
  const targetId = turnId > 0 ? turnId : (state.activeTurnId ?? 0);
  if (targetId <= 0) return state;
  const existing = state.turns[targetId];
  if (!existing || existing.phase !== "cancelling") return state;

  const restoredPhase = deriveActivePhase(existing.steps, existing.streamedText);
  return {
    ...state,
    turns: { ...state.turns, [targetId]: { ...existing, phase: restoredPhase } },
  };
}

export function reconcileSettledTurns(
  state: ChiefStreamReducerState,
  settledTurns: ReadonlyArray<{ id: number; status: string }>,
): ChiefStreamReducerState {
  let changed = false;
  let nextTurns = state.turns;
  let nextActiveId = state.activeTurnId;
  let nextReplayingId = state.replayingTurnId;

  for (const item of settledTurns) {
    if (!item || item.id <= 0 || item.status === "running") continue;
    const live = nextTurns[item.id];
    if (!live || live.phase === "done") continue;
    if (!changed) {
      nextTurns = { ...state.turns };
      changed = true;
    }
    nextTurns[item.id] = {
      ...live,
      phase: "done",
      status: normalizeFinishedStatus(item.status),
      steps: live.steps.map((s) =>
        s.status === "running" ? { ...s, status: "done" as const } : s,
      ),
    };
    if (nextActiveId === item.id) nextActiveId = null;
    if (nextReplayingId === item.id) nextReplayingId = null;
  }

  return changed
    ? {
        ...state,
        turns: nextTurns,
        activeTurnId: nextActiveId,
        replayingTurnId: nextReplayingId,
      }
    : state;
}
