import { describe, expect, test } from "bun:test";
import { PassThrough } from "node:stream";
import {
  ERR_INTERNAL,
  ERR_METHOD_NOT_FOUND,
  ERR_NOT_INITIALIZED,
  ERR_PARSE,
  ERR_PAYLOAD_TOO_LARGE,
  PluginServer,
  maybeHandleManifestFlag,
  readSecretsFD3,
  type PluginManifest,
} from "./vernier-plugin";

const SAMPLE_MANIFEST: PluginManifest = {
  manifest_version: 1,
  id: "acme.ts-echo",
  name: "Acme TS Echo",
  version: "0.1.0",
  capabilities: ["demo.echo"],
  min_protocol: 1,
  max_protocol: 1,
};

function collectOutput(stream: PassThrough): () => Array<Record<string, unknown>> {
  let buf = "";
  stream.on("data", (chunk) => {
    buf += chunk.toString("utf8");
  });
  return () =>
    buf
      .split("\n")
      .map((line) => line.trim())
      .filter(Boolean)
      .map((line) => JSON.parse(line) as Record<string, unknown>);
}

describe("PluginServer (TypeScript SDK)", () => {
  test("full NDJSON round-trip lifecycle and custom method dispatch", async () => {
    const server = new PluginServer(SAMPLE_MANIFEST);
    let initConfig: Record<string, unknown> = {};
    let shutdownCalled = false;

    server
      .onInitialize((ctx) => {
        initConfig = ctx.config;
      })
      .onHealth(() => ({ status: "ok", details: { engine: "bun" } }))
      .onShutdown(() => {
        shutdownCalled = true;
      })
      .handle("demo/echo", (params) => ({ echo: params.text ?? "" }))
      .handle("demo/fail", () => {
        throw new Error("handler boom");
      });

    const input = new PassThrough();
    const output = new PassThrough();
    const getResponses = collectOutput(output);

    const serving = server.serveStreams(input, output);
    const frames = [
      JSON.stringify({ jsonrpc: "2.0", id: 1, method: "demo/echo", params: { text: "before-init" } }),
      JSON.stringify({
        jsonrpc: "2.0",
        id: 2,
        method: "plugin/initialize",
        params: { protocol_version: 1, plugin_id: "acme.ts-echo", config: { retries: 2 } },
      }),
      JSON.stringify({ jsonrpc: "2.0", id: 3, method: "plugin/health" }),
      JSON.stringify({ jsonrpc: "2.0", id: 4, method: "demo/echo", params: { text: "hello" } }),
      JSON.stringify({ jsonrpc: "2.0", id: 5, method: "demo/missing" }),
      JSON.stringify({ jsonrpc: "2.0", id: 6, method: "demo/fail" }),
      "{broken-json",
      JSON.stringify({ jsonrpc: "2.0", method: "plugin/cancel", params: { id: 4 } }),
      JSON.stringify({ jsonrpc: "2.0", id: 7, method: "plugin/shutdown" }),
      JSON.stringify({ jsonrpc: "2.0", id: 8, method: "plugin/health" }),
    ];
    input.end(frames.join("\n") + "\n");
    await serving;

    const responses = getResponses();
    expect(responses.length).toBe(8);

    // 1: pre-init -> -32002
    expect(responses[0].id).toBe(1);
    expect((responses[0].error as { code: number }).code).toBe(ERR_NOT_INITIALIZED);

    // 2: initialize
    expect(responses[1].id).toBe(2);
    expect((responses[1].result as { protocol_version: number }).protocol_version).toBe(1);
    expect(initConfig).toEqual({ retries: 2 });

    // 3: health
    expect(responses[2].id).toBe(3);
    expect(responses[2].result).toEqual({ status: "ok", details: { engine: "bun" } });

    // 4: custom method
    expect(responses[3].id).toBe(4);
    expect(responses[3].result).toEqual({ echo: "hello" });

    // 5: unknown method -> -32601
    expect(responses[4].id).toBe(5);
    expect((responses[4].error as { code: number }).code).toBe(ERR_METHOD_NOT_FOUND);

    // 6: internal error -> -32603
    expect(responses[5].id).toBe(6);
    expect((responses[5].error as { code: number }).code).toBe(ERR_INTERNAL);

    // 7: parse error -> -32700
    expect(responses[6].id).toBeNull();
    expect((responses[6].error as { code: number }).code).toBe(ERR_PARSE);

    // 8: shutdown -> ok: true and loop stops before frame id=8
    expect(responses[7].id).toBe(7);
    expect(responses[7].result).toEqual({ ok: true });
    expect(shutdownCalled).toBe(true);
  });

  test("frame size overflow returns payload-too-large error and recovers", async () => {
    const server = new PluginServer(SAMPLE_MANIFEST, 128);

    // Direct handleFrame check
    const oversizedLine = JSON.stringify({
      jsonrpc: "2.0",
      id: 1,
      method: "plugin/health",
      params: { pad: "x".repeat(300) },
    });
    const direct = await server.handleFrame(oversizedLine);
    expect(direct.stop).toBe(false);
    expect(direct.response?.error?.code).toBe(ERR_PAYLOAD_TOO_LARGE);

    // Stream loop check with recovery on next valid frame
    const input = new PassThrough();
    const output = new PassThrough();
    const getResponses = collectOutput(output);
    const serving = server.serveStreams(input, output);
    input.end(
      [
        oversizedLine,
        JSON.stringify({ jsonrpc: "2.0", id: 2, method: "plugin/health" }),
        JSON.stringify({ jsonrpc: "2.0", id: 3, method: "plugin/shutdown" }),
      ].join("\n") + "\n",
    );
    await serving;

    const responses = getResponses();
    expect(responses.length).toBe(3);
    expect(responses[0].id).toBeNull();
    expect((responses[0].error as { code: number }).code).toBe(ERR_PAYLOAD_TOO_LARGE);
    expect(responses[1].id).toBe(2);
    expect((responses[1].result as { status: string }).status).toBe("ok");
    expect(responses[2].id).toBe(3);
    expect(responses[2].result).toEqual({ ok: true });
  });

  test("maybeHandleManifestFlag prints canonical manifest JSON and exits 0", () => {
    let written = "";
    const exits: number[] = [];

    expect(
      maybeHandleManifestFlag(["bun", "plugin.ts"], SAMPLE_MANIFEST, {
        write: (s) => {
          written += s;
        },
        exit: (code) => exits.push(code),
      }),
    ).toBe(false);
    expect(written).toBe("");
    expect(exits).toEqual([]);

    expect(
      maybeHandleManifestFlag(["bun", "plugin.ts", "--manifest"], SAMPLE_MANIFEST, {
        write: (s) => {
          written += s;
        },
        exit: (code) => exits.push(code),
      }),
    ).toBe(true);
    expect(exits).toEqual([0]);
    expect(JSON.parse(written)).toEqual(SAMPLE_MANIFEST);
  });

  test("readSecretsFD3 returns empty object when VRN_SECRETS_FD is unset", () => {
    expect(readSecretsFD3(3, {})).toEqual({});
  });
});
