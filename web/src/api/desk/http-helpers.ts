import {
  DeskApiError,
  deskFetch as fetchDeskJson,
  deskFetchResponse as fetchDeskResponse,
  type DeskRequestInit,
} from "@/api/mutator";
import { buildDeskUrl, type DeskQuery } from "./url-helpers";

export { buildDeskUrl, readAuthErrorDetail } from "./url-helpers";

type JsonRequestInit = Omit<DeskRequestInit, "body"> & {
  json?: unknown;
  query?: DeskQuery;
};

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
