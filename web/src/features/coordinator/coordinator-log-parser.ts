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

const AGY_ERROR_STATES = new Set([
  "ERROR",
  "FAILED",
  "CANCELLED",
  "CANCELED",
  "DENIED",
  "REJECTED",
  "TIMED_OUT",
  "TIMEOUT",
  "ABORTED",
]);

const AGY_DONE_STATES = new Set(["DONE", "COMPLETED", "SUCCESS"]);
const AGY_ACTIVE_STATES = new Set(["ACTIVE", "RUNNING", "PENDING", "STARTED"]);

const GRAPHEME_SEGMENTER =
  typeof Intl !== "undefined" && typeof Intl.Segmenter === "function"
    ? new Intl.Segmenter(undefined, { granularity: "grapheme" })
    : null;

function asRecord(val: unknown): Record<string, unknown> | null {
  return val && typeof val === "object" && !Array.isArray(val)
    ? (val as Record<string, unknown>)
    : null;
}

function asRecordOrJson(val: unknown): Record<string, unknown> | null {
  const rec = asRecord(val);
  if (rec) return rec;
  if (typeof val === "string" && val.trim().startsWith("{")) {
    try {
      return asRecord(JSON.parse(val));
    } catch {
      return null;
    }
  }
  return null;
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

function firstNumField(obj: Record<string, unknown> | null, keys: readonly string[]): number | null {
  for (const key of keys) {
    const val = numField(obj, key);
    if (val !== null) return val;
  }
  return null;
}

function truncateUnicode(
  val: string,
  maxGraphemes: number,
  ellipsis = "…",
): string {
  if (val.length <= maxGraphemes) return val;
  if (GRAPHEME_SEGMENTER) {
    let count = 0;
    for (const seg of GRAPHEME_SEGMENTER.segment(val)) {
      if (count === maxGraphemes) {
        return `${val.slice(0, seg.index)}${ellipsis}`;
      }
      count += 1;
    }
    return val;
  }
  const chars = Array.from(val);
  return chars.length > maxGraphemes
    ? `${chars.slice(0, maxGraphemes).join("")}${ellipsis}`
    : val;
}

function extractErrorText(obj: Record<string, unknown> | null): string {
  if (!obj) return "";
  const errObj = asRecord(obj.error);
  if (errObj) {
    const nested =
      strField(errObj, "message") ||
      strField(errObj, "error") ||
      strField(errObj, "text");
    if (nested) return nested;
  }
  return strField(obj, "error") || strField(obj, "message");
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
    "CommandLine", "command_line", "command", "Command", "cmd",
    "Path", "path", "file_path", "filePath", "FilePath",
    "TargetFile", "target_file", "AbsolutePath", "absolute_path",
    "DirectoryPath", "directory_path", "SearchPath", "search_path",
    "Query", "query", "Pattern", "pattern", "url", "Url", "toolSummary",
  ];
  for (const key of keys) {
    const val = strField(params, key);
    if (val) return truncateUnicode(val, 140);
  }
  return "";
}

function extractAgyExitCode(
  su: Record<string, unknown>,
  toolInfo: Record<string, unknown> | null,
): number | null {
  const toolResult = asRecord(toolInfo?.result);
  return (
    firstNumField(toolInfo, ["exit_code", "exitCode", "code"]) ??
    firstNumField(toolResult, ["exit_code", "exitCode", "code"]) ??
    firstNumField(su, ["exit_code", "exitCode"])
  );
}

function extractAgyToolStep(
  su: Record<string, unknown>,
  state: string,
  isErr: boolean,
  usage: Record<string, unknown> | null,
  duration: number | null,
): ReadableStreamLogEntry {
  const toolInfo = asRecord(su.tool_info) ?? asRecord(su.toolInfo);
  const toolParams =
    asRecord(toolInfo?.parameters) ??
    asRecord(toolInfo?.args) ??
    asRecord(toolInfo?.input) ??
    asRecord(su.parameters) ??
    asRecord(su.args) ??
    asRecord(su.input);
  const toolName =
    strField(su, "tool_name") ||
    strField(su, "toolName") ||
    strField(toolInfo, "tool_name") ||
    strField(toolInfo, "toolName") ||
    strField(toolInfo, "name") ||
    "tool";
  const exitCode = extractAgyExitCode(su, toolInfo);
  const hasNonZeroExit = exitCode !== null && exitCode !== 0;
  const isToolErr = isErr || hasNonZeroExit;
  const paramDetail = extractToolDetail(toolParams);
  const metrics = formatUsageMetrics(usage, duration);
  const stateTag = hasNonZeroExit
    ? `exit=${exitCode}`
    : AGY_DONE_STATES.has(state)
      ? "готово"
      : AGY_ACTIVE_STATES.has(state)
        ? "выполняется"
        : state.toLowerCase();
  const detailParts = [paramDetail, stateTag, metrics].filter(Boolean);
  return {
    isStreamJson: true,
    provider: "agy",
    badge: isToolErr ? "Ошибка" : "Инструмент",
    summary: toolName,
    detail: detailParts.join(" · ") || undefined,
    tone: isToolErr ? "error" : "info",
  };
}

function extractAgyStepUpdate(
  obj: Record<string, unknown>,
  nestedStep: Record<string, unknown> | null,
): ReadableStreamLogEntry {
  const su = nestedStep ?? obj;
  const stepType = (strField(su, "step_type") || strField(su, "stepType")).toLowerCase();
  const state = (
    strField(su, "state") ||
    strField(su, "status") ||
    (nestedStep ? strField(obj, "state") || strField(obj, "status") : "")
  ).toUpperCase();
  const isErr = AGY_ERROR_STATES.has(state);
  const stepIdx =
    firstNumField(su, ["step_index", "stepIndex", "index"]) ??
    (nestedStep ? firstNumField(obj, ["step_index", "stepIndex", "index"]) : null);
  const duration =
    firstNumField(su, ["duration_seconds", "durationSeconds"]) ??
    (nestedStep ? firstNumField(obj, ["duration_seconds", "durationSeconds"]) : null);
  const usage = asRecord(su.usage) ?? (nestedStep ? asRecord(obj.usage) : null);

  if (stepType === "tool") {
    return extractAgyToolStep(su, state, isErr, usage, duration);
  }

  if (stepType === "agent_response" || stepType === "thinking") {
    const isThinking = stepType === "thinking";
    const text =
      strField(su, "text") ||
      strField(su, "message") ||
      strField(su, "response");
    const prefix = stepIdx !== null ? `Шаг #${stepIdx}` : "Шаг";
    const fallback = isThinking
      ? `${prefix} · размышление`
      : AGY_DONE_STATES.has(state)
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
    strField(su, "step") ||
    strField(obj, "step") ||
    strField(su, "status") ||
    strField(obj, "status") ||
    (stepType || state.toLowerCase()) ||
    "update";
  const detail =
    strField(su, "message") ||
    strField(obj, "message") ||
    strField(su, "tool") ||
    strField(obj, "tool") ||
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

function extractAgyResult(
  obj: Record<string, unknown>,
  resultObj: Record<string, unknown>,
): ReadableStreamLogEntry {
  const status = (strField(resultObj, "status") || strField(obj, "status")).toUpperCase();
  const subtype = strField(obj, "subtype").toLowerCase();
  const errorText = extractErrorText(resultObj) || extractErrorText(obj);
  const hasExplicitError = Boolean(
    strField(resultObj, "error") ||
    asRecord(resultObj.error) ||
    strField(obj, "error") ||
    asRecord(obj.error),
  );
  const isErr =
    AGY_ERROR_STATES.has(status) ||
    subtype === "error" ||
    resultObj.is_error === true ||
    obj.is_error === true ||
    hasExplicitError;
  const summary =
    (isErr ? errorText : "") ||
    strField(resultObj, "response") ||
    strField(resultObj, "message") ||
    strField(obj, "message") ||
    (status ? `Статус: ${status}` : "Завершено");
  const turns = numField(resultObj, "num_turns") ?? numField(obj, "num_turns");
  const usage = asRecord(resultObj.usage) ?? asRecord(obj.usage);
  const duration =
    firstNumField(resultObj, ["duration_seconds", "durationSeconds"]) ??
    firstNumField(obj, ["duration_seconds", "durationSeconds"]);
  const metrics = formatUsageMetrics(usage, duration);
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
  const tools: Array<{ name: string; detail: string }> = [];
  const texts: string[] = [];

  for (const part of content) {
    const rec = asRecord(part);
    if (!rec) continue;
    const kind = strField(rec, "type").toLowerCase();
    if (kind === "tool_use") {
      const name = strField(rec, "name") || "tool";
      const detail = extractToolDetail(asRecord(rec.input));
      tools.push({ name, detail });
    } else if (kind === "text") {
      const text = strField(rec, "text");
      if (text) texts.push(text);
    }
  }

  const combinedText = texts.join(" ");
  if (tools.length > 0) {
    const summary = tools.map((t) => t.name).join(", ");
    const detailParts = [
      ...tools.map((t) => t.detail).filter(Boolean),
      combinedText ? truncateUnicode(combinedText, 140) : "",
    ].filter(Boolean);
    return {
      isStreamJson: true,
      provider: "claude",
      badge: "Инструмент",
      summary,
      detail: detailParts.join(" · ") || undefined,
      tone: "info",
    };
  }

  if (combinedText) {
    return { isStreamJson: true, provider: "claude", badge: "Ответ", summary: combinedText, tone: "default" };
  }

  const fallback = strField(obj, "text") || strField(msg, "text") || "assistant message";
  return { isStreamJson: true, provider: "claude", badge: "Ответ", summary: fallback, tone: "default" };
}

function extractToolResultContent(rec: Record<string, unknown>): string {
  const direct = strField(rec, "content");
  if (direct) return direct;
  if (Array.isArray(rec.content)) {
    const parts: string[] = [];
    for (const elem of rec.content) {
      const text = strField(asRecord(elem), "text");
      if (text) parts.push(text);
    }
    if (parts.length > 0) return parts.join(" ");
  }
  return strField(rec, "text");
}

function extractClaudeUserSummary(obj: Record<string, unknown>): ReadableStreamLogEntry {
  const msg = asRecord(obj.message);
  const content = Array.isArray(msg?.content) ? msg.content : Array.isArray(obj.content) ? obj.content : [];
  const results: Array<{ text: string; isError: boolean }> = [];

  for (const part of content) {
    const rec = asRecord(part);
    if (!rec || strField(rec, "type").toLowerCase() !== "tool_result") continue;
    results.push({
      text: extractToolResultContent(rec),
      isError: rec.is_error === true,
    });
  }

  if (results.length > 0) {
    const hasError = results.some((r) => r.isError);
    const texts = results.map((r) => r.text).filter(Boolean);
    const summary =
      texts.length > 1
        ? texts.map((t) => truncateUnicode(t, 140)).join(" · ")
        : texts[0] || "tool_result";
    return {
      isStreamJson: true,
      provider: "claude",
      badge: hasError ? "Ошибка" : "Результат",
      summary,
      tone: hasError ? "error" : "muted",
    };
  }

  const isErr = obj.is_error === true;
  return {
    isStreamJson: true,
    provider: "claude",
    badge: isErr ? "Ошибка" : "Результат",
    summary: strField(obj, "text") || strField(msg, "text") || "tool_result",
    tone: isErr ? "error" : "muted",
  };
}

function extractCodexFileChangePaths(item: Record<string, unknown> | null): string[] {
  if (!item) return [];
  const paths: string[] = [];
  const seen = new Set<string>();
  const add = (raw: string) => {
    if (raw && !seen.has(raw)) {
      seen.add(raw);
      paths.push(raw);
    }
  };
  if (Array.isArray(item.changes)) {
    for (const entry of item.changes) {
      add(strField(asRecord(entry), "path"));
    }
  }
  add(strField(item, "path"));
  return paths;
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
    const args =
      asRecordOrJson(item?.arguments) ??
      asRecordOrJson(item?.input) ??
      asRecordOrJson(item?.parameters);
    let detail: string;
    if (itemType === "file_change") {
      const paths = extractCodexFileChangePaths(item);
      detail = paths.length > 0 ? truncateUnicode(paths.join(", "), 140) : tool;
    } else if (itemType === "command_execution") {
      detail = strField(item, "command") || extractToolDetail(args) || strField(item, "path") || tool;
    } else {
      detail =
        strField(item, "command") ||
        strField(item, "path") ||
        extractToolDetail(args) ||
        strField(item, "server") ||
        tool;
    }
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
    return extractAgyResult(obj, nestedResult);
  }
  if (
    rawType === "thread.started" ||
    rawType === "turn.started" ||
    rawType === "turn.completed" ||
    rawType === "thread.completed" ||
    rawType === "session.completed" ||
    rawType === "turn.failed"
  ) {
    const isErr = rawType === "turn.failed";
    const isDone =
      rawType === "turn.completed" ||
      rawType === "thread.completed" ||
      rawType === "session.completed";
    const summary = isErr ? extractErrorText(obj) || rawType : rawType;
    return {
      isStreamJson: true,
      provider: "codex",
      badge: isErr ? "Ошибка" : isDone ? "Итог" : "Шаг",
      summary,
      tone: isErr ? "error" : "info",
    };
  }
  if (rawType === "item.started" || rawType === "item.updated" || rawType === "item.completed") {
    return extractCodexItemSummary(rawType, obj);
  }
  if (rawType === "assistant") return extractClaudeAssistantSummary(obj);
  if (rawType === "user") return extractClaudeUserSummary(obj);
  if (rawType === "result") {
    const isErr = obj.is_error === true || strField(obj, "subtype").toLowerCase() === "error";
    const summary =
      (isErr ? extractErrorText(obj) : "") ||
      strField(obj, "result") ||
      strField(obj, "error") ||
      strField(obj, "message") ||
      "Завершено";
    return { isStreamJson: true, provider: "claude", badge: isErr ? "Ошибка" : "Итог", summary, tone: isErr ? "error" : "info" };
  }
  if (rawType === "system" || rawType === "init") {
    const initObj = asRecord(obj.init);
    const isAgyInit = Boolean(initObj || strField(obj, "event").toLowerCase() === "init");
    const detail = [
      strField(obj, "subtype"),
      strField(obj, "model"),
      strField(initObj, "model"),
      truncateUnicode(strField(initObj, "conversation_id"), 12, ""),
    ].filter(Boolean).join(" · ");
    return { isStreamJson: true, provider: isAgyInit ? "agy" : "claude", badge: "Старт", summary: detail || rawType, tone: "muted" };
  }
  if (rawType === "error") {
    return { isStreamJson: true, badge: "Ошибка", summary: extractErrorText(obj) || "error", tone: "error" };
  }
  return { isStreamJson: true, badge: rawType, summary: strField(obj, "message") || strField(obj, "text") || rawType, tone: "default" };
}
