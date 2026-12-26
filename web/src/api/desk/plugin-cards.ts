export const MAX_UI_CARD_BLOCKS = 16;
export const MAX_UI_COMMANDS = 32;

const MAX_CARD_TITLE_LEN = 160;
const MAX_CARD_SUBTITLE_LEN = 320;
const MAX_BLOCK_LABEL_LEN = 128;
const MAX_BLOCK_VALUE_LEN = 4096;
const MAX_BLOCK_ALT_TEXT_LEN = 256;
const MAX_COMMAND_LABEL_LEN = 128;
const MAX_COMMAND_DESC_LEN = 320;

export type PluginUISurface = "entity" | "diff" | "stream";

export type PluginBadgeTone =
  "neutral" | "info" | "success" | "warn" | "danger";

export type PluginUICardBlockType =
  "key_value" | "badge" | "text" | "image_ref" | "action_button";

export interface PluginUIImageFileRef {
  url?: string;
  mime_type?: "image/png" | "image/webp";
  filename?: string;
  sha256?: string;
  size_bytes?: number;
}

export interface UICardBlock {
  type: PluginUICardBlockType;
  label?: string;
  value?: string;
  tone?: PluginBadgeTone;
  action_id?: string;
  alt_text?: string;
  confirm_required?: boolean;
  image_url?: string;
  file?: PluginUIImageFileRef;
}

export interface PluginUICard {
  plugin_id: string;
  surface: PluginUISurface;
  title: string;
  subtitle?: string;
  blocks: UICardBlock[];
}

export interface PluginCommand {
  id: string;
  plugin_id: string;
  label: string;
  description?: string;
  action_id: string;
  confirm_required: boolean;
}

const VALID_SURFACES = new Set<PluginUISurface>(["entity", "diff", "stream"]);

const VALID_TONES = new Set<PluginBadgeTone>([
  "neutral",
  "info",
  "success",
  "warn",
  "danger",
]);

const VALID_BLOCK_TYPES = new Set<PluginUICardBlockType>([
  "key_value",
  "badge",
  "text",
  "image_ref",
  "action_button",
]);

const SAFE_IMAGE_MIMES = new Set<string>(["image/png", "image/webp"]);
const SAFE_IDENTIFIER_RE = /^[A-Za-z0-9][A-Za-z0-9._:/-]{0,127}$/;
const SAFE_PLUGIN_ID_RE = /^[a-z][a-z0-9._-]{1,63}$/;

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function isControlCode(code: number, allowNewline: boolean): boolean {
  if (allowNewline && code === 0x0a) return false;
  return code <= 0x1f || code === 0x7f;
}

function hasControlChars(value: string): boolean {
  for (let i = 0; i < value.length; i += 1) {
    if (isControlCode(value.charCodeAt(i), false)) return true;
  }
  return false;
}

function stripControlChars(value: string, allowNewline: boolean): string {
  let out = "";
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i);
    if (!isControlCode(code, allowNewline)) {
      out += value[i];
    }
  }
  return out;
}

function cleanSingleLine(value: unknown, maxLen: number): string {
  if (typeof value !== "string") return "";
  const cleaned = stripControlChars(value, false).trim();
  return cleaned.length > maxLen ? cleaned.slice(0, maxLen) : cleaned;
}

function cleanMultiLine(value: unknown, maxLen: number): string {
  if (typeof value !== "string") return "";
  const normalized = value.replace(/\r\n?/g, "\n");
  const cleaned = stripControlChars(normalized, true).trim();
  return cleaned.length > maxLen ? cleaned.slice(0, maxLen) : cleaned;
}

/**
 * Validates that an image_ref URL is strictly a safe relative Desk path under
 * `/api/plugins/` or `/files/` with no protocol scheme, traversal, or SVG suffix.
 */
export function isSafePluginImageURL(rawUrl: unknown): rawUrl is string {
  if (typeof rawUrl !== "string") return false;
  const trimmed = rawUrl.trim();
  if (!trimmed || hasControlChars(trimmed) || /\s/.test(trimmed)) {
    return false;
  }
  if (trimmed.includes("\\") || trimmed.startsWith("//")) {
    return false;
  }
  if (!trimmed.startsWith("/api/plugins/") && !trimmed.startsWith("/files/")) {
    return false;
  }
  const pathOnly = trimmed.split(/[?#]/, 1)[0] ?? "";
  let decoded = pathOnly;
  try {
    decoded = decodeURIComponent(pathOnly);
  } catch {
    return false;
  }
  if (decoded.includes("\\") || decoded.includes("//")) {
    return false;
  }
  const segments = decoded.split("/");
  for (const seg of segments) {
    if (seg === "." || seg === "..") {
      return false;
    }
  }
  if (decoded.toLowerCase().endsWith(".svg")) {
    return false;
  }
  return true;
}

function resolveTone(rawTone: unknown): PluginBadgeTone | undefined {
  if (typeof rawTone !== "string") return undefined;
  const trimmed = rawTone.trim() as PluginBadgeTone;
  return VALID_TONES.has(trimmed) ? trimmed : undefined;
}

function normalizeImageRefBlock(
  raw: Record<string, unknown>,
): UICardBlock | null {
  const rawFile = isRecord(raw.file) ? raw.file : undefined;
  const rawMime =
    typeof rawFile?.mime_type === "string"
      ? rawFile.mime_type.trim().toLowerCase()
      : undefined;
  if (
    rawMime !== undefined &&
    rawMime !== "" &&
    !SAFE_IMAGE_MIMES.has(rawMime)
  ) {
    return null;
  }

  const candidateUrl =
    typeof raw.image_url === "string"
      ? raw.image_url
      : typeof raw.url === "string"
        ? raw.url
        : typeof rawFile?.url === "string"
          ? rawFile.url
          : typeof raw.value === "string"
            ? raw.value
            : "";

  if (!isSafePluginImageURL(candidateUrl)) {
    return null;
  }

  const safeUrl = candidateUrl.trim();
  const label = cleanSingleLine(raw.label, MAX_BLOCK_LABEL_LEN);
  const altText = cleanSingleLine(raw.alt_text, MAX_BLOCK_ALT_TEXT_LEN);
  const file: PluginUIImageFileRef | undefined = rawFile
    ? {
        url: safeUrl,
        mime_type:
          rawMime === "image/png" || rawMime === "image/webp"
            ? rawMime
            : undefined,
        filename:
          cleanSingleLine(rawFile.filename, MAX_BLOCK_LABEL_LEN) || undefined,
        sha256: cleanSingleLine(rawFile.sha256, 64) || undefined,
        size_bytes:
          typeof rawFile.size_bytes === "number" && rawFile.size_bytes >= 0
            ? rawFile.size_bytes
            : undefined,
      }
    : undefined;

  return {
    type: "image_ref",
    label: label || undefined,
    alt_text: altText || undefined,
    image_url: safeUrl,
    file,
  };
}

function normalizeUICardBlock(raw: unknown): UICardBlock | null {
  if (!isRecord(raw) || typeof raw.type !== "string") return null;
  const blockType = raw.type.trim() as PluginUICardBlockType;
  if (!VALID_BLOCK_TYPES.has(blockType)) return null;

  switch (blockType) {
    case "key_value": {
      const label = cleanSingleLine(raw.label, MAX_BLOCK_LABEL_LEN);
      const value = cleanSingleLine(raw.value, MAX_BLOCK_VALUE_LEN);
      if (!label || !value) return null;
      return { type: "key_value", label, value };
    }
    case "badge": {
      const label = cleanSingleLine(raw.label, MAX_BLOCK_LABEL_LEN);
      const value = cleanSingleLine(raw.value, MAX_BLOCK_LABEL_LEN);
      if (!label && !value) return null;
      return {
        type: "badge",
        label: label || undefined,
        value: value || undefined,
        tone: resolveTone(raw.tone) ?? "neutral",
      };
    }
    case "text": {
      const label = cleanSingleLine(raw.label, MAX_BLOCK_LABEL_LEN);
      const value = cleanMultiLine(raw.value, MAX_BLOCK_VALUE_LEN);
      if (!value) return null;
      return {
        type: "text",
        label: label || undefined,
        value,
      };
    }
    case "image_ref":
      return normalizeImageRefBlock(raw);
    case "action_button": {
      const label = cleanSingleLine(raw.label, MAX_BLOCK_LABEL_LEN);
      const actionId = cleanSingleLine(raw.action_id, 128);
      if (!label || !SAFE_IDENTIFIER_RE.test(actionId)) return null;
      return {
        type: "action_button",
        label,
        action_id: actionId,
        tone: resolveTone(raw.tone),
        confirm_required: Boolean(raw.confirm_required),
      };
    }
  }
}

export function normalizePluginUICard(raw: unknown): PluginUICard | null {
  if (!isRecord(raw)) return null;
  const pluginId = cleanSingleLine(raw.plugin_id, 64);
  if (!SAFE_PLUGIN_ID_RE.test(pluginId)) return null;

  const surface =
    typeof raw.surface === "string"
      ? (raw.surface.trim() as PluginUISurface)
      : ("" as PluginUISurface);
  if (!VALID_SURFACES.has(surface)) return null;

  const title = cleanSingleLine(raw.title, MAX_CARD_TITLE_LEN);
  if (!title) return null;

  const subtitle = cleanSingleLine(raw.subtitle, MAX_CARD_SUBTITLE_LEN);
  const blocks: UICardBlock[] = [];
  if (Array.isArray(raw.blocks)) {
    for (const item of raw.blocks) {
      if (blocks.length >= MAX_UI_CARD_BLOCKS) break;
      const normalized = normalizeUICardBlock(item);
      if (normalized) blocks.push(normalized);
    }
  }

  return {
    plugin_id: pluginId,
    surface,
    title,
    subtitle: subtitle || undefined,
    blocks,
  };
}

export function normalizePluginCommands(raw: unknown): PluginCommand[] {
  const list = Array.isArray(raw)
    ? raw
    : isRecord(raw) && Array.isArray(raw.commands)
      ? raw.commands
      : [];

  const result: PluginCommand[] = [];
  const seen = new Set<string>();
  for (const item of list) {
    if (result.length >= MAX_UI_COMMANDS) break;
    if (!isRecord(item)) continue;
    const id = cleanSingleLine(item.id, 128);
    const pluginId = cleanSingleLine(item.plugin_id, 64);
    const label = cleanSingleLine(item.label, MAX_COMMAND_LABEL_LEN);
    const actionId = cleanSingleLine(item.action_id, 128);
    if (
      !SAFE_IDENTIFIER_RE.test(id) ||
      !SAFE_PLUGIN_ID_RE.test(pluginId) ||
      !label ||
      !SAFE_IDENTIFIER_RE.test(actionId)
    ) {
      continue;
    }
    const dedupeKey = `${pluginId}\0${id}`;
    if (seen.has(dedupeKey)) continue;
    seen.add(dedupeKey);
    const description = cleanSingleLine(item.description, MAX_COMMAND_DESC_LEN);
    result.push({
      id,
      plugin_id: pluginId,
      label,
      description: description || undefined,
      action_id: actionId,
      confirm_required: Boolean(item.confirm_required),
    });
  }
  return result;
}
