import {
  deletePluginSecret as deletePluginSecretApi,
  disablePlugin as disablePluginApi,
  enablePlugin as enablePluginApi,
  listPlugins as listPluginsApi,
  patchPluginConfig as patchPluginConfigApi,
  putPluginSecret as putPluginSecretApi,
  testPlugin as testPluginApi,
  trustPlugin as trustPluginApi,
} from "@/api/generated/desk";
import { getDeskApiError } from "./http-helpers";

export const MAX_PLUGIN_SCHEMA_FIELDS = 32;
export const MAX_PLUGIN_ARRAY_ITEMS = 64;

export type PluginFieldType =
  | "string"
  | "boolean"
  | "integer"
  | "enum"
  | "secret"
  | "array<string>";

export type PluginStringFormat = "url" | "hostname" | "path" | "duration";

export interface PluginFieldOption {
  value: string;
  label?: string;
}

export interface PluginConfigField {
  key: string;
  name?: string;
  type: PluginFieldType;
  label?: string;
  description?: string;
  help?: string;
  placeholder?: string;
  required?: boolean;
  secret?: boolean;
  format?: PluginStringFormat;
  default?: unknown;
  options?: Array<string | PluginFieldOption>;
  enum?: string[];
  pattern?: string;
  min?: number;
  max?: number;
  min_length?: number;
  max_length?: number;
  max_items?: number;
  group?: string;
}

export interface PluginConfigGroup {
  id: string;
  label: string;
  description?: string;
  collapsed?: boolean;
}

export interface PluginConfigSchema {
  fields: PluginConfigField[];
  groups?: PluginConfigGroup[];
}

export interface PluginSecretStatus {
  configured: boolean;
  updated_at?: string;
}

export type PluginState =
  | "running"
  | "idle"
  | "disabled"
  | "unconfigured"
  | "degraded"
  | "error"
  | "paused_drift"
  | "pending_operator_approval";

export type PluginOrigin = "official" | "custom" | "local" | "repo_declared";

export interface PluginInfo {
  id: string;
  display_name: string;
  description: string;
  version: string;
  origin: PluginOrigin;
  state: PluginState;
  enabled: boolean;
  capabilities: string[];
  sandbox_mode?: string;
  latency_ms?: number;
  last_used_at?: string;
  error?: string;
  config_schema: PluginConfigSchema;
  config: Record<string, unknown>;
  secrets: Record<string, PluginSecretStatus>;
}

export interface PluginHealthTestResult {
  ok: boolean;
  status: string;
  latency_ms: number;
  detail?: string;
}

interface RawPluginField {
  key?: string;
  name?: string;
  type?: string;
  label?: string;
  description?: string;
  help?: string;
  placeholder?: string;
  required?: boolean;
  secret?: boolean;
  format?: string;
  default?: unknown;
  options?: Array<string | PluginFieldOption>;
  enum?: string[];
  pattern?: string;
  min?: number;
  max?: number;
  min_length?: number;
  max_length?: number;
  max_items?: number;
  group?: string;
}

interface RawPluginInfo {
  id?: string;
  name?: string;
  display_name?: string;
  description?: string;
  version?: string;
  origin?: string;
  state?: string;
  enabled?: boolean;
  capabilities?: unknown;
  sandbox_mode?: string;
  latency_ms?: number;
  last_used_at?: string;
  error?: string;
  config_schema?: {
    fields?: RawPluginField[];
    groups?: PluginConfigGroup[];
  };
  config?: Record<string, unknown>;
  secrets?: Record<string, Partial<PluginSecretStatus>>;
}

interface PluginListResponse {
  plugins?: RawPluginInfo[];
}

interface PluginMutationResponse extends RawPluginInfo {
  plugin?: RawPluginInfo;
}

interface PluginSecretResponse extends Partial<PluginSecretStatus> {
  secret?: Partial<PluginSecretStatus>;
}

const VALID_STATES = new Set<PluginState>([
  "running",
  "idle",
  "disabled",
  "unconfigured",
  "degraded",
  "error",
  "paused_drift",
  "pending_operator_approval",
]);

const VALID_ORIGINS = new Set<PluginOrigin>([
  "official",
  "custom",
  "local",
  "repo_declared",
]);

const VALID_FORMATS = new Set<PluginStringFormat>([
  "url",
  "hostname",
  "path",
  "duration",
]);

function resolveFieldType(raw: RawPluginField): {
  type: PluginFieldType;
  format?: PluginStringFormat;
} | null {
  if (raw.secret || raw.type === "secret") {
    return { type: "secret" };
  }
  const rawType = (raw.type ?? "").trim();
  const explicitFormat = VALID_FORMATS.has(raw.format as PluginStringFormat)
    ? (raw.format as PluginStringFormat)
    : undefined;
  const hasEnum =
    (Array.isArray(raw.options) && raw.options.length > 0) ||
    (Array.isArray(raw.enum) && raw.enum.length > 0);

  if (rawType === "boolean" || rawType === "bool") return { type: "boolean" };
  if (rawType === "integer" || rawType === "int") return { type: "integer" };
  if (rawType === "array<string>" || rawType === "string_list") {
    return { type: "array<string>" };
  }
  if (rawType === "enum") return { type: "enum" };
  if (rawType === "url") return { type: "string", format: "url" };
  if (rawType === "duration") return { type: "string", format: "duration" };
  if (rawType === "string") {
    return hasEnum
      ? { type: "enum" }
      : { type: "string", format: explicitFormat };
  }
  return null;
}

export function normalizePluginField(
  raw: RawPluginField,
): PluginConfigField | null {
  const key = (raw.key ?? raw.name ?? "").trim();
  if (!key) return null;
  const resolved = resolveFieldType(raw);
  if (!resolved) return null;
  const options = Array.isArray(raw.options)
    ? raw.options
    : Array.isArray(raw.enum)
      ? raw.enum
      : undefined;
  return {
    key,
    name: raw.name?.trim() || key,
    type: resolved.type,
    label: raw.label?.trim() || undefined,
    description: raw.description?.trim() || undefined,
    help: raw.help?.trim() || undefined,
    placeholder: raw.placeholder?.trim() || undefined,
    required: Boolean(raw.required),
    secret: resolved.type === "secret" || Boolean(raw.secret),
    format: resolved.format,
    default: resolved.type === "secret" ? undefined : raw.default,
    options,
    enum: Array.isArray(raw.enum) ? raw.enum : undefined,
    pattern: raw.pattern?.trim() || undefined,
    min: typeof raw.min === "number" ? raw.min : undefined,
    max: typeof raw.max === "number" ? raw.max : undefined,
    min_length: typeof raw.min_length === "number" ? raw.min_length : undefined,
    max_length: typeof raw.max_length === "number" ? raw.max_length : undefined,
    max_items: typeof raw.max_items === "number" ? raw.max_items : undefined,
    group: raw.group?.trim() || undefined,
  };
}

export function normalizePluginSchema(
  raw?: { fields?: RawPluginField[]; groups?: PluginConfigGroup[] } | null,
): PluginConfigSchema {
  const fields: PluginConfigField[] = [];
  const seen = new Set<string>();
  for (const item of raw?.fields ?? []) {
    if (fields.length >= MAX_PLUGIN_SCHEMA_FIELDS) break;
    const normalized = normalizePluginField(item);
    if (!normalized || seen.has(normalized.key)) continue;
    seen.add(normalized.key);
    fields.push(normalized);
  }
  const groups = Array.isArray(raw?.groups)
    ? raw.groups
        .filter((g) => Boolean(g?.id?.trim() && g?.label?.trim()))
        .map((g) => ({
          id: g.id.trim(),
          label: g.label.trim(),
          description: g.description?.trim() || undefined,
          collapsed: Boolean(g.collapsed),
        }))
    : undefined;
  return groups && groups.length > 0 ? { fields, groups } : { fields };
}

export function normalizePluginInfo(raw?: RawPluginInfo | null): PluginInfo | null {
  const id = raw?.id?.trim() ?? "";
  if (!id) return null;
  const schema = normalizePluginSchema(raw?.config_schema);
  const secretKeys = new Set(
    schema.fields
      .filter((f) => f.type === "secret" || f.secret)
      .map((f) => f.key),
  );
  const safeConfig: Record<string, unknown> = {};
  if (raw?.config && typeof raw.config === "object") {
    for (const [k, v] of Object.entries(raw.config)) {
      if (!secretKeys.has(k)) safeConfig[k] = v;
    }
  }
  const secrets: Record<string, PluginSecretStatus> = {};
  if (raw?.secrets && typeof raw.secrets === "object") {
    for (const [k, st] of Object.entries(raw.secrets)) {
      secrets[k] = {
        configured: Boolean(st?.configured),
        updated_at: st?.updated_at?.trim() || undefined,
      };
    }
  }
  const state: PluginState = VALID_STATES.has(raw?.state as PluginState)
    ? (raw?.state as PluginState)
    : raw?.enabled
      ? "idle"
      : "disabled";
  const origin: PluginOrigin = VALID_ORIGINS.has(raw?.origin as PluginOrigin)
    ? (raw?.origin as PluginOrigin)
    : "custom";
  return {
    id,
    display_name: (raw?.display_name ?? raw?.name ?? id).trim() || id,
    description: (raw?.description ?? "").trim(),
    version: (raw?.version ?? "0.0.0").trim(),
    origin,
    state,
    enabled: Boolean(raw?.enabled),
    capabilities: Array.isArray(raw?.capabilities)
      ? raw.capabilities.filter((c): c is string => typeof c === "string" && c.trim().length > 0)
      : [],
    sandbox_mode: raw?.sandbox_mode?.trim() || undefined,
    latency_ms: typeof raw?.latency_ms === "number" ? raw.latency_ms : undefined,
    last_used_at: raw?.last_used_at?.trim() || undefined,
    error: raw?.error?.trim() || undefined,
    config_schema: schema,
    config: safeConfig,
    secrets,
  };
}

function unwrapPluginResponse(
  data: PluginMutationResponse | undefined,
): PluginInfo | null {
  if (!data) return null;
  return normalizePluginInfo(data.plugin ?? data);
}

export function formatPluginApiError(err: unknown, fallback: string): string {
  const apiError = getDeskApiError(err);
  if (apiError) {
    const detail = (apiError.detail || apiError.message || "").trim();
    if (detail && !/^HTTP \d+$/.test(detail)) return detail;
  }
  if (err instanceof Error && err.message.trim()) return err.message.trim();
  return fallback;
}

export async function fetchPlugins(signal?: AbortSignal): Promise<PluginInfo[]> {
  const data = (await listPluginsApi({ signal })) as
    | PluginListResponse
    | RawPluginInfo[]
    | undefined;
  const rawList = Array.isArray(data) ? data : (data?.plugins ?? []);
  return rawList
    .map((item) => normalizePluginInfo(item))
    .filter((item): item is PluginInfo => item !== null);
}

export async function enablePlugin(id: string): Promise<PluginInfo | null> {
  const data = (await enablePluginApi(encodeURIComponent(id))) as
    | PluginMutationResponse
    | undefined;
  return unwrapPluginResponse(data);
}

export async function disablePlugin(id: string): Promise<PluginInfo | null> {
  const data = (await disablePluginApi(encodeURIComponent(id))) as
    | PluginMutationResponse
    | undefined;
  return unwrapPluginResponse(data);
}

export async function trustPlugin(id: string): Promise<PluginInfo | null> {
  const data = (await trustPluginApi(encodeURIComponent(id))) as
    | PluginMutationResponse
    | undefined;
  return unwrapPluginResponse(data);
}

export async function testPlugin(id: string): Promise<PluginHealthTestResult> {
  const data = (await testPluginApi(encodeURIComponent(id))) as
    | Partial<PluginHealthTestResult>
    | undefined;
  return {
    ok: Boolean(data?.ok),
    status: (data?.status ?? (data?.ok ? "ok" : "error")).trim(),
    latency_ms: typeof data?.latency_ms === "number" ? data.latency_ms : 0,
    detail: data?.detail?.trim() || undefined,
  };
}

export async function updatePluginConfig(
  id: string,
  config: Record<string, unknown>,
): Promise<PluginInfo | null> {
  const data = (await patchPluginConfigApi(encodeURIComponent(id), config)) as
    | PluginMutationResponse
    | undefined;
  return unwrapPluginResponse(data);
}

export async function setPluginSecret(
  id: string,
  key: string,
  value: string,
): Promise<PluginSecretStatus> {
  const data = (await putPluginSecretApi(
    encodeURIComponent(id),
    encodeURIComponent(key),
    { value },
  )) as PluginSecretResponse | undefined;
  const src = data?.secret ?? data;
  return {
    configured: src?.configured ?? true,
    updated_at: src?.updated_at?.trim() || new Date().toISOString(),
  };
}

export async function deletePluginSecret(
  id: string,
  key: string,
): Promise<void> {
  await deletePluginSecretApi(encodeURIComponent(id), encodeURIComponent(key));
}
