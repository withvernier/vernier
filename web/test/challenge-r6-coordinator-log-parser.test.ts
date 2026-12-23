import { describe, expect, it } from "bun:test";
import { parseStreamJsonLogEntry } from "@/features/coordinator/coordinator-log-parser";

function hasLoneSurrogate(s: string): boolean {
  for (let i = 0; i < s.length; i += 1) {
    const code = s.charCodeAt(i);
    if (code >= 0xd800 && code <= 0xdbff) {
      const next = i + 1 < s.length ? s.charCodeAt(i + 1) : 0;
      if (next < 0xdc00 || next > 0xdfff) return true;
      i += 1;
    } else if (code >= 0xdc00 && code <= 0xdfff) {
      return true;
    }
  }
  return false;
}

describe("challenge-r6 coordinator-log-parser regressions", () => {
  it("B1: extracts nested error.message for Codex turn.failed and generic error events", () => {
    const flatTurnFailed = parseStreamJsonLogEntry(
      JSON.stringify({ type: "turn.failed", error: "late" }),
    );
    const nestedTurnFailed = parseStreamJsonLogEntry(
      JSON.stringify({ type: "turn.failed", error: { message: "late" } }),
    );
    const nestedGenericError = parseStreamJsonLogEntry(
      JSON.stringify({ type: "error", error: { message: "late" } }),
    );

    expect(flatTurnFailed).toEqual({
      isStreamJson: true,
      provider: "codex",
      badge: "Ошибка",
      summary: "late",
      tone: "error",
    });
    expect(nestedTurnFailed).toEqual(flatTurnFailed);
    expect(nestedGenericError).toEqual({
      isStreamJson: true,
      badge: "Ошибка",
      summary: "late",
      tone: "error",
    });
  });

  it("B2: parses Claude user tool_result content and error flag including multi-block and array content", () => {
    const flatOk = parseStreamJsonLogEntry(JSON.stringify({ type: "user", text: "found" }));
    expect(flatOk).toEqual({
      isStreamJson: true,
      provider: "claude",
      badge: "Результат",
      summary: "found",
      tone: "muted",
    });

    const nestedOk = parseStreamJsonLogEntry(
      JSON.stringify({
        type: "user",
        message: { content: [{ type: "tool_result", is_error: false, content: "found" }] },
      }),
    );
    expect(nestedOk).toEqual({
      isStreamJson: true,
      provider: "claude",
      badge: "Результат",
      summary: "found",
      tone: "muted",
    });

    const nestedErr = parseStreamJsonLogEntry(
      JSON.stringify({
        type: "user",
        message: { content: [{ type: "tool_result", is_error: true, content: "missing" }] },
      }),
    );
    expect(nestedErr).toEqual({
      isStreamJson: true,
      provider: "claude",
      badge: "Ошибка",
      summary: "missing",
      tone: "error",
    });

    const secondBlockErr = parseStreamJsonLogEntry(
      JSON.stringify({
        type: "user",
        message: {
          content: [
            { type: "tool_result", is_error: false, content: "found" },
            { type: "tool_result", is_error: true, content: "missing" },
          ],
        },
      }),
    );
    expect(secondBlockErr?.tone).toBe("error");
    expect(secondBlockErr?.badge).toBe("Ошибка");
    expect(secondBlockErr?.summary).toContain("found");
    expect(secondBlockErr?.summary).toContain("missing");

    const arrayContentErr = parseStreamJsonLogEntry(
      JSON.stringify({
        type: "user",
        message: {
          content: [
            {
              type: "tool_result",
              is_error: true,
              content: [{ type: "text", text: "permission denied" }],
            },
          ],
        },
      }),
    );
    expect(arrayContentErr).toEqual({
      isStreamJson: true,
      provider: "claude",
      badge: "Ошибка",
      summary: "permission denied",
      tone: "error",
    });
  });

  it("B3: preserves tool_use after text and merges multiple text blocks in Claude assistant events", () => {
    const toolOnly = parseStreamJsonLogEntry(
      JSON.stringify({
        type: "assistant",
        message: { content: [{ type: "tool_use", name: "Read", input: { file_path: "a.md" } }] },
      }),
    );
    expect(toolOnly).toEqual({
      isStreamJson: true,
      provider: "claude",
      badge: "Инструмент",
      summary: "Read",
      detail: "a.md",
      tone: "info",
    });

    const textThenTool = parseStreamJsonLogEntry(
      JSON.stringify({
        type: "assistant",
        message: {
          content: [
            { type: "text", text: "Part one." },
            { type: "tool_use", name: "Read", input: { file_path: "a.md" } },
          ],
        },
      }),
    );
    expect(textThenTool?.provider).toBe("claude");
    expect(textThenTool?.badge).toBe("Инструмент");
    expect(textThenTool?.tone).toBe("info");
    expect(textThenTool?.summary).toBe("Read");
    expect(textThenTool?.detail).toContain("a.md");
    expect(textThenTool?.detail).toContain("Part one.");

    const twoTexts = parseStreamJsonLogEntry(
      JSON.stringify({
        type: "assistant",
        message: {
          content: [
            { type: "text", text: "Part one." },
            { type: "text", text: "Part two." },
          ],
        },
      }),
    );
    expect(twoTexts).toEqual({
      isStreamJson: true,
      provider: "claude",
      badge: "Ответ",
      summary: "Part one. Part two.",
      tone: "default",
    });

    const parallelTools = parseStreamJsonLogEntry(
      JSON.stringify({
        type: "assistant",
        message: {
          content: [
            { type: "text", text: "reading files" },
            { type: "tool_use", name: "Read", input: { file_path: "internal/a.go" } },
            { type: "tool_use", name: "Bash", input: { command: "go test ./..." } },
          ],
        },
      }),
    );
    expect(parallelTools?.badge).toBe("Инструмент");
    expect(parallelTools?.summary).toBe("Read, Bash");
    expect(parallelTools?.detail).toContain("internal/a.go");
    expect(parallelTools?.detail).toContain("go test ./...");
    expect(parallelTools?.detail).toContain("reading files");
  });

  it("B4/B12: extracts Codex file paths from flat path, nested changes[], and tool arguments", () => {
    const flatFileChange = parseStreamJsonLogEntry(
      JSON.stringify({
        type: "item.completed",
        item: { type: "file_change", path: "a.md" },
      }),
    );
    expect(flatFileChange).toEqual({
      isStreamJson: true,
      provider: "codex",
      badge: "Файл",
      summary: "a.md",
      detail: "завершено",
      tone: "info",
    });

    const nestedFileChanges = parseStreamJsonLogEntry(
      JSON.stringify({
        type: "item.completed",
        item: {
          type: "file_change",
          changes: [
            { path: "a.md", kind: "update" },
            { path: "b.md", kind: "add" },
          ],
        },
      }),
    );
    expect(nestedFileChanges?.provider).toBe("codex");
    expect(nestedFileChanges?.badge).toBe("Файл");
    expect(nestedFileChanges?.summary).toContain("a.md");
    expect(nestedFileChanges?.summary).toContain("b.md");
    expect(nestedFileChanges?.detail).toBe("завершено");

    const mcpFlatPath = parseStreamJsonLogEntry(
      JSON.stringify({
        type: "item.completed",
        item: { type: "mcp_tool_call", name: "Read", path: "a.md" },
      }),
    );
    const mcpArgsPath = parseStreamJsonLogEntry(
      JSON.stringify({
        type: "item.completed",
        item: { type: "mcp_tool_call", name: "Read", arguments: { path: "a.md" } },
      }),
    );
    const mcpJsonStringArgs = parseStreamJsonLogEntry(
      JSON.stringify({
        type: "item.completed",
        item: { type: "tool_call", name: "Read", arguments: JSON.stringify({ file_path: "a.md" }) },
      }),
    );
    expect(mcpFlatPath?.summary).toBe("a.md");
    expect(mcpArgsPath).toEqual(mcpFlatPath);
    expect(mcpJsonStringArgs).toEqual(mcpFlatPath);
  });

  it("B6/B11: parses flat and nested Agy step_update with alternate camelCase and tool_info field names identically", () => {
    const nested = parseStreamJsonLogEntry(
      JSON.stringify({
        step_update: {
          step_type: "tool",
          tool_name: "Read",
          state: "FAILED",
          parameters: { Path: "a.md" },
        },
      }),
    );
    const flat = parseStreamJsonLogEntry(
      JSON.stringify({
        type: "step_update",
        step_type: "tool",
        tool_name: "Read",
        state: "FAILED",
        parameters: { Path: "a.md" },
      }),
    );
    const camelCase = parseStreamJsonLogEntry(
      JSON.stringify({
        step_update: {
          stepType: "tool",
          toolName: "Read",
          state: "FAILED",
          toolInfo: { parameters: { Path: "a.md" } },
        },
      }),
    );
    const toolInfoArgs = parseStreamJsonLogEntry(
      JSON.stringify({
        step_update: {
          step_type: "tool",
          state: "FAILED",
          tool_info: { tool_name: "Read", args: { Path: "a.md" } },
        },
      }),
    );

    const expected = {
      isStreamJson: true,
      provider: "agy",
      badge: "Ошибка",
      summary: "Read",
      detail: "a.md · failed",
      tone: "error",
    };
    expect(nested).toEqual(expected);
    expect(flat).toEqual(expected);
    expect(camelCase).toEqual(expected);
    expect(toolInfoArgs).toEqual(expected);
  });

  it("B7: classifies non-zero Agy tool exit codes as errors even when state is DONE", () => {
    const okZero = parseStreamJsonLogEntry(
      JSON.stringify({
        step_update: {
          step_type: "tool",
          tool_name: "demo",
          state: "DONE",
          tool_info: { exit_code: 0 },
        },
      }),
    );
    expect(okZero).toEqual({
      isStreamJson: true,
      provider: "agy",
      badge: "Инструмент",
      summary: "demo",
      detail: "готово",
      tone: "info",
    });

    const nonZeroExitCode = parseStreamJsonLogEntry(
      JSON.stringify({
        step_update: {
          step_type: "tool",
          tool_name: "demo",
          state: "DONE",
          tool_info: { exit_code: 1 },
        },
      }),
    );
    expect(nonZeroExitCode).toEqual({
      isStreamJson: true,
      provider: "agy",
      badge: "Ошибка",
      summary: "demo",
      detail: "exit=1",
      tone: "error",
    });

    const nonZeroCodeField = parseStreamJsonLogEntry(
      JSON.stringify({
        step_update: {
          step_type: "tool",
          tool_name: "demo",
          state: "DONE",
          tool_info: { code: 127 },
        },
      }),
    );
    expect(nonZeroCodeField?.tone).toBe("error");
    expect(nonZeroCodeField?.badge).toBe("Ошибка");
    expect(nonZeroCodeField?.detail).toBe("exit=127");
    expect(nonZeroCodeField?.detail).not.toContain("готово");
  });

  it("B8: recognizes status fallback and expanded failure states in Agy step_update", () => {
    const statusFailed = parseStreamJsonLogEntry(
      JSON.stringify({
        step_update: {
          step_type: "tool",
          tool_name: "Read",
          status: "FAILED",
          parameters: { Path: "a.md" },
        },
      }),
    );
    expect(statusFailed).toEqual({
      isStreamJson: true,
      provider: "agy",
      badge: "Ошибка",
      summary: "Read",
      detail: "a.md · failed",
      tone: "error",
    });

    for (const failState of [
      "FAILED",
      "ERROR",
      "CANCELLED",
      "CANCELED",
      "DENIED",
      "REJECTED",
      "TIMED_OUT",
      "TIMEOUT",
      "ABORTED",
    ]) {
      const entry = parseStreamJsonLogEntry(
        JSON.stringify({
          step_update: {
            step_type: "tool",
            tool_name: "Read",
            state: failState,
            parameters: { Path: "a.md" },
          },
        }),
      );
      expect(entry?.tone).toBe("error");
      expect(entry?.badge).toBe("Ошибка");
      expect(entry?.detail).toContain(failState.toLowerCase());
    }
  });

  it("B9: honors both nested and outer is_error flags and preserves error messages in Agy result events", () => {
    const statusError = parseStreamJsonLogEntry(
      JSON.stringify({ result: { status: "ERROR", message: "empty" } }),
    );
    const nestedIsError = parseStreamJsonLogEntry(
      JSON.stringify({ result: { is_error: true, message: "empty" } }),
    );
    const outerIsErrorEmptyResult = parseStreamJsonLogEntry(
      JSON.stringify({ type: "result", is_error: true, error: "empty", result: {} }),
    );

    const expected = {
      isStreamJson: true,
      provider: "agy",
      badge: "Ошибка",
      summary: "empty",
      tone: "error",
    };
    expect(statusError).toEqual(expected);
    expect(nestedIsError).toEqual(expected);
    expect(outerIsErrorEmptyResult).toEqual(expected);

    const nestedErrorWithSuccessStatus = parseStreamJsonLogEntry(
      JSON.stringify({ result: { status: "SUCCESS", is_error: true } }),
    );
    expect(nestedErrorWithSuccessStatus?.tone).toBe("error");
    expect(nestedErrorWithSuccessStatus?.badge).toBe("Ошибка");
  });

  it("B10: truncates long tool parameters safely on Unicode grapheme boundaries without lone surrogates", () => {
    const with138 = parseStreamJsonLogEntry(
      JSON.stringify({
        step_update: {
          step_type: "tool",
          tool_name: "Read",
          state: "FAILED",
          parameters: { Path: `${"a".repeat(138)}🙂abc` },
        },
      }),
    );
    const with139 = parseStreamJsonLogEntry(
      JSON.stringify({
        step_update: {
          step_type: "tool",
          tool_name: "Read",
          state: "FAILED",
          parameters: { Path: `${"a".repeat(139)}🙂abc` },
        },
      }),
    );
    const withZwjEmoji = parseStreamJsonLogEntry(
      JSON.stringify({
        step_update: {
          step_type: "tool",
          tool_name: "Read",
          state: "DONE",
          parameters: { Path: `${"a".repeat(139)}👨‍👩‍👧‍👦xyz` },
        },
      }),
    );
    const ascii160 = parseStreamJsonLogEntry(
      JSON.stringify({
        step_update: {
          step_type: "tool",
          tool_name: "Read",
          state: "DONE",
          parameters: { Path: "a".repeat(160) },
        },
      }),
    );

    expect(hasLoneSurrogate(with138?.detail ?? "")).toBe(false);
    expect(with138?.detail).toContain(`${"a".repeat(138)}🙂a…`);
    expect(hasLoneSurrogate(with139?.detail ?? "")).toBe(false);
    expect(with139?.detail).toBe(`${"a".repeat(139)}🙂… · failed`);
    expect(hasLoneSurrogate(withZwjEmoji?.detail ?? "")).toBe(false);
    expect(withZwjEmoji?.detail).toBe(`${"a".repeat(139)}👨‍👩‍👧‍👦… · готово`);
    expect(ascii160?.detail).toBe(`${"a".repeat(140)}… · готово`);
  });

  it("B13: classifies Codex thread.completed and session.completed as Codex result entries", () => {
    const turnDone = parseStreamJsonLogEntry(JSON.stringify({ type: "turn.completed" }));
    const threadDone = parseStreamJsonLogEntry(JSON.stringify({ type: "thread.completed" }));
    const sessionDone = parseStreamJsonLogEntry(JSON.stringify({ type: "session.completed" }));

    expect(turnDone).toEqual({
      isStreamJson: true,
      provider: "codex",
      badge: "Итог",
      summary: "turn.completed",
      tone: "info",
    });
    expect(threadDone).toEqual({
      isStreamJson: true,
      provider: "codex",
      badge: "Итог",
      summary: "thread.completed",
      tone: "info",
    });
    expect(sessionDone).toEqual({
      isStreamJson: true,
      provider: "codex",
      badge: "Итог",
      summary: "session.completed",
      tone: "info",
    });
  });
});
