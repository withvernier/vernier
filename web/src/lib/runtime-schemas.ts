import { z } from "zod";

export type SafeParseResult<T> =
  | { ok: true; data: T }
  | { ok: false; error: string };

const UNSAFE_OBJECT_KEYS = new Set(["__proto__", "constructor", "prototype"]);

function hasControlChars(value: string): boolean {
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i);
    if (code <= 0x1f || code === 0x7f) return true;
  }
  return false;
}

export function hasUnsafePrototypeKeys(
  value: unknown,
  seen: Set<object> = new Set(),
): boolean {
  if (value === null || typeof value !== "object") return false;
  if (seen.has(value)) return false;
  seen.add(value);
  if (Array.isArray(value)) {
    return value.some((item) => hasUnsafePrototypeKeys(item, seen));
  }
  for (const key of Object.getOwnPropertyNames(value)) {
    if (UNSAFE_OBJECT_KEYS.has(key)) return true;
    if (hasUnsafePrototypeKeys((value as Record<string, unknown>)[key], seen)) {
      return true;
    }
  }
  return false;
}

function formatZodError(error: z.ZodError): string {
  const first = error.issues[0];
  if (!first) return "Validation failed";
  const path = first.path.length > 0 ? `${first.path.join(".")}: ` : "";
  return `${path}${first.message}`;
}

export function safeParseWithSchema<T>(
  schema: z.ZodType<T>,
  raw: unknown,
): SafeParseResult<T> {
  try {
    if (hasUnsafePrototypeKeys(raw)) {
      return { ok: false, error: "Unsafe prototype key detected" };
    }
    const parsed = schema.safeParse(raw);
    if (!parsed.success) return { ok: false, error: formatZodError(parsed.error) };
    return { ok: true, data: parsed.data };
  } catch (err) {
    return {
      ok: false,
      error: err instanceof Error ? err.message : "Unexpected validation error",
    };
  }
}

// --- Desk SSE (/api/events) schemas ---

export const DeskSSEUpdateEventSchema = z
  .object({
    rev: z.number().int().nonnegative().optional(),
    kind: z.string().trim().min(1),
    task: z.string().optional(),
    part: z.string().optional(),
    run: z.number().int().nonnegative().optional(),
    letter: z.number().int().nonnegative().optional(),
    request: z.number().int().nonnegative().optional(),
    lease_fingerprint: z.string().optional(),
    reason: z.string().optional(),
    ts: z.string().optional(),
  })
  .passthrough();

export const DeskSSEHeartbeatEventSchema = z
  .object({
    kind: z.enum(["ping", "heartbeat"]).optional(),
    rev: z.number().int().nonnegative().optional(),
    ts: z.string().trim().min(1),
  })
  .passthrough();

export const DeskSSEEventSchema = z.union([
  DeskSSEUpdateEventSchema,
  DeskSSEHeartbeatEventSchema,
]);

export type DeskSSEUpdateEvent = z.infer<typeof DeskSSEUpdateEventSchema>;
export type DeskSSEHeartbeatEvent = z.infer<typeof DeskSSEHeartbeatEventSchema>;
export type DeskSSEEvent = (DeskSSEUpdateEvent | DeskSSEHeartbeatEvent) & {
  kind: string;
};

export function parseDeskSSEEvent(raw: unknown): SafeParseResult<DeskSSEEvent> {
  let candidate: unknown = raw;
  if (typeof raw === "string") {
    const trimmed = raw.trim();
    if (!trimmed) return { ok: false, error: "Empty SSE payload" };
    try {
      candidate = JSON.parse(trimmed);
    } catch {
      return { ok: false, error: "Malformed SSE JSON payload" };
    }
  }
  if (candidate === null || typeof candidate !== "object" || Array.isArray(candidate)) {
    return { ok: false, error: "SSE payload must be a JSON object" };
  }
  const parsed = safeParseWithSchema(DeskSSEEventSchema, candidate);
  if (!parsed.ok) return parsed;
  const normalizedKind = (parsed.data.kind ?? "heartbeat").trim().toLowerCase();
  return { ok: true, data: { ...parsed.data, kind: normalizedKind } };
}

// --- WKWebView / macOS bridge schemas ---

export const MACOS_STATIC_NATIVE_COMMANDS = [
  "coordinator",
  "chat",
  "stream",
  "today",
  "knowledge",
  "graph",
  "expose",
  "search",
  "new-task",
  "agent-workspace",
  "toggle-theme",
  "refresh",
] as const;

export type MacosStaticNativeCommand = (typeof MACOS_STATIC_NATIVE_COMMANDS)[number];
export const MacosStaticNativeCommandSchema = z.enum(MACOS_STATIC_NATIVE_COMMANDS);

export const MacosOpenNativeCommandSchema = z.string().refine(
  (value) => {
    if (!value.startsWith("open:") || hasControlChars(value)) return false;
    const code = value.slice(5).trim();
    return code.length > 0 && code.length <= 128;
  },
  { message: "Invalid open:<target> native command" },
);

export const MacosNativeCommandSchema = z.union([
  MacosStaticNativeCommandSchema,
  MacosOpenNativeCommandSchema,
  z
    .string()
    .regex(
      /^live:(?:changes:[A-Z][A-Z0-9]{1,9}-[1-9]\d{0,14}|(?:editor|terminal|hold-release):[A-Z][A-Z0-9]{1,9}-[1-9]\d{0,14}:R[1-9]\d{0,14}:[1-9]\d{0,14})$/,
    ),
]);
export type MacosNativeCommand = z.infer<typeof MacosNativeCommandSchema>;

export const MacosToastKindSchema = z.enum(["success", "warning", "info", "error"]);
export type MacosToastKind = z.infer<typeof MacosToastKindSchema>;

export const MacosNotifyStatusSchema = z
  .object({
    status: z.string().trim().min(1),
    enabled: z.boolean(),
    toastMessage: z.string().nullable().optional(),
    toastKind: MacosToastKindSchema.optional(),
  })
  .passthrough();
export type MacosNotifyStatusPayload = z.infer<typeof MacosNotifyStatusSchema>;

export const MacosMenuPendingItemSchema = z.object({
  code: z.string().min(1),
  title: z.string(),
  level: z.string().min(1),
});

export const MacosMenuActiveRunItemSchema = z.object({
  code: z.string().min(1),
  title: z.string(),
  part: z.string(),
  holdActive: z.boolean().optional(),
  leaseFingerprint: z.string().optional(),
});

export const MacosMenuStatePayloadSchema = z.object({
  project: z.string(),
  pending: z.array(MacosMenuPendingItemSchema),
  activeRuns: z.array(MacosMenuActiveRunItemSchema),
});

export const MacosNotifyPayloadSchema = z.object({
  id: z.string().min(1),
  title: z.string().min(1),
  body: z.string(),
  code: z.string().optional(),
});

export const MacosNotifyDismissPayloadSchema = z.object({
  ids: z.array(z.string().min(1)),
});

export const MacosNotifyControlActionSchema = z.enum([
  "toggle",
  "test",
  "status",
  "open-settings",
]);

export const MacosBadgePayloadSchema = z.number().int().nonnegative();

export const MacOSBridgeEventSchema = z.discriminatedUnion("type", [
  z.object({ type: z.literal("command"), payload: MacosNativeCommandSchema }),
  z.object({ type: z.literal("notify-status"), payload: MacosNotifyStatusSchema }),
]);
export type MacOSBridgeEvent = z.infer<typeof MacOSBridgeEventSchema>;

export function parseMacosNativeCommand(
  raw: unknown,
): SafeParseResult<MacosNativeCommand> {
  return safeParseWithSchema(MacosNativeCommandSchema, raw);
}

export function parseMacosNotifyStatus(
  raw: unknown,
): SafeParseResult<MacosNotifyStatusPayload> {
  if (raw === null || typeof raw !== "object" || Array.isArray(raw)) {
    return { ok: false, error: "Notify status payload must be an object" };
  }
  return safeParseWithSchema(MacosNotifyStatusSchema, raw);
}

export function parseMacOSBridgeEvent(
  raw: unknown,
): SafeParseResult<MacOSBridgeEvent> {
  if (raw === null || typeof raw !== "object" || Array.isArray(raw)) {
    return { ok: false, error: "macOS bridge event must be an object" };
  }
  return safeParseWithSchema(MacOSBridgeEventSchema, raw);
}
