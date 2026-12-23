import { describe, expect, it } from "bun:test";
import { buildDeskUrl, readAuthErrorDetail } from "./url-helpers";

describe("buildDeskUrl", () => {
  it("prefixes relative paths and keeps paths already under the base", () => {
    const base = "/p/vernier";

    expect(buildDeskUrl("api/me", { base })).toBe("/p/vernier/api/me");
    expect(buildDeskUrl("/p/vernier/api/me", { base })).toBe("/p/vernier/api/me");
    expect(buildDeskUrl(base, { base })).toBe(base);
  });

  it("encodes query values and omits undefined entries", () => {
    expect(
      buildDeskUrl("/api/search", {
        query: { q: "desk & auth", offset: 0, archived: false, limit: undefined },
      }),
    ).toBe("/api/search?q=desk+%26+auth&offset=0&archived=false");
    expect(buildDeskUrl("/api/search", { query: { limit: undefined } })).toBe("/api/search");
  });
});

describe("readAuthErrorDetail", () => {
  it("returns the probe detail or error verbatim", async () => {
    const detail = Response.json({ detail: " Session expired ", error: "Unauthorized" });
    const error = Response.json({ error: "Unauthorized" });

    expect(await readAuthErrorDetail(detail, "probe")).toBe(" Session expired ");
    expect(await readAuthErrorDetail(error, "probe")).toBe("Unauthorized");
  });

  it("uses the title as a fallback in exchange mode and trims the message", async () => {
    const response = Response.json({ title: " Unauthorized " });

    expect(await readAuthErrorDetail(response.clone(), "probe")).toBeUndefined();
    expect(await readAuthErrorDetail(response, "exchange")).toBe("Unauthorized");
  });

  it("returns undefined for malformed JSON in probe mode", async () => {
    expect(await readAuthErrorDetail(new Response("Unauthorized"), "probe")).toBeUndefined();
  });
});
