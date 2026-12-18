import type { LogLineTone } from "./types";

export interface ReadableStreamLogEntry {
  isStreamJson: boolean;
  provider?: "agy" | "claude" | "codex";
  badge?: string;
  summary: string;
  detail?: string;
  tone: LogLineTone;
}

const STREAM_PREFIX_RE = /^\[(?:out|err|stdout|stderr)\]\s*/i;

function asRecord(val: unknown): Record<string, unknown> | null {
  return val && typeof val === "object" && !Array.isArray(val)
    ? (val as Record<string, unknown>)
    : null;
}

function strField(obj: Record<string, unknown> | null, key: string): string {
  if (!obj) return "";
  const val = obj[key];
  return typeof val === "string" ? val.trim() : "";
}

function numField(obj: Record<string, unknown> | null, key: string): number | null {
  if (!obj) return null;
  const val = obj[key];
  return typeof val === "number" && Number.isFinite(val) ? val : null;
}

function formatUsageMetrics(usage: Record<string, unknown> | null, durationSec: number | null): string {
  const parts: string[] = [];
  if (durationSec !== null && durationSec > 0) {
    parts.push(`${durationSec.toFixed(durationSec >= 10 ? 1 : 2)}с`);
  }
  const input = numField(usage, "input_tokens");
  const output = numField(usage, "output_tokens");
  const thinking = numField(usage, "thinking_tokens");
  if (input !== null || output !== null) {
    parts.push(`${input ?? 0}↑/${output ?? 0}↓`);
  }
  if (thinking !== null && thinking > 0) {
    parts.push(`мысль ${thinking}`);
  }
  return parts.join(" · ");
}

function extractToolDetail(params: Record<string, unknown> | null): string {
  if (!params) return "";
  const keys = [
    "CommandLine", "command", "Path", "path", "file_path", "TargetFile",
    "DirectoryPath", "SearchPath", "Query", "query", "Pattern", "url", "Url", "toolSummary",
  ];
  for (const key of keys) {
    const val = strField(params, key);
    if (val) return val.length > 140 ? `${val.slice(0, 140)}…` : val;
  }
  return "";
}

function extractAgyStepUpdate(
  obj: Record<string, unknown>,
  nestedStep: Record<string, unknown> | null,
): ReadableStreamLogEntry {
  const stepType = strField(nestedStep, "step_type").toLowerCase();
  const state = strField(nestedStep, "state").toUpperCase();
  const isErr = state === "ERROR" || state === "FAILED";
  const stepIdx = numField(nestedStep, "step_index");
  const duration = numField(nestedStep, "duration_seconds");
  const usage = asRecord(nestedStep?.usage);

  if (stepType === "tool") {
    const toolInfo = asRecord(nestedStep?.tool_info);
    const toolParams = asRecord(toolInfo?.parameters) ?? asRecord(nestedStep?.parameters);
    const toolName = strField(nestedStep, "tool_name") || strField(toolInfo, "name") || "tool";
    const paramDetail = extractToolDetail(toolParams);
    const metrics = formatUsageMetrics(usage, duration);
    const stateTag = state === "DONE" ? "готово" : state === "ACTIVE" ? "выполняется" : state.toLowerCase();
    const detailParts = [paramDetail, stateTag, metrics].filter(Boolean);
    return {
      isStreamJson: true,
      provider: "agy",
      badge: isErr ? "Ошибка" : "Инструмент",
      summary: toolName,
      detail: detailParts.join(" · ") || undefined,
      tone: isErr ? "error" : "info",
    };
  }

  if (stepType === "agent_response" || stepType === "thinking") {
    const isThinking = stepType === "thinking";
    const text =
      strField(nestedStep, "text") ||
      strField(nestedStep, "message") ||
      strField(nestedStep, "response");
    const prefix = stepIdx !== null ? `Шаг #${stepIdx}` : "Шаг";
    const fallback = isThinking
      ? `${prefix} · размышление`
      : state === "DONE"
        ? `${prefix} · ответ агента`
        : `${prefix} · генерация ответа`;
    const metrics = formatUsageMetrics(usage, duration);
    return {
      isStreamJson: true,
      provider: "agy",
      badge: isErr ? "Ошибка" : isThinking ? "Мысль" : "Ответ",
      summary: text || fallback,
      detail: metrics || undefined,
      tone: isErr ? "error" : isThinking ? "muted" : "default",
    };
  }

  const step =
    strField(obj, "step") ||
    strField(nestedStep, "step") ||
    strField(obj, "status") ||
    strField(nestedStep, "status") ||
    (stepType || state.toLowerCase()) ||
    "update";
  const detail =
    strField(obj, "message") ||
    strField(nestedStep, "message") ||
    strField(obj, "tool") ||
    strField(nestedStep, "tool") ||
    formatUsageMetrics(usage, duration);
  return {
    isStreamJson: true,
    provider: "agy",
    badge: isErr ? "Ошибка" : "Шаг",
    summary: step,
    detail: detail || undefined,
    tone: isErr ? "error" : "info",
  };
}

function extractAgyResult(resultObj: Record<string, unknown>): ReadableStreamLogEntry {
  const status = strField(resultObj, "status").toUpperCase();
  const isErr = status === "ERROR" || status === "FAILED" || Boolean(strField(resultObj, "error"));
  const summary =
    strField(resultObj, "error") ||
    strField(resultObj, "response") ||
    strField(resultObj, "message") ||
    (status ? `Статус: ${status}` : "Завершено");
  const turns = numField(resultObj, "num_turns");
  const metrics = formatUsageMetrics(asRecord(resultObj.usage), numField(resultObj, "duration_seconds"));
  const detailParts = [turns !== null ? `ходов: ${turns}` : "", metrics].filter(Boolean);
  return {
    isStreamJson: true,
    provider: "agy",
    badge: isErr ? "Ошибка" : "Итог",
    summary,
    detail: detailParts.join(" · ") || undefined,
    tone: isErr ? "error" : "info",
  };
}

function extractClaudeAssistantSummary(obj: Record<string, unknown>): ReadableStreamLogEntry {
  const msg = asRecord(obj.message);
  const content = Array.isArray(msg?.content) ? msg.content : Array.isArray(obj.content) ? obj.content : [];
  for (const part of content) {
    const rec = asRecord(part);
    if (!rec) continue;
    const kind = strField(rec, "type").toLowerCase();
    if (kind === "tool_use") {
      const name = strField(rec, "name") || "tool";
      const input = asRecord(rec.input);
      const detail = strField(input, "command") || strField(input, "path") || strField(input, "file_path");
      return { isStreamJson: true, provider: "claude", badge: "Инструмент", summary: name, detail: detail || undefined, tone: "info" };
    }
    if (kind === "text" && strField(rec, "text")) {
      return { isStreamJson: true, provider: "claude", badge: "Ответ", summary: strField(rec, "text"), tone: "default" };
    }
  }
  const fallback = strField(obj, "text") || strField(msg, "text") || "assistant message";
  return { isStreamJson: true, provider: "claude", badge: "Ответ", summary: fallback, tone: "default" };
}

function extractCodexItemSummary(evType: string, obj: Record<string, unknown>): ReadableStreamLogEntry {
  const item = asRecord(obj.item);
  const itemType = strField(item, "type").toLowerCase();
  if (itemType === "agent_message" || itemType === "assistant_message" || itemType === "reasoning") {
    const text = strField(item, "text") || strField(item, "content") || itemType;
    return { isStreamJson: true, provider: "codex", badge: itemType === "reasoning" ? "Мысль" : "Ответ", summary: text, tone: "default" };
  }
  if (itemType === "command_execution" || itemType === "mcp_tool_call" || itemType === "file_change" || itemType === "tool_call") {
    const tool = strField(item, "tool") || strField(item, "name") || itemType;
    const detail = strField(item, "command") || strField(item, "path") || tool;
    const exitCode = typeof item?.exit_code === "number" ? item.exit_code : null;
    const failed = (exitCode !== null && exitCode !== 0) || strField(item, "status").toLowerCase() === "failed";
    const badge = itemType === "command_execution" ? "Команда" : itemType === "file_change" ? "Файл" : "Инструмент";
    return {
      isStreamJson: true,
      provider: "codex",
      badge,
      summary: failed && exitCode !== null ? `${detail} (exit=${exitCode})` : detail,
      detail: evType === "item.completed" ? "завершено" : "выполняется",
      tone: failed ? "error" : "info",
    };
  }
  return { isStreamJson: true, provider: "codex", badge: "Шаг", summary: strField(item, "text") || itemType || evType, tone: "info" };
}

export function parseStreamJsonLogEntry(line: string): ReadableStreamLogEntry | null {
  const stripped = line.trim().replace(STREAM_PREFIX_RE, "").trim();
  if (!stripped.startsWith("{")) return null;
  let parsed: unknown;
  try {
    parsed = JSON.parse(stripped);
  } catch {
    return null;
  }
  const obj = asRecord(parsed);
  if (!obj) return null;

  const nestedStep = asRecord(obj.step_update);
  const nestedResult = asRecord(obj.result);
  const rawType =
    strField(obj, "type").toLowerCase() ||
    strField(obj, "event").toLowerCase() ||
    (nestedStep ? "step_update" : nestedResult ? "result" : asRecord(obj.init) ? "init" : "");
  if (!rawType) return null;

  if (rawType === "step_update") {
    return extractAgyStepUpdate(obj, nestedStep);
  }
  if (rawType === "result" && nestedResult) {
    return extractAgyResult(nestedResult);
  }
  if (rawType === "thread.started" || rawType === "turn.started" || rawType === "turn.completed" || rawType === "turn.failed") {
    const isErr = rawType === "turn.failed";
    const isDone = rawType === "turn.completed";
    const summary = isErr ? strField(obj, "error") || strField(obj, "message") || rawType : rawType;
    return { isStreamJson: true, provider: "codex", badge: isErr ? "Ошибка" : isDone ? "Итог" : "Шаг", summary, tone: isErr ? "error" : "info" };
  }
  if (rawType === "item.started" || rawType === "item.updated" || rawType === "item.completed") {
    return extractCodexItemSummary(rawType, obj);
  }
  if (rawType === "assistant") return extractClaudeAssistantSummary(obj);
  if (rawType === "user") {
    return { isStreamJson: true, provider: "claude", badge: "Результат", summary: strField(obj, "text") || "tool_result", tone: "muted" };
  }
  if (rawType === "result") {
    const isErr = obj.is_error === true || strField(obj, "subtype").toLowerCase() === "error";
    const summary = strField(obj, "result") || strField(obj, "error") || strField(obj, "message") || "Завершено";
    return { isStreamJson: true, provider: "claude", badge: isErr ? "Ошибка" : "Итог", summary, tone: isErr ? "error" : "info" };
  }
  if (rawType === "system" || rawType === "init") {
    const initObj = asRecord(obj.init);
    const isAgyInit = Boolean(initObj || strField(obj, "event").toLowerCase() === "init");
    const detail = [
      strField(obj, "subtype"),
      strField(obj, "model"),
      strField(initObj, "model"),
      strField(initObj, "conversation_id").slice(0, 12),
    ].filter(Boolean).join(" · ");
    return { isStreamJson: true, provider: isAgyInit ? "agy" : "claude", badge: "Старт", summary: detail || rawType, tone: "muted" };
  }
  if (rawType === "error") {
    return { isStreamJson: true, badge: "Ошибка", summary: strField(obj, "message") || strField(obj, "error") || "error", tone: "error" };
  }
  return { isStreamJson: true, badge: rawType, summary: strField(obj, "message") || strField(obj, "text") || rawType, tone: "default" };
}
