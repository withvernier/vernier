import { expect, test } from "bun:test";
import { fallbackPollMs, getLiveFallbackPollMs } from "../src/api/desk/sse";
test("prefer SSE and bound the local polling interval", () => {
  expect(getLiveFallbackPollMs("live", true)).toBe(false);
  for (const raw of [null, "", "999", "60001", "1e4", "Infinity"]) expect(fallbackPollMs(raw)).toBe(5000);
  for (const raw of ["1000", "2250", "60000"]) expect(fallbackPollMs(raw)).toBe(Number(raw));
});
