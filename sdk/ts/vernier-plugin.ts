/**
 * Zero-dependency TypeScript SDK for out-of-process Vernier plugins (Bun & Node).
 *
 * Wire-level parity with Go's pkg/pluginapi:
 * - Bounded NDJSON JSON-RPC 2.0 framing over stdio/streams
 * - Manifest v1 --manifest probe flag helper
 * - fd:3 secret injection reader (VRN_SECRETS_FD=3)
 * - Lifecycle enforcement: plugin/manifest, plugin/initialize, plugin/health,
 *   plugin/shutdown, plugin/cancel, and custom capability handlers
 */

import * as fs from "node:fs";
import type { Readable, Writable } from "node:stream";

export const JSONRPC_VERSION = "2.0";
export const PROTOCOL_VERSION = 1;
export const DEFAULT_MAX_FRAME_BYTES = 4 * 1024 * 1024;
export const MAX_SECRETS_FD3_BYTES = 64 * 1024;

export const METHOD_MANIFEST = "plugin/manifest";
export const METHOD_INITIALIZE = "plugin/initialize";
export const METHOD_HEALTH = "plugin/health";
export const METHOD_SHUTDOWN = "plugin/shutdown";
export const METHOD_CANCEL = "plugin/cancel";

export const ERR_PARSE = -32700;
export const ERR_INVALID_REQUEST = -32600;
export const ERR_METHOD_NOT_FOUND = -32601;
export const ERR_INVALID_PARAMS = -32602;
export const ERR_INTERNAL = -32603;

export const ERR_NOT_INITIALIZED = -32002;
export const ERR_CAPABILITY_DENIED = -32004;
export const ERR_TIMEOUT = -32005;
export const ERR_UNAVAILABLE = -32006;
export const ERR_PAYLOAD_TOO_LARGE = -32007;

export const HEALTH_OK = "ok";
export const HEALTH_DEGRADED = "degraded";
export const HEALTH_UNHEALTHY = "unhealthy";

export type JsonRpcId = string | number | null;

export interface PluginManifest {
  manifest_version: number;
  id: string;
  name: string;
  version: string;
  description?: string;
  capabilities: string[];
  permissions?: {
    network?: string[];
    file_access?: string[];
    secrets?: string[];
  };
  config_schema?: {
    fields?: Array<Record<string, unknown>>;
  };
  min_protocol?: number;
  max_protocol?: number;
}

export interface JsonRpcErrorObject {
  code: number;
  message: string;
  data?: unknown;
}

export interface JsonRpcResponse {
  jsonrpc: "2.0";
  id: JsonRpcId;
  result?: unknown;
  error?: JsonRpcErrorObject;
}

export interface InitContext {
  config: Record<string, unknown>;
  secrets: Record<string, string>;
  workspace_dir: string;
  temp_dir: string;
  host_info?: { name: string; version?: string } | null;
}

export interface HealthResult {
  status: string;
  message?: string;
  details?: Record<string, unknown>;
}

export type HandlerFn = (params: Record<string, unknown>) => unknown | Promise<unknown>;

export interface HandleFrameOutcome {
  response: JsonRpcResponse | null;
  stop: boolean;
}

export class RPCError extends Error {
  readonly code: number;
  readonly data?: unknown;

  constructor(code: number, message: string, data?: unknown) {
    super(message);
    this.name = "RPCError";
    this.code = code;
    this.data = data;
  }

  toObject(): JsonRpcErrorObject {
    return this.data !== undefined
      ? { code: this.code, message: this.message, data: this.data }
      : { code: this.code, message: this.message };
  }
}

export function readSecretsFD3(
  fd = 3,
  env: Record<string, string | undefined> = process.env,
  maxBytes = MAX_SECRETS_FD3_BYTES,
): Record<string, string> {
  if ((env.VRN_SECRETS_FD ?? "").trim() !== String(fd)) {
    return {};
  }
  const limit = maxBytes > 0 ? maxBytes : MAX_SECRETS_FD3_BYTES;
  const chunks: Buffer[] = [];
  let total = 0;
  try {
    const buf = Buffer.allocUnsafe(4096);
    while (true) {
      const n = fs.readSync(fd, buf, 0, Math.min(buf.length, limit + 1 - total), null);
      if (n <= 0) break;
      total += n;
      if (total > limit) {
        throw new Error(`fd:${fd} secrets payload exceeds ${limit} bytes`);
      }
      chunks.push(Buffer.from(buf.subarray(0, n)));
    }
  } finally {
    try {
      fs.closeSync(fd);
    } catch {
      // Ignore already-closed fd.
    }
  }
  const raw = Buffer.concat(chunks).toString("utf8").trim();
  if (!raw) return {};
  const parsed: unknown = JSON.parse(raw);
  if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
    throw new Error("fd:3 secrets payload must be a JSON object");
  }
  const out: Record<string, string> = {};
  for (const [k, v] of Object.entries(parsed as Record<string, unknown>)) {
    if (typeof v !== "string") {
      throw new Error("fd:3 secrets payload values must be strings");
    }
    out[k] = v;
  }
  return out;
}

export function maybeHandleManifestFlag(
  argv: readonly string[],
  manifest: PluginManifest,
  options?: { write?: (chunk: string) => void; exit?: (code: number) => void },
): boolean {
  if (!argv.includes("--manifest")) {
    return false;
  }
  const write = options?.write ?? ((chunk: string) => process.stdout.write(chunk));
  write(JSON.stringify(manifest, null, 2) + "\n");
  if (options?.exit) {
    options.exit(0);
  } else {
    process.exitCode = 0;
  }
  return true;
}

function isValidRpcId(value: unknown): value is JsonRpcId {
  return value === null || typeof value === "string" || (typeof value === "number" && Number.isFinite(value));
}

function makeErrorResponse(id: unknown, code: number, message: string, data?: unknown): JsonRpcResponse {
  return {
    jsonrpc: JSONRPC_VERSION,
    id: isValidRpcId(id) ? id : null,
    error: new RPCError(code, message, data).toObject(),
  };
}

function makeResultResponse(id: unknown, result: unknown): JsonRpcResponse {
  return {
    jsonrpc: JSONRPC_VERSION,
    id: isValidRpcId(id) ? id : null,
    result,
  };
}

export class PluginServer {
  readonly manifest: PluginManifest;
  readonly maxFrameBytes: number;

  private readonly handlers = new Map<string, HandlerFn>();
  private initHook?: (ctx: InitContext) => void | Promise<void>;
  private healthHook?: () => HealthResult | Promise<HealthResult>;
  private shutdownHook?: () => void | Promise<void>;
  private initialized = false;
  private shuttingDown = false;
  private readonly cancelledIds = new Set<string>();

  constructor(manifest: PluginManifest, maxFrameBytes: number | { maxFrameBytes?: number } = DEFAULT_MAX_FRAME_BYTES) {
    if (!manifest || typeof manifest !== "object" || !manifest.id) {
      throw new Error("manifest must be an object with a non-empty 'id'");
    }
    const limit = typeof maxFrameBytes === "number" ? maxFrameBytes : (maxFrameBytes?.maxFrameBytes ?? DEFAULT_MAX_FRAME_BYTES);
    this.manifest = { ...manifest };
    this.maxFrameBytes = limit > 0 ? limit : DEFAULT_MAX_FRAME_BYTES;
  }

  handle(method: string, fn: HandlerFn): this {
    const trimmed = method.trim();
    if (!trimmed || /[\r\n\0]/.test(trimmed)) {
      throw new Error("method name must be non-empty");
    }
    if (trimmed.startsWith("plugin/")) {
      throw new Error(`method "${trimmed}" is reserved for plugin lifecycle`);
    }
    this.handlers.set(trimmed, fn);
    return this;
  }

  onInitialize(fn: (ctx: InitContext) => void | Promise<void>): this {
    this.initHook = fn;
    return this;
  }

  onHealth(fn: () => HealthResult | Promise<HealthResult>): this {
    this.healthHook = fn;
    return this;
  }

  onShutdown(fn: () => void | Promise<void>): this {
    this.shutdownHook = fn;
    return this;
  }

  async handleFrame(line: string): Promise<HandleFrameOutcome> {
    if (Buffer.byteLength(line, "utf8") > this.maxFrameBytes) {
      return {
        response: makeErrorResponse(null, ERR_PAYLOAD_TOO_LARGE, `frame exceeds max size (${this.maxFrameBytes} bytes)`),
        stop: false,
      };
    }
    let parsed: unknown;
    try {
      parsed = JSON.parse(line);
    } catch (err) {
      return {
        response: makeErrorResponse(null, ERR_PARSE, `parse json: ${err instanceof Error ? err.message : String(err)}`),
        stop: false,
      };
    }
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
      return { response: makeErrorResponse(null, ERR_INVALID_REQUEST, "request must be a JSON object"), stop: false };
    }

    const msg = parsed as Record<string, unknown>;
    const isNotification = !Object.prototype.hasOwnProperty.call(msg, "id");
    const reqId = msg.id;

    if (msg.jsonrpc !== JSONRPC_VERSION) {
      return {
        response: isNotification ? null : makeErrorResponse(reqId, ERR_INVALID_REQUEST, 'jsonrpc must be "2.0"'),
        stop: false,
      };
    }
    const method = msg.method;
    if (typeof method !== "string" || !method.trim() || /[\r\n\0]/.test(method)) {
      return {
        response: isNotification ? null : makeErrorResponse(reqId, ERR_INVALID_REQUEST, "method must be a non-empty string"),
        stop: false,
      };
    }
    if (!isNotification && !isValidRpcId(reqId)) {
      return { response: makeErrorResponse(null, ERR_INVALID_REQUEST, "id must be a string, number, or null"), stop: false };
    }

    return this.dispatch(method, msg.params, reqId, isNotification);
  }

  private async dispatch(
    method: string,
    params: unknown,
    reqId: unknown,
    isNotification: boolean,
  ): Promise<HandleFrameOutcome> {
    if (method === METHOD_CANCEL) {
      if (params && typeof params === "object" && !Array.isArray(params)) {
        const targetId = (params as Record<string, unknown>).id;
        if (targetId !== undefined && targetId !== null) {
          this.cancelledIds.add(JSON.stringify(targetId));
        }
      }
      return { response: null, stop: false };
    }

    const stop = method === METHOD_SHUTDOWN;
    try {
      let result: unknown;
      if (method === METHOD_SHUTDOWN) {
        result = await this.handleShutdown();
      } else if (method === METHOD_MANIFEST) {
        result = this.manifest;
      } else if (method === METHOD_INITIALIZE) {
        result = await this.handleInitialize(params);
      } else if (method === METHOD_HEALTH) {
        result = await this.handleHealth();
      } else {
        result = await this.invokeCustom(method, params);
      }
      const response = isNotification ? null : makeResultResponse(reqId, result);
      return { response: this.boundResponse(response, reqId), stop };
    } catch (err) {
      if (isNotification) {
        return { response: null, stop };
      }
      if (err instanceof RPCError) {
        return { response: makeErrorResponse(reqId, err.code, err.message, err.data), stop };
      }
      return {
        response: makeErrorResponse(reqId, ERR_INTERNAL, err instanceof Error ? err.message : String(err)),
        stop,
      };
    }
  }

  private async handleInitialize(params: unknown): Promise<{ protocol_version: number; manifest: PluginManifest }> {
    if (this.initialized) {
      throw new RPCError(ERR_INVALID_REQUEST, "plugin already initialized");
    }
    const raw = params == null ? {} : params;
    if (typeof raw !== "object" || Array.isArray(raw)) {
      throw new RPCError(ERR_INVALID_PARAMS, "initialize params must be an object");
    }
    const p = raw as Record<string, unknown>;
    if (p.protocol_version !== PROTOCOL_VERSION) {
      throw new RPCError(
        ERR_INVALID_PARAMS,
        `unsupported protocol_version ${String(p.protocol_version)} (want ${PROTOCOL_VERSION})`,
      );
    }
    if (typeof p.plugin_id === "string" && p.plugin_id !== "" && p.plugin_id !== this.manifest.id) {
      throw new RPCError(ERR_INVALID_PARAMS, `plugin_id mismatch: got "${p.plugin_id}", want "${this.manifest.id}"`);
    }
    const initCtx: InitContext = {
      config: (p.config && typeof p.config === "object" && !Array.isArray(p.config) ? p.config : {}) as Record<string, unknown>,
      secrets: (p.secrets && typeof p.secrets === "object" && !Array.isArray(p.secrets) ? p.secrets : {}) as Record<string, string>,
      workspace_dir: typeof p.workspace_dir === "string" ? p.workspace_dir : "",
      temp_dir: typeof p.temp_dir === "string" ? p.temp_dir : "",
      host_info: (p.host_info as InitContext["host_info"]) ?? null,
    };
    if (this.initHook) {
      await this.initHook(initCtx);
    }
    this.initialized = true;
    return { protocol_version: PROTOCOL_VERSION, manifest: this.manifest };
  }

  private async handleHealth(): Promise<HealthResult> {
    if (!this.healthHook) {
      return { status: HEALTH_OK };
    }
    const res = await this.healthHook();
    return { ...res, status: res?.status?.trim() ? res.status : HEALTH_OK };
  }

  private async handleShutdown(): Promise<{ ok: boolean }> {
    const already = this.shuttingDown;
    this.shuttingDown = true;
    if (!already && this.shutdownHook) {
      await this.shutdownHook();
    }
    return { ok: true };
  }

  private async invokeCustom(method: string, params: unknown): Promise<unknown> {
    if (!this.initialized) {
      throw new RPCError(ERR_NOT_INITIALIZED, "plugin not initialized");
    }
    const fn = this.handlers.get(method);
    if (!fn) {
      throw new RPCError(ERR_METHOD_NOT_FOUND, `method "${method}" not found`);
    }
    const arg = params && typeof params === "object" && !Array.isArray(params) ? (params as Record<string, unknown>) : {};
    return await fn(arg);
  }

  private boundResponse(resp: JsonRpcResponse | null, reqId: unknown): JsonRpcResponse | null {
    if (!resp) return null;
    const raw = JSON.stringify(resp);
    if (Buffer.byteLength(raw, "utf8") > this.maxFrameBytes) {
      return makeErrorResponse(reqId, ERR_PAYLOAD_TOO_LARGE, `outbound frame exceeds max size (${this.maxFrameBytes} bytes)`);
    }
    return resp;
  }

  async serveStreams(input: Readable, output: Writable): Promise<void> {
    let chunks: Buffer[] = [];
    let bufferedBytes = 0;
    let oversized = false;
    let stopped = false;

    const processLine = async (lineBuf: Buffer | null, isOversized: boolean): Promise<boolean> => {
      if (isOversized) {
        const errResp = makeErrorResponse(null, ERR_PAYLOAD_TOO_LARGE, `frame exceeds max size (${this.maxFrameBytes} bytes)`);
        output.write(JSON.stringify(errResp) + "\n");
        return false;
      }
      if (!lineBuf) return false;
      const line = lineBuf.toString("utf8").replace(/\r$/, "").trim();
      if (!line) return false;
      const outcome = await this.handleFrame(line);
      if (outcome.response) {
        output.write(JSON.stringify(outcome.response) + "\n");
      }
      return outcome.stop;
    };

    for await (const rawChunk of input) {
      const buf = Buffer.isBuffer(rawChunk) ? rawChunk : Buffer.from(String(rawChunk), "utf8");
      let start = 0;
      while (start < buf.length) {
        const nl = buf.indexOf(0x0a, start);
        if (nl === -1) {
          const tail = buf.subarray(start);
          if (!oversized) {
            if (bufferedBytes + tail.length > this.maxFrameBytes + 1) {
              oversized = true;
              chunks = [];
              bufferedBytes = 0;
            } else {
              chunks.push(tail);
              bufferedBytes += tail.length;
            }
          }
          break;
        }
        const seg = buf.subarray(start, nl);
        start = nl + 1;
        let lineBuf: Buffer | null = null;
        if (!oversized) {
          if (bufferedBytes + seg.length > this.maxFrameBytes + 1) {
            oversized = true;
          } else {
            chunks.push(seg);
            lineBuf = Buffer.concat(chunks);
            if (lineBuf.length > 0 && lineBuf[lineBuf.length - 1] === 0x0d) {
              lineBuf = lineBuf.subarray(0, lineBuf.length - 1);
            }
            if (lineBuf.length > this.maxFrameBytes) {
              oversized = true;
              lineBuf = null;
            }
          }
        }
        const wasOversized = oversized;
        chunks = [];
        bufferedBytes = 0;
        oversized = false;
        if (await processLine(lineBuf, wasOversized)) {
          stopped = true;
          break;
        }
      }
      if (stopped) break;
    }

    if (!stopped && (oversized || bufferedBytes > 0)) {
      const finalBuf = oversized ? null : Buffer.concat(chunks);
      const finalOversized = oversized || (finalBuf !== null && finalBuf.length > this.maxFrameBytes);
      await processLine(finalOversized ? null : finalBuf, finalOversized);
    }
  }

  async serveStdio(): Promise<void> {
    await this.serveStreams(process.stdin, process.stdout);
  }
}
