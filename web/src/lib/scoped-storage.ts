const STORAGE_ORIGIN_FALLBACK = "local";
const STORAGE_PROJECT_FALLBACK = "default";

let activeProjectKey = "";

function normalizeSegment(raw: string | null | undefined, fallback: string): string {
  const trimmed = (raw ?? "").trim();
  return trimmed || fallback;
}

export function detectProjectSlugFromPath(pathname?: string): string {
  const path =
    pathname ??
    (typeof window !== "undefined" ? window.location?.pathname ?? "" : "");
  const match = /^\/p\/([^/?#]+)(?:\/|$)/.exec(path);
  if (!match?.[1]) return "";
  try {
    return decodeURIComponent(match[1]).trim();
  } catch {
    return match[1].trim();
  }
}

export function setActiveStorageProjectKey(projectKey: string | null | undefined): void {
  activeProjectKey = (projectKey ?? "").trim();
}

export function getActiveStorageProjectKey(): string {
  return activeProjectKey || detectProjectSlugFromPath();
}

export function resolveStorageOrigin(originOverride?: string): string {
  if (typeof originOverride === "string" && originOverride.trim()) {
    return originOverride.trim();
  }
  if (typeof window !== "undefined") {
    const origin = window.location?.origin;
    if (origin && origin !== "null") return origin;
  }
  return STORAGE_ORIGIN_FALLBACK;
}

export function scopedStorageKey(
  baseKey: string,
  projectKey?: string | null,
  originOverride?: string,
): string {
  const origin = resolveStorageOrigin(originOverride);
  const project = normalizeSegment(
    projectKey ?? getActiveStorageProjectKey(),
    STORAGE_PROJECT_FALLBACK,
  );
  return `${baseKey}::${encodeURIComponent(origin)}::${encodeURIComponent(project)}`;
}

function defaultStorage(): Storage | null {
  try {
    return typeof globalThis !== "undefined" && "localStorage" in globalThis
      ? globalThis.localStorage
      : null;
  } catch {
    return null;
  }
}

export function readScopedStorageItem(
  baseKey: string,
  projectKey?: string | null,
  storage?: Pick<Storage, "getItem"> | null,
): string | null {
  const store = storage === undefined ? defaultStorage() : storage;
  if (!store) return null;
  try {
    const scopedKey = scopedStorageKey(baseKey, projectKey);
    const scopedValue = store.getItem(scopedKey);
    if (scopedValue !== null) return scopedValue;
    return store.getItem(baseKey);
  } catch {
    return null;
  }
}

export function writeScopedStorageItem(
  baseKey: string,
  value: string | null,
  projectKey?: string | null,
  storage?: Pick<Storage, "setItem" | "removeItem"> | null,
): void {
  const store = storage === undefined ? defaultStorage() : storage;
  if (!store) return;
  try {
    const scopedKey = scopedStorageKey(baseKey, projectKey);
    if (value === null || value === "") {
      store.removeItem(scopedKey);
    } else {
      store.setItem(scopedKey, value);
    }
  } catch {
    // Ignore private-mode or quota errors.
  }
}
