import { subscribeWithSelector } from "zustand/middleware";
import { createStore } from "zustand/vanilla";
import { withDeskRecovery } from "./desk/network";
import {
  clearAuthRequired,
  getSessionAuthToken,
  isApiDeskPath,
  isAuthRequired,
  isRemoteServerMode,
  notifyAuthRequired,
  resolveDeskUrl,
} from "./desk/auth-session";

export class DeskApiError extends Error {
  status: number;
  title?: string;
  detail?: string;

  constructor(status: number, message: string, title?: string, detail?: string) {
    super(message);
    this.name = "DeskApiError";
    this.status = status;
    this.title = title;
    this.detail = detail;
  }
}

export type DeskRequestInit = RequestInit & {
  baseURL?: string;
};

export interface UIVersionStoreState {
  observedVersion: string;
  updateAvailable: boolean;
  recordVersion: (version: string | null) => void;
}

export const uiVersionStore = createStore<UIVersionStoreState>()(
  subscribeWithSelector((set) => ({
    observedVersion: "",
    updateAvailable: false,
    recordVersion: (version) => {
      if (!version) return;
      set((state) => {
        if (!state.observedVersion) {
          return { observedVersion: version };
        }
        if (state.observedVersion !== version && !state.updateAvailable) {
          return { updateAvailable: true };
        }
        return state;
      });
    },
  })),
);

export function subscribeToUIVersion(listener: () => void): () => void {
  return uiVersionStore.subscribe(
    (state) => state.updateAvailable,
    () => listener(),
  );
}

export function hasUIUpdate(): boolean {
  return uiVersionStore.getState().updateAvailable;
}

function recordUIVersion(version: string | null) {
  uiVersionStore.getState().recordVersion(version);
}

let sessionRefreshInFlight: Promise<void> | null = null;

async function refreshOperatorSessionOnce(baseURL?: string): Promise<void> {
  if (!sessionRefreshInFlight) {
    sessionRefreshInFlight = fetch(resolveDeskUrl("/", baseURL), {
      method: "GET",
      credentials: "same-origin",
      cache: "no-store",
    })
      .then(() => undefined)
      .catch(() => undefined)
      .finally(() => {
        sessionRefreshInFlight = null;
      });
  }
  await sessionRefreshInFlight;
}

function canReplayBody(body: BodyInit | null | undefined): boolean {
  if (body == null) return true;
  return !(typeof ReadableStream !== "undefined" && body instanceof ReadableStream);
}

function shouldAutoJsonContentType(body: BodyInit | null | undefined): boolean {
  if (body == null) return false;
  if (typeof FormData !== "undefined" && body instanceof FormData) return false;
  if (typeof Blob !== "undefined" && body instanceof Blob) return false;
  if (typeof URLSearchParams !== "undefined" && body instanceof URLSearchParams) {
    return false;
  }
  if (typeof ArrayBuffer !== "undefined" && (body instanceof ArrayBuffer || ArrayBuffer.isView(body))) {
    return false;
  }
  return true;
}

async function parseErrorResponse(response: Response): Promise<{
  title?: string;
  detail?: string;
  message: string;
}> {
  let title: string | undefined;
  let detail: string | undefined;
  let message = response.statusText || `HTTP ${response.status}`;
  try {
    const payload = (await response.json()) as {
      title?: string;
      detail?: string;
      error?: string;
    };
    title = payload.title;
    detail = payload.detail;
    message = payload.detail || payload.error || payload.title || message;
  } catch {
    const text = await response.text().catch(() => "");
    if (text.trim()) message = text.trim();
  }
  return { title, detail, message };
}

async function requestDesk<T>(
  url: string,
  options: DeskRequestInit | undefined,
  read: (response: Response) => Promise<T>,
): Promise<T> {
  const { baseURL, ...fetchOptions } = options ?? {};
  const resolvedUrl = resolveDeskUrl(url, baseURL);
  const headers = new Headers(fetchOptions.headers);
  headers.set("X-VRN-Desk", "1");
  const token = getSessionAuthToken();
  if (token && !headers.has("Authorization")) {
    headers.set("Authorization", `Bearer ${token}`);
  }
  if (shouldAutoJsonContentType(fetchOptions.body) && !headers.has("Content-Type")) {
    headers.set("Content-Type", "application/json");
  }

  const method = (fetchOptions.method ?? "GET").toUpperCase();
  const safeRead = (method === "GET" || method === "HEAD") &&
    fetchOptions.body == null && isApiDeskPath(resolvedUrl);
  const canRetryRead = () => safeRead && resolveDeskUrl(url, baseURL) === resolvedUrl &&
    token === getSessionAuthToken();
  const init = { ...fetchOptions, headers };
  let refreshed = false;
  return withDeskRecovery(async () => {
    let response = await fetch(resolvedUrl, init);
    if (
      response.status === 403 &&
      !refreshed &&
      !isRemoteServerMode() &&
      isApiDeskPath(resolvedUrl) &&
      canReplayBody(fetchOptions.body)
    ) {
      refreshed = true;
      await refreshOperatorSessionOnce(baseURL);
      response = await fetch(resolvedUrl, init);
    }
    await validateDeskResponse(response, resolvedUrl);
    return read(response);
  }, canRetryRead, fetchOptions.signal);
}

async function validateDeskResponse(response: Response, resolvedUrl: string): Promise<void> {
  recordUIVersion(response.headers.get("X-VRN-UI-Version"));

  if (response.status === 401) {
    const parsed = await parseErrorResponse(response);
    notifyAuthRequired({
      status: 401,
      url: resolvedUrl,
      detail: parsed.detail || parsed.message,
    });
    throw new DeskApiError(401, parsed.message, parsed.title, parsed.detail);
  }

  if (!response.ok) {
    const parsed = await parseErrorResponse(response);
    throw new DeskApiError(response.status, parsed.message, parsed.title, parsed.detail);
  }

  if (isAuthRequired() && isApiDeskPath(resolvedUrl)) {
    clearAuthRequired();
  }
}

export function deskFetchResponse(
  url: string,
  options?: DeskRequestInit,
): Promise<Response> {
  return requestDesk(url, options, async (response) => response);
}

export function deskFetchText(
  url: string,
  options?: DeskRequestInit,
): Promise<{ text: string; contentType: string }> {
  return requestDesk(url, options, async (response) => ({
    text: await response.text(),
    contentType: response.headers.get("content-type") ?? "",
  }));
}

export function deskFetch<T>(
  url: string,
  options?: DeskRequestInit,
): Promise<T> {
  return requestDesk(url, options, async (response) => {
    if (response.status === 204) return undefined as T;
    const text = await response.text();
    return text ? JSON.parse(text) as T : undefined as T;
  });
}

export default deskFetch;
