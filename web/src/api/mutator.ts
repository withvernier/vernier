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

let observedUIVersion = "";
const uiVersionListeners = new Set<() => void>();

export function subscribeToUIVersion(listener: () => void): () => void {
  uiVersionListeners.add(listener);
  return () => uiVersionListeners.delete(listener);
}

let uiUpdateAvailable = false;

export function hasUIUpdate(): boolean {
  return uiUpdateAvailable;
}

function recordUIVersion(version: string | null) {
  if (!version) return;
  if (!observedUIVersion) {
    observedUIVersion = version;
    return;
  }
  if (observedUIVersion !== version && !uiUpdateAvailable) {
    uiUpdateAvailable = true;
    uiVersionListeners.forEach((fn) => fn());
  }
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

export async function deskFetchResponse(
  url: string,
  options?: DeskRequestInit,
): Promise<Response> {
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

  let response = await fetch(resolvedUrl, {
    ...fetchOptions,
    headers,
  });

  if (
    response.status === 403 &&
    !isRemoteServerMode() &&
    isApiDeskPath(resolvedUrl) &&
    canReplayBody(fetchOptions.body)
  ) {
    await refreshOperatorSessionOnce(baseURL);
    response = await fetch(resolvedUrl, {
      ...fetchOptions,
      headers,
    });
  }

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

  return response;
}

export async function deskFetchText(
  url: string,
  options?: DeskRequestInit,
): Promise<{ text: string; contentType: string }> {
  const response = await deskFetchResponse(url, options);
  const text = await response.text();
  return { text, contentType: response.headers.get("content-type") ?? "" };
}

export async function deskFetch<T>(
  url: string,
  options?: DeskRequestInit,
): Promise<T> {
  const response = await deskFetchResponse(url, options);

  if (response.status === 204) {
    return undefined as T;
  }

  const text = await response.text();
  if (!text) return undefined as T;
  return JSON.parse(text) as T;
}

export default deskFetch;
