import { describe, expect, it } from "bun:test";
import {
  clearTurnCancelling,
  createInitialChiefStreamState,
  markTurnCancelling,
  parseChiefStreamEvent,
  reconcileSettledTurns,
  reduceChiefStreamState,
  type ChiefStreamEvent,
  type ChiefStreamReducerState,
} from "@/features/coordinator/chief-stream-reducer";

function applyAll(
  events: ReadonlyArray<ChiefStreamEvent>,
  initial: ChiefStreamReducerState = createInitialChiefStreamState(),
): ChiefStreamReducerState {
  return events.reduce((s, ev) => reduceChiefStreamState(s, ev, 1000), initial);
}

describe("B14: reconnect overlap across intermediate steps", () => {
  it("strips suffix-prefix overlap when coalesced BC arrives after A, progress, B", () => {
    const live = applyAll([
      { type: "turn_start", turn_id: 8, seq: 1 },
      { type: "text_delta", turn_id: 8, seq: 2, delta: "A" },
      { type: "step", turn_id: 8, seq: 3, kind: "progress", summary: "Updating draft" },
      { type: "text_delta", turn_id: 8, seq: 4, delta: "B" },
      { type: "text_delta", turn_id: 8, seq: 5, delta: "C" },
    ]);

    const reconnected = applyAll([
      { type: "turn_start", turn_id: 8, seq: 1 },
      { type: "text_delta", turn_id: 8, seq: 2, delta: "A" },
      { type: "step", turn_id: 8, seq: 3, kind: "progress", summary: "Updating draft" },
      { type: "text_delta", turn_id: 8, seq: 4, delta: "B" },
      { type: "connected", turn_id: 8 },
      { type: "turn_start", turn_id: 8, seq: 1 },
      { type: "text_delta", turn_id: 8, seq: 2, delta: "A" },
      { type: "step", turn_id: 8, seq: 3, kind: "progress", summary: "Updating draft" },
      { type: "text_delta", turn_id: 8, seq: 5, delta: "BC" },
    ]);

    expect(live.turns[8].streamedText).toBe("ABC");
    expect(reconnected.turns[8].streamedText).toBe("ABC");
    expect(reconnected.replayingTurnId).toBeNull();
  });

  it("handles repeated suffix characters, single-group replay, and thinking overlap", () => {
    const repeated = applyAll([
      { type: "turn_start", turn_id: 8, seq: 1 },
      { type: "text_delta", turn_id: 8, seq: 2, delta: "AB" },
      { type: "step", turn_id: 8, seq: 3, kind: "progress", summary: "step" },
      { type: "text_delta", turn_id: 8, seq: 4, delta: "AB" },
      { type: "connected", turn_id: 8 },
      { type: "text_delta", turn_id: 8, seq: 5, delta: "ABC" },
    ]);
    expect(repeated.turns[8].streamedText).toBe("ABABC");

    const singleGroup = applyAll([
      { type: "turn_start", turn_id: 8, seq: 1 },
      { type: "text_delta", turn_id: 8, seq: 2, delta: "Plan:" },
      { type: "connected", turn_id: 8 },
      { type: "text_delta", turn_id: 8, seq: 3, delta: "Plan: run checks" },
    ]);
    expect(singleGroup.turns[8].streamedText).toBe("Plan: run checks");

    const thinkingOverlap = applyAll([
      { type: "turn_start", turn_id: 8, seq: 1 },
      { type: "step", turn_id: 8, seq: 2, kind: "thinking", delta: "AB" },
      { type: "connected", turn_id: 8 },
      { type: "step", turn_id: 8, seq: 3, kind: "thinking", delta: "BC" },
    ]);
    expect(thinkingOverlap.turns[8].steps[0].rawText).toBe("ABC");
  });
});

describe("B15: replay flag clears once all known replay events have been seen", () => {
  it("preserves identical live text_delta after full replay ending on seen seq", () => {
    const afterReplay = applyAll([
      { type: "turn_start", turn_id: 8, seq: 1 },
      { type: "text_delta", turn_id: 8, seq: 2, delta: "да " },
      { type: "step", turn_id: 8, seq: 3, kind: "progress", summary: "Updating draft" },
      { type: "connected", turn_id: 8 },
      { type: "turn_start", turn_id: 8, seq: 1 },
      { type: "text_delta", turn_id: 8, seq: 2, delta: "да " },
      { type: "step", turn_id: 8, seq: 3, kind: "progress", summary: "Updating draft" },
    ]);
    expect(afterReplay.replayingTurnId).toBeNull();

    const finalState = applyAll(
      [
        { type: "text_delta", turn_id: 8, seq: 4, delta: "да " },
        { type: "text_delta", turn_id: 8, seq: 5, delta: "ещё" },
      ],
      afterReplay,
    );
    expect(finalState.turns[8].streamedText).toBe("да да ещё");
    expect(finalState.lastSeqByTurn[8]).toBe(5);
  });

  it("preserves repeated live text_delta and thinking delta right after seen seq", () => {
    const textRepeated = applyAll([
      { type: "turn_start", turn_id: 7, seq: 1 },
      { type: "text_delta", turn_id: 7, seq: 2, delta: "ha" },
      { type: "connected", turn_id: 7 },
      { type: "turn_start", turn_id: 7, seq: 1 },
      { type: "text_delta", turn_id: 7, seq: 2, delta: "ha" },
      { type: "text_delta", turn_id: 7, seq: 3, delta: "ha" },
    ]);
    expect(textRepeated.turns[7].streamedText).toBe("haha");
    expect(textRepeated.replayingTurnId).toBeNull();

    const thinkingRepeated = applyAll([
      { type: "turn_start", turn_id: 7, seq: 1 },
      { type: "step", turn_id: 7, seq: 2, kind: "thinking", delta: "ha" },
      { type: "connected", turn_id: 7 },
      { type: "turn_start", turn_id: 7, seq: 1 },
      { type: "step", turn_id: 7, seq: 2, kind: "thinking", delta: "ha" },
      { type: "step", turn_id: 7, seq: 3, kind: "thinking", delta: "ha" },
    ]);
    expect(thinkingRepeated.turns[7].steps[0].rawText).toBe("haha");
  });
});

describe("B16: late events do not reactivate a completed turn", () => {
  it("ignores late text_delta and tool_start after reconcileSettledTurns while accepting turn_end and usage", () => {
    let state = applyAll([
      { type: "turn_start", turn_id: 7, seq: 1 },
      { type: "text_delta", turn_id: 7, seq: 2, delta: "A" },
    ]);
    state = reconcileSettledTurns(state, [{ id: 7, status: "completed" }]);
    expect(state.activeTurnId).toBeNull();
    expect(state.turns[7].phase).toBe("done");
    expect(state.turns[7].status).toBe("completed");

    const afterLateText = reduceChiefStreamState(
      state,
      { type: "text_delta", turn_id: 7, seq: 3, delta: "B" },
      1010,
    );
    expect(afterLateText.activeTurnId).toBeNull();
    expect(afterLateText.turns[7].phase).toBe("done");
    expect(afterLateText.turns[7].status).toBe("completed");
    expect(afterLateText.turns[7].streamedText).toBe("A");

    const afterLateTool = reduceChiefStreamState(
      state,
      { type: "step", turn_id: 7, seq: 3, kind: "tool_start", tool_name: "Read", summary: "tool: Read" },
      1020,
    );
    expect(afterLateTool.activeTurnId).toBeNull();
    expect(afterLateTool.turns[7].phase).toBe("done");
    expect(afterLateTool.turns[7].steps.some((s) => s.status === "running")).toBe(false);

    const afterLateUsage = reduceChiefStreamState(
      state,
      { type: "usage", turn_id: 7, seq: 3, input_tokens: 200, output_tokens: 50, model: "claude" },
      1025,
    );
    expect(afterLateUsage.activeTurnId).toBeNull();
    expect(afterLateUsage.turns[7].phase).toBe("done");
    expect(afterLateUsage.turns[7].usage).toEqual({
      inputTokens: 200,
      outputTokens: 50,
      model: "claude",
    });

    const afterLateTurnEnd = reduceChiefStreamState(
      afterLateUsage,
      { type: "turn_end", turn_id: 7, seq: 4, status: "completed", turn_summary: "ok" },
      1030,
    );
    expect(afterLateTurnEnd.activeTurnId).toBeNull();
    expect(afterLateTurnEnd.turns[7].phase).toBe("done");
    expect(afterLateTurnEnd.turns[7].status).toBe("completed");
    expect(afterLateTurnEnd.turns[7].streamedText).toBe("ok");
  });

  it("ignores late text_delta after turn_end and clears replayingTurnId on reconcile", () => {
    const finished = applyAll([
      { type: "turn_start", turn_id: 9, seq: 1 },
      { type: "text_delta", turn_id: 9, seq: 2, delta: "final" },
      { type: "turn_end", turn_id: 9, seq: 3, status: "completed", turn_summary: "final" },
      { type: "text_delta", turn_id: 9, seq: 4, delta: "late" },
    ]);
    expect(finished.activeTurnId).toBeNull();
    expect(finished.turns[9].phase).toBe("done");
    expect(finished.turns[9].streamedText).toBe("final");

    let replaying = applyAll([
      { type: "turn_start", turn_id: 10, seq: 1 },
      { type: "connected", turn_id: 10 },
    ]);
    expect(replaying.replayingTurnId).toBe(10);
    replaying = reconcileSettledTurns(replaying, [{ id: 10, status: "completed" }]);
    expect(replaying.activeTurnId).toBeNull();
    expect(replaying.replayingTurnId).toBeNull();
  });
});

describe("B17: connected without active turn clears stale activeTurnId", () => {
  it("clears activeTurnId when connected omits turn_id or sends turn_id=0", () => {
    const started = applyAll([{ type: "turn_start", turn_id: 7, seq: 1 }]);
    expect(started.activeTurnId).toBe(7);

    const noId = reduceChiefStreamState(started, { type: "connected" }, 1010);
    expect(noId.connected).toBe(true);
    expect(noId.activeTurnId).toBeNull();
    expect(noId.replayingTurnId).toBeNull();

    const zeroId = reduceChiefStreamState(started, { type: "connected", turn_id: 0 }, 1010);
    expect(zeroId.connected).toBe(true);
    expect(zeroId.activeTurnId).toBeNull();
    expect(zeroId.replayingTurnId).toBeNull();
  });

  it("does not reactivate an already finished turn on stale connected(turn_id)", () => {
    const done = applyAll([
      { type: "turn_start", turn_id: 7, seq: 1 },
      { type: "turn_end", turn_id: 7, seq: 2, status: "completed" },
      { type: "connected", turn_id: 7 },
    ]);
    expect(done.activeTurnId).toBeNull();
    expect(done.replayingTurnId).toBeNull();
  });
});

describe("B18: markTurnCancelling followed by clearTurnCancelling preserves phase", () => {
  it("keeps phase identical across mark and clear without intermediate events for all combinations", () => {
    const scenarios: Array<{ name: string; events: ChiefStreamEvent[]; expectedPhase: string }> = [
      {
        name: "thinking only",
        events: [{ type: "turn_start", turn_id: 7, seq: 1 }],
        expectedPhase: "thinking",
      },
      {
        name: "streaming only",
        events: [
          { type: "turn_start", turn_id: 7, seq: 1 },
          { type: "text_delta", turn_id: 7, seq: 2, delta: "hello" },
        ],
        expectedPhase: "streaming",
      },
      {
        name: "running tool followed by text_delta",
        events: [
          { type: "turn_start", turn_id: 7, seq: 1 },
          { type: "step", turn_id: 7, seq: 2, kind: "tool_start", tool_name: "Read", summary: "tool: Read" },
          { type: "text_delta", turn_id: 7, seq: 3, delta: "foo" },
        ],
        expectedPhase: "tools",
      },
      {
        name: "running tool followed by thinking",
        events: [
          { type: "turn_start", turn_id: 7, seq: 1 },
          { type: "step", turn_id: 7, seq: 2, kind: "tool_start", tool_name: "Read", summary: "tool: Read" },
          { type: "step", turn_id: 7, seq: 3, kind: "thinking", delta: "foo" },
        ],
        expectedPhase: "tools",
      },
      {
        name: "cards_generating followed by tool_start",
        events: [
          { type: "turn_start", turn_id: 7, seq: 1 },
          { type: "step", turn_id: 7, seq: 2, kind: "cards_generating", summary: "Cards" },
          { type: "step", turn_id: 7, seq: 3, kind: "tool_start", tool_name: "Read", summary: "tool: Read" },
        ],
        expectedPhase: "cards_generating",
      },
    ];

    for (const sc of scenarios) {
      const before = applyAll(sc.events);
      expect(before.turns[7].phase).toBe(sc.expectedPhase);

      const marked = markTurnCancelling(before, 7);
      expect(marked.turns[7].phase).toBe("cancelling");

      const cleared = clearTurnCancelling(marked, 7);
      expect(cleared.turns[7].phase).toBe(before.turns[7].phase);
    }
  });
});

describe("B20: unambiguous tool call correlation and safe fallback on ambiguity", () => {
  it("parses tool_use_id, call_id, and id in parseChiefStreamEvent", () => {
    const a = parseChiefStreamEvent(
      JSON.stringify({ type: "step", kind: "tool_start", tool_name: "Read", tool_use_id: "tu_1" }),
    );
    const b = parseChiefStreamEvent(
      JSON.stringify({ type: "step", kind: "tool_end", call_id: "call_2", summary: "ok" }),
    );
    const c = parseChiefStreamEvent(
      JSON.stringify({ type: "step", kind: "tool_end", id: "id_3", is_error: true, summary: "fail" }),
    );
    expect(a?.tool_use_id).toBe("tu_1");
    expect(b?.call_id).toBe("call_2");
    expect(c?.id).toBe("id_3");
  });

  it("correlates parallel tool calls by tool_use_id/call_id/id in both completion orders", () => {
    const firstThenSecond = applyAll([
      { type: "turn_start", turn_id: 8, seq: 1 },
      { type: "step", turn_id: 8, seq: 2, kind: "tool_start", tool_name: "Read", tool_use_id: "c1", summary: "tool: Read" },
      { type: "step", turn_id: 8, seq: 3, kind: "tool_start", tool_name: "Edit", call_id: "c2", summary: "tool: Edit" },
      { type: "step", turn_id: 8, seq: 4, kind: "tool_end", tool_use_id: "c1", summary: "read A" },
      { type: "step", turn_id: 8, seq: 5, kind: "tool_end", call_id: "c2", summary: "edit B failed", is_error: true },
    ]);
    expect(firstThenSecond.turns[8].steps.map((s) => [s.toolName, s.status, s.summary])).toEqual([
      ["Read", "done", "read A"],
      ["Edit", "error", "edit B failed"],
    ]);

    const secondThenFirst = applyAll([
      { type: "turn_start", turn_id: 8, seq: 1 },
      { type: "step", turn_id: 8, seq: 2, kind: "tool_start", tool_name: "Read", id: "c1", summary: "tool: Read" },
      { type: "step", turn_id: 8, seq: 3, kind: "tool_start", tool_name: "Edit", id: "c2", summary: "tool: Edit" },
      { type: "step", turn_id: 8, seq: 4, kind: "tool_end", id: "c2", summary: "edit B failed", is_error: true },
      { type: "step", turn_id: 8, seq: 5, kind: "tool_end", id: "c1", summary: "read A" },
    ]);
    expect(secondThenFirst.turns[8].steps.map((s) => [s.toolName, s.status, s.summary])).toEqual([
      ["Read", "done", "read A"],
      ["Edit", "error", "edit B failed"],
    ]);
  });

  it("displays ambiguous unnamed parallel tool_end results separately instead of misattributing Edit error to Read", () => {
    const firstThenSecond = applyAll([
      { type: "turn_start", turn_id: 8, seq: 1 },
      { type: "step", turn_id: 8, seq: 2, kind: "tool_start", tool_name: "Read", summary: "tool: Read" },
      { type: "step", turn_id: 8, seq: 3, kind: "tool_start", tool_name: "Edit", summary: "tool: Edit" },
      { type: "step", turn_id: 8, seq: 4, kind: "tool_end", summary: "first ok" },
      { type: "step", turn_id: 8, seq: 5, kind: "tool_end", summary: "second failed", is_error: true },
    ]);
    const steps1 = firstThenSecond.turns[8].steps;
    expect(steps1.map((s) => [s.toolName, s.status, s.summary])).toEqual([
      ["Read", "running", "tool: Read"],
      ["Edit", "running", "tool: Edit"],
      [undefined, "done", "first ok"],
      [undefined, "error", "second failed"],
    ]);

    const secondThenFirst = applyAll([
      { type: "turn_start", turn_id: 8, seq: 1 },
      { type: "step", turn_id: 8, seq: 2, kind: "tool_start", tool_name: "Read", summary: "tool: Read" },
      { type: "step", turn_id: 8, seq: 3, kind: "tool_start", tool_name: "Edit", summary: "tool: Edit" },
      { type: "step", turn_id: 8, seq: 4, kind: "tool_end", summary: "second failed", is_error: true },
      { type: "step", turn_id: 8, seq: 5, kind: "tool_end", summary: "first ok" },
    ]);
    const steps2 = secondThenFirst.turns[8].steps;
    expect(steps2.map((s) => [s.toolName, s.status, s.summary])).toEqual([
      ["Read", "running", "tool: Read"],
      ["Edit", "running", "tool: Edit"],
      [undefined, "error", "second failed"],
      [undefined, "done", "first ok"],
    ]);
  });

  it("handles unique unnamed tool_end, ambiguous duplicate tool_name, and mismatched call_id", () => {
    const singleTool = applyAll([
      { type: "turn_start", turn_id: 8, seq: 1 },
      { type: "step", turn_id: 8, seq: 2, kind: "tool_start", tool_name: "Read", summary: "tool: Read" },
      { type: "step", turn_id: 8, seq: 3, kind: "tool_end", summary: "read ok" },
    ]);
    expect(singleTool.turns[8].steps.map((s) => [s.toolName, s.status, s.summary])).toEqual([
      ["Read", "done", "read ok"],
    ]);

    const dupName = applyAll([
      { type: "turn_start", turn_id: 8, seq: 1 },
      { type: "step", turn_id: 8, seq: 2, kind: "tool_start", tool_name: "Read", summary: "a.md" },
      { type: "step", turn_id: 8, seq: 3, kind: "tool_start", tool_name: "Read", summary: "b.md" },
      { type: "step", turn_id: 8, seq: 4, kind: "tool_end", tool_name: "Read", summary: "missing", is_error: true },
    ]);
    expect(dupName.turns[8].steps.map((s) => [s.toolName, s.status, s.summary])).toEqual([
      ["Read", "running", "a.md"],
      ["Read", "running", "b.md"],
      ["Read", "error", "missing"],
    ]);

    const mismatchedId = applyAll([
      { type: "turn_start", turn_id: 8, seq: 1 },
      { type: "step", turn_id: 8, seq: 2, kind: "tool_start", tool_name: "Read", call_id: "c1", summary: "a.md" },
      { type: "step", turn_id: 8, seq: 3, kind: "tool_end", call_id: "c999", summary: "other err", is_error: true },
    ]);
    expect(mismatchedId.turns[8].steps.map((s) => [s.callId, s.toolName, s.status, s.summary])).toEqual([
      ["c1", "Read", "running", "a.md"],
      ["c999", undefined, "error", "other err"],
    ]);
  });
});
