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

async function refreshOperatorSessionOnce(): Promise<void> {
  if (!sessionRefreshInFlight) {
    sessionRefreshInFlight = fetch("/", {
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

async function deskFetchResponse(
  url: string,
  options?: RequestInit,
): Promise<Response> {
  const headers = new Headers(options?.headers);
  headers.set("X-VRN-Desk", "1");
  if (options?.body && !headers.has("Content-Type")) {
    headers.set("Content-Type", "application/json");
  }

  let response = await fetch(url, {
    ...options,
    headers,
  });

  if (
    response.status === 403 &&
    url.startsWith("/api/") &&
    canReplayBody(options?.body)
  ) {
    await refreshOperatorSessionOnce();
    response = await fetch(url, {
      ...options,
      headers,
    });
  }

  recordUIVersion(response.headers.get("X-VRN-UI-Version"));

  if (!response.ok) {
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
    throw new DeskApiError(response.status, message, title, detail);
  }

  return response;
}

export async function deskFetchText(
  url: string,
  options?: RequestInit,
): Promise<{ text: string; contentType: string }> {
  const response = await deskFetchResponse(url, options);
  const text = await response.text();
  return { text, contentType: response.headers.get("content-type") ?? "" };
}

export async function deskFetch<T>(
  url: string,
  options?: RequestInit,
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
