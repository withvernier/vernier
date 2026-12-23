import {
  DeskApiError,
  deskFetch as fetchDeskJson,
  deskFetchResponse as fetchDeskResponse,
  type DeskRequestInit,
} from "@/api/mutator";

type DeskQuery = Record<string, string | number | boolean | undefined>;

type JsonRequestInit = Omit<DeskRequestInit, "body"> & {
  json?: unknown;
  query?: DeskQuery;
};

export function buildDeskUrl(
  path: string,
  { base, query }: { base?: string; query?: DeskQuery } = {},
): string {
  let url = path;
  if (base) {
    const absolutePath = path.startsWith("/") ? path : `/${path}`;
    url =
      absolutePath === base || absolutePath.startsWith(`${base}/`)
        ? absolutePath
        : `${base}${absolutePath}`;
  }
  if (!query) return url;

  const params = new URLSearchParams();
  for (const [key, value] of Object.entries(query)) {
    if (value !== undefined) params.set(key, String(value));
  }
  const suffix = params.toString();
  return suffix ? `${url}?${suffix}` : url;
}

export function deskFetch<T>(
  path: string,
  { json, query, ...options }: JsonRequestInit = {},
): Promise<T> {
  return fetchDeskJson<T>(buildDeskUrl(path, { query }), {
    credentials: "same-origin",
    ...options,
    ...(json === undefined ? {} : { body: JSON.stringify(json) }),
  });
}

export function deskFetchResponse(path: string, options?: DeskRequestInit): Promise<Response> {
  return fetchDeskResponse(path, { credentials: "same-origin", ...options });
}

export function getDeskApiError(error: unknown): DeskApiError | undefined {
  return error instanceof DeskApiError ? error : undefined;
}

export function errorWithFallback(error: unknown, fallback: string): Error {
  return error instanceof Error && error.message.trim() ? error : new Error(fallback);
}

export async function readAuthErrorDetail(
  response: Response,
  mode: "probe" | "exchange",
): Promise<string | undefined> {
  try {
    const { detail, error, title } = (await response.json()) as {
      detail?: string;
      error?: string;
      title?: string;
    };
    if (mode === "probe") return detail || error;
    const message = detail || error || title;
    return message ? message.trim() || undefined : undefined;
  } catch {
    if (mode === "probe") return undefined;
    const text = await response.text().catch(() => "");
    return text.trim() || undefined;
  }
}
