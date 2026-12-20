import { deskFetch } from "@/api/mutator";

export interface HTTPGraphSource {
  file: string;
  line?: number;
  symbol?: string;
  response?: string;
  components?: string[];
}

export interface HTTPGraphCall {
  source: HTTPGraphSource;
  handler?: HTTPGraphSource;
  method: string;
  path: string;
  server: boolean;
}

export type HTTPGraphRouteStatus =
  | "code"
  | "matched"
  | "code_only"
  | "snapshot_only"
  | "client_only";

export interface HTTPGraphRoute {
  method: string;
  path: string;
  status: HTTPGraphRouteStatus;
  registrations: HTTPGraphCall[];
  clients: HTTPGraphSource[];
  tests: HTTPGraphSource[];
  scenarios: HTTPGraphSource[];
  snapshot: {
    index: number;
    method: string;
    path: string;
    autoHead?: boolean;
  }[];
}

export interface HTTPGraphReport {
  routes: HTTPGraphRoute[];
  dynamic: HTTPGraphCall[];
  snapshot?: string;
  warnings?: string[];
  coverage: {
    indexed_files: number;
    partial_parses: number;
    walk_incomplete: boolean;
    skipped_files: Record<string, number>;
  };
}

export async function getHTTPGraphReport(
  signal?: AbortSignal,
): Promise<HTTPGraphReport> {
  return deskFetch<HTTPGraphReport>("/api/graph/http", {
    signal,
    cache: "no-store",
  });
}
