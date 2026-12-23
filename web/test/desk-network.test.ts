import { afterEach, describe, expect, it } from "bun:test";
import { deskFetch, deskFetchResponse, deskFetchText, DeskApiError } from "@/api/mutator";
import { retryDeskQuery } from "@/api/desk/network";
import { shouldRetryDeskQuery } from "@/api/use-desk-data";
import { resetAuthSessionStateForTests, setDeskBaseUrl } from "@/api/desk/auth-session";
import { t } from "@/lib/i18n";

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
  resetAuthSessionStateForTests();
});

function intercept(send: (call: number) => Response | Promise<Response>) {
  const calls: string[] = [];
  globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    calls.push((init?.method ?? "GET") + " " + String(input));
    return send(calls.length);
  }) as typeof fetch;
  return calls;
}

async function rejection(promise: Promise<unknown>): Promise<Error> {
  try {
    await promise;
  } catch (error) {
    if (error instanceof Error) return error;
    throw error;
  }
  throw new Error("Expected the request to fail");
}

describe("Desk transport recovery", () => {
  it("recovers a WebKit load failure on the same project and resource", async () => {
    const calls = intercept((n) => {
      if (n === 1) throw new TypeError("Load failed");
      return Response.json({ rev: 9 });
    });
    const data = await deskFetch("/api/state", { baseURL: "/p/alpha" });
    expect(data).toEqual({ rev: 9 });
    expect(calls).toEqual(["GET /p/alpha/api/state", "GET /p/alpha/api/state"]);
  });

  it("recovers an interrupted read after headers without returning partial text", async () => {
    const calls = intercept((n) => {
      if (n > 1) return new Response("complete");
      return new Response(new ReadableStream({
        start(controller) { controller.error(new TypeError("Failed to fetch")); },
      }));
    });
    expect((await deskFetchText("/api/data")).text).toBe("complete");
    expect(calls).toHaveLength(2);
  });

  it("bounds the attempts, preserves the cause and prevents another retry cycle", async () => {
    const failure = new TypeError("Load failed");
    const calls = intercept(() => { throw failure; });
    const error = await rejection(deskFetchResponse("/api/state"));
    expect(error).toBeInstanceOf(Error);
    expect(error.message).toBe(t("header.fallbackTitle"));
    expect(error.cause).toBe(failure);
    expect(shouldRetryDeskQuery(0, error)).toBe(false);
    expect(retryDeskQuery(0, error)).toBe(false);
    expect(retryDeskQuery(2, new Error("other"))).toBe(true);
    expect(retryDeskQuery(3, new Error("other"))).toBe(false);
    expect(calls).toHaveLength(3);
  });

  it("does not resend writes on a lost response", async () => {
    const calls = intercept(() => { throw new TypeError("Load failed"); });
    for (const method of ["POST", "PUT", "PATCH", "DELETE"]) {
      const error = await rejection(deskFetch("/api/coordinator/chief/wake", { method }));
      expect(error.message).toBe(t("header.fallbackTitle"));
    }
    expect(calls).toHaveLength(4);
  });

  it("respects abort during backoff even if fetch rejected with Load failed", async () => {
    const controller = new AbortController();
    const calls = intercept(() => {
      setTimeout(() => controller.abort(), 5);
      throw new TypeError("Load failed");
    });
    const result = await deskFetch("/api/state", { signal: controller.signal }).catch((err) => err);
    expect(result).toBe(controller.signal.reason);
    expect(calls).toHaveLength(1);
  });

  it("never replays a read after a project switch", async () => {
    setDeskBaseUrl("/p/one");
    const calls = intercept(() => {
      setTimeout(() => setDeskBaseUrl("/p/two"), 5);
      throw new TypeError("Load failed");
    });
    const error = await rejection(deskFetch("/api/state"));
    expect(error.message).toBe(t("header.fallbackTitle"));
    expect(calls).toEqual(["GET /p/one/api/state"]);
  });

  it("does not replay a response whose write may already have completed", async () => {
    const calls = intercept(() => new Response(new ReadableStream({
      start(controller) { controller.error(new TypeError("Load failed")); },
    })));
    const error = await rejection(deskFetch("/api/action", { method: "POST", body: "{}" }));
    expect(error.message).toBe(t("header.fallbackTitle"));
    expect(calls).toHaveLength(1);
  });

  it("limits recovery to Desk API reads", async () => {
    const calls = intercept(() => { throw new TypeError("Load failed"); });
    await rejection(deskFetchResponse("/static/asset"));
    expect(calls).toHaveLength(1);
  });

  it("preserves HTTP, JSON, abort and unrelated programming errors", async () => {
    const programming = new TypeError("Invalid value");
    const abort = new DOMException("cancelled", "AbortError");
    const calls = intercept((n) => {
      if (n === 1) return new Response("{}", {status: 503});
      if (n === 2) return new Response("{");
      throw n === 3 ? abort : programming;
    });
    expect(await rejection(deskFetch("/api/state"))).toBeInstanceOf(DeskApiError);
    expect(await rejection(deskFetch("/api/state"))).toBeInstanceOf(SyntaxError);
    expect(await rejection(deskFetch("/api/state"))).toBe(abort);
    expect(await rejection(deskFetch("/api/state"))).toBe(programming);
    expect(calls).toHaveLength(4);
  });
});
