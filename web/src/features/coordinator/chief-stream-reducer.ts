export const CHIEF_STREAM_EVENT_TYPES = [
  "connected",
  "turn_start",
  "step",
  "text_delta",
  "usage",
  "turn_end",
] as const;

export type ChiefStreamEventType = (typeof CHIEF_STREAM_EVENT_TYPES)[number];

export type ChiefStreamStepKind =
  | "thinking"
  | "tool_start"
  | "tool_end"
  | "progress"
  | "cards_generating";

export interface ChiefStreamEvent {
  type: ChiefStreamEventType;
  seq?: number;
  turn_id?: number;
  session_id?: number;
  profile_id?: string;
  kind?: ChiefStreamStepKind;
  tool_name?: string;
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
  | "thinking"
  | "tools"
  | "streaming"
  | "cards_generating"
  | "cancelling"
  | "done";

export interface ChiefLiveStep {
  id: string;
  kind: "thinking" | "tool" | "progress" | "cards_generating";
  status: "running" | "done" | "error";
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
  "thinking",
  "tool_start",
  "tool_end",
  "progress",
  "cards_generating",
]);

function parseTsOrNow(iso: string | undefined, fallbackMs: number): number {
  if (!iso) return fallbackMs;
  const parsed = Date.parse(iso);
  return Number.isFinite(parsed) ? parsed : fallbackMs;
}

function normalizeFinishedStatus(
  raw?: string,
): "completed" | "failed" | "cancelled" {
  const value = (raw || "").trim().toLowerCase();
  if (value === "cancelled" || value === "canceled") return "cancelled";
  if (value === "failed" || value === "timed_out" || value === "error") {
    return "failed";
  }
  return "completed";
}

function closeRunningThinkingSteps(
  steps: ChiefLiveStep[],
  endedAt?: string,
): ChiefLiveStep[] {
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

function createTurnRecord(
  turnId: number,
  ev: ChiefStreamEvent,
  nowMs: number,
): ChiefLiveTurnState {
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
      nextRaw =
        isReplaying && nextRaw && delta.startsWith(nextRaw)
          ? delta
          : `${nextRaw}${delta}`;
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

  const nextPhase: ChiefLivePhase =
    turn.phase === "cancelling" || turn.phase === "cards_generating"
      ? turn.phase
      : turn.streamedText
        ? "streaming"
        : "thinking";
  return { ...turn, steps, phase: nextPhase };
}

function reduceToolEndStep(
  turn: ChiefLiveTurnState,
  ev: ChiefStreamEvent,
  seq: number,
): ChiefLiveTurnState {
  const steps = [...turn.steps];
  const toolName = (ev.tool_name ?? "").trim();
  const summary = (ev.summary ?? "").trim();
  const nextStatus: "done" | "error" = ev.is_error ? "error" : "done";

  let matchIdx = -1;
  for (let i = steps.length - 1; i >= 0; i -= 1) {
    const item = steps[i];
    if (item.kind !== "tool" || item.status !== "running") continue;
    if (!toolName || item.toolName === toolName) {
      matchIdx = i;
      break;
    }
  }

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
      toolName: toolName || undefined,
      summary: summary || toolName,
      startedAt: ev.ts,
      endedAt: ev.ts,
      seq,
    });
  }

  const hasRunningTool = steps.some(
    (item) => item.kind === "tool" && item.status === "running",
  );
  const nextPhase =
    turn.phase === "tools" && !hasRunningTool
      ? turn.streamedText
        ? "streaming"
        : "thinking"
      : turn.phase;
  return { ...turn, steps, phase: nextPhase };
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
    const toolName = (ev.tool_name ?? "").trim();
    const nextStep: ChiefLiveStep = {
      id: `tool-${seq || closed.length + 1}`,
      kind: "tool",
      status: "running",
      toolName: toolName || undefined,
      summary: (ev.summary ?? "").trim() || toolName,
      startedAt: ev.ts,
      seq,
    };
    return {
      ...turn,
      steps: [...closed, nextStep],
      phase: turn.phase === "cancelling" ? "cancelling" : "tools",
    };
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
    return {
      ...turn,
      steps,
      phase: turn.phase === "cancelling" ? "cancelling" : "cards_generating",
    };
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
    return {
      type: rawType as ChiefStreamEventType,
      seq: typeof p.seq === "number" ? p.seq : undefined,
      turn_id: typeof p.turn_id === "number" ? p.turn_id : undefined,
      session_id: typeof p.session_id === "number" ? p.session_id : undefined,
      profile_id: typeof p.profile_id === "string" ? p.profile_id : undefined,
      kind: VALID_STEP_KINDS.has(rawKind) ? (rawKind as ChiefStreamStepKind) : undefined,
      tool_name: typeof p.tool_name === "string" ? p.tool_name : undefined,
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
  return {
    connected: false,
    activeTurnId: null,
    replayingTurnId: null,
    turns: {},
    lastSeqByTurn: {},
  };
}

export function reduceChiefStreamState(
  state: ChiefStreamReducerState,
  ev: ChiefStreamEvent,
  nowMs = Date.now(),
): ChiefStreamReducerState {
  if (ev.type === "connected") {
    const serverTurnId =
      typeof ev.turn_id === "number" && ev.turn_id > 0 ? ev.turn_id : null;
    return {
      ...state,
      connected: true,
      activeTurnId: serverTurnId ?? state.activeTurnId,
      replayingTurnId:
        serverTurnId !== null && Boolean(state.turns[serverTurnId])
          ? serverTurnId
          : null,
    };
  }

  const turnId =
    typeof ev.turn_id === "number" && ev.turn_id > 0
      ? ev.turn_id
      : (state.activeTurnId ?? 0);
  if (turnId <= 0) return state;

  const seq = typeof ev.seq === "number" && ev.seq > 0 ? ev.seq : 0;
  if (seq > 0 && seq <= (state.lastSeqByTurn[turnId] ?? 0)) return state;

  const nextLastSeqByTurn =
    seq > 0 ? { ...state.lastSeqByTurn, [turnId]: seq } : state.lastSeqByTurn;
  const isReplaying = state.replayingTurnId === turnId;
  const existing = state.turns[turnId] ?? createTurnRecord(turnId, ev, nowMs);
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
    const streamedText =
      isReplaying && nextTurn.streamedText && ev.delta.startsWith(nextTurn.streamedText)
        ? ev.delta
        : `${nextTurn.streamedText}${ev.delta}`;
    const phase: ChiefLivePhase =
      nextTurn.phase === "cancelling" || nextTurn.phase === "cards_generating"
        ? nextTurn.phase
        : "streaming";
    nextTurn = { ...nextTurn, steps: closed, streamedText, phase };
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

  let restoredPhase: ChiefLivePhase = "thinking";
  if (
    existing.steps.some(
      (s) => s.kind === "cards_generating" && s.status === "running",
    )
  ) {
    restoredPhase = "cards_generating";
  } else if (
    existing.steps.some((s) => s.kind === "tool" && s.status === "running")
  ) {
    restoredPhase = "tools";
  } else if (existing.streamedText.length > 0) {
    restoredPhase = "streaming";
  }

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
  }

  return changed
    ? { ...state, turns: nextTurns, activeTurnId: nextActiveId }
    : state;
}
