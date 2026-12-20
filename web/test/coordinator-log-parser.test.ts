import { describe, expect, it } from "bun:test";
import { parseStreamJsonLogEntry } from "@/features/coordinator/coordinator-log-parser";

describe("parseStreamJsonLogEntry", () => {
  it("returns null for plain text, malformed JSON, arrays, and objects without type/event", () => {
    expect(parseStreamJsonLogEntry("")).toBeNull();
    expect(parseStreamJsonLogEntry("regular log line")).toBeNull();
    expect(parseStreamJsonLogEntry("[stdout] not json")).toBeNull();
    expect(parseStreamJsonLogEntry("{broken json")).toBeNull();
    expect(parseStreamJsonLogEntry("[1, 2, 3]")).toBeNull();
    expect(parseStreamJsonLogEntry('{"foo":"bar"}')).toBeNull();
  });

  it("parses agy step_update for tools, thinking, agent_response, errors, and truncated params", () => {
    const longCmd = "a".repeat(160);
    const toolEntry = parseStreamJsonLogEntry(
      `[out] ${JSON.stringify({
        step_update: {
          step_type: "tool",
          state: "DONE",
          tool_name: "run_command",
          parameters: { CommandLine: longCmd },
          duration_seconds: 1.25,
          usage: { input_tokens: 100, output_tokens: 40, thinking_tokens: 12 },
        },
      })}`,
    );
    expect(toolEntry).toEqual({
      isStreamJson: true,
      provider: "agy",
      badge: "Инструмент",
      summary: "run_command",
      detail: `${"a".repeat(140)}… · готово · 1.25с · 100↑/40↓ · мысль 12`,
      tone: "info",
    });

    const errTool = parseStreamJsonLogEntry(
      JSON.stringify({
        step_update: {
          step_type: "tool",
          state: "FAILED",
          tool_info: { name: "edit_file", parameters: { Path: "web/src/app.tsx" } },
        },
      }),
    );
    expect(errTool?.badge).toBe("Ошибка");
    expect(errTool?.tone).toBe("error");
    expect(errTool?.summary).toBe("edit_file");
    expect(errTool?.detail).toContain("web/src/app.tsx");

    const thinking = parseStreamJsonLogEntry(
      JSON.stringify({
        step_update: { step_type: "thinking", state: "ACTIVE", step_index: 3 },
      }),
    );
    expect(thinking).toEqual({
      isStreamJson: true,
      provider: "agy",
      badge: "Мысль",
      summary: "Шаг #3 · размышление",
      detail: undefined,
      tone: "muted",
    });

    const response = parseStreamJsonLogEntry(
      JSON.stringify({
        step_update: {
          step_type: "agent_response",
          state: "DONE",
          text: "Ready to merge",
          duration_seconds: 12.4,
        },
      }),
    );
    expect(response).toEqual({
      isStreamJson: true,
      provider: "agy",
      badge: "Ответ",
      summary: "Ready to merge",
      detail: "12.4с",
      tone: "default",
    });
  });

  it("parses agy nested result and init events", () => {
    const okResult = parseStreamJsonLogEntry(
      JSON.stringify({
        result: {
          status: "SUCCESS",
          response: "Completed all steps",
          num_turns: 4,
          duration_seconds: 8.5,
          usage: { input_tokens: 500, output_tokens: 120 },
        },
      }),
    );
    expect(okResult).toEqual({
      isStreamJson: true,
      provider: "agy",
      badge: "Итог",
      summary: "Completed all steps",
      detail: "ходов: 4 · 8.50с · 500↑/120↓",
      tone: "info",
    });

    const errResult = parseStreamJsonLogEntry(
      JSON.stringify({ result: { status: "ERROR", error: "quota exceeded" } }),
    );
    expect(errResult?.badge).toBe("Ошибка");
    expect(errResult?.tone).toBe("error");
    expect(errResult?.summary).toBe("quota exceeded");

    const init = parseStreamJsonLogEntry(
      JSON.stringify({
        init: { model: "gemini-2.5-pro", conversation_id: "1234567890abcdef" },
      }),
    );
    expect(init).toEqual({
      isStreamJson: true,
      provider: "agy",
      badge: "Старт",
      summary: "gemini-2.5-pro · 1234567890ab",
      tone: "muted",
    });
  });

  it("parses codex turn lifecycle and item events", () => {
    expect(parseStreamJsonLogEntry('{"type":"turn.started"}')?.badge).toBe("Шаг");
    expect(parseStreamJsonLogEntry('{"type":"turn.completed"}')?.badge).toBe("Итог");

    const failedTurn = parseStreamJsonLogEntry(
      '[stderr] {"type":"turn.failed","error":"sandbox timeout"}',
    );
    expect(failedTurn).toEqual({
      isStreamJson: true,
      provider: "codex",
      badge: "Ошибка",
      summary: "sandbox timeout",
      tone: "error",
    });

    const reasoning = parseStreamJsonLogEntry(
      JSON.stringify({
        type: "item.completed",
        item: { type: "reasoning", text: "Check git diff first" },
      }),
    );
    expect(reasoning).toEqual({
      isStreamJson: true,
      provider: "codex",
      badge: "Мысль",
      summary: "Check git diff first",
      tone: "default",
    });

    const cmdErr = parseStreamJsonLogEntry(
      JSON.stringify({
        type: "item.completed",
        item: { type: "command_execution", command: "go test ./...", exit_code: 2 },
      }),
    );
    expect(cmdErr).toEqual({
      isStreamJson: true,
      provider: "codex",
      badge: "Команда",
      summary: "go test ./... (exit=2)",
      detail: "завершено",
      tone: "error",
    });

    const fileChange = parseStreamJsonLogEntry(
      JSON.stringify({
        type: "item.started",
        item: { type: "file_change", path: "web/src/app.tsx" },
      }),
    );
    expect(fileChange?.badge).toBe("Файл");
    expect(fileChange?.detail).toBe("выполняется");
  });

  it("parses claude assistant/user/result/system and generic error or custom events", () => {
    const claudeTool = parseStreamJsonLogEntry(
      JSON.stringify({
        type: "assistant",
        message: {
          content: [{ type: "tool_use", name: "Read", input: { file_path: "README.md" } }],
        },
      }),
    );
    expect(claudeTool).toEqual({
      isStreamJson: true,
      provider: "claude",
      badge: "Инструмент",
      summary: "Read",
      detail: "README.md",
      tone: "info",
    });

    const claudeText = parseStreamJsonLogEntry(
      JSON.stringify({
        type: "assistant",
        message: { content: [{ type: "text", text: "Done refactoring" }] },
      }),
    );
    expect(claudeText?.badge).toBe("Ответ");
    expect(claudeText?.summary).toBe("Done refactoring");

    const claudeUser = parseStreamJsonLogEntry('{"type":"user","text":"ok"}');
    expect(claudeUser?.badge).toBe("Результат");
    expect(claudeUser?.tone).toBe("muted");

    const claudeResErr = parseStreamJsonLogEntry(
      '{"type":"result","is_error":true,"error":"tool failed"}',
    );
    expect(claudeResErr?.badge).toBe("Ошибка");
    expect(claudeResErr?.tone).toBe("error");

    const sys = parseStreamJsonLogEntry('{"type":"system","subtype":"init","model":"claude-sonnet"}');
    expect(sys?.provider).toBe("claude");
    expect(sys?.summary).toBe("init · claude-sonnet");

    const genericErr = parseStreamJsonLogEntry('{"type":"error","message":"EOF"}');
    expect(genericErr?.badge).toBe("Ошибка");
    expect(genericErr?.tone).toBe("error");

    const custom = parseStreamJsonLogEntry('{"type":"custom_ping","message":"alive"}');
    expect(custom).toEqual({
      isStreamJson: true,
      badge: "custom_ping",
      summary: "alive",
      tone: "default",
    });
  });
});
