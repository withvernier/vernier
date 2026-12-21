import { expect, it } from "bun:test";
import { once } from "node:events";
import { createServer as createHTTPServer } from "node:http";
import type { AddressInfo } from "node:net";
import { createServer as createViteServer } from "vite";
import { createDeskProxy } from "../vite.config";

it("keeps both Vite proxy routes on the selected loopback port and preserves explicit authorization", async () => {
  const createDesk = (project: string) =>
    createHTTPServer((request, response) => {
      const { host, origin, authorization } = request.headers;
      response.end(JSON.stringify({
        project, host, origin, authorization, path: request.url, fetchSite: request.headers["sec-fetch-site"],
      }));
    }).listen(0, "127.0.0.1");

  const desks = [createDesk("first"), createDesk("second")];
  try {
    await Promise.all(desks.map((desk) => once(desk, "listening")));
    for (const [index, desk] of desks.entries()) {
      const { port } = desk.address() as AddressInfo;
      const target = `http://127.0.0.1:${port}`;
      const vite = await createViteServer({
        configFile: false,
        optimizeDeps: { noDiscovery: true, include: [] },
        server: {
          host: "127.0.0.1",
          port: 0,
          proxy: createDeskProxy(String(port), () => "synthetic-operator-token"),
        },
      });
      try {
        await vite.listen();
        const viteAddress = vite.httpServer?.address();
        if (!viteAddress || typeof viteAddress === "string") {
          throw new Error("Expected Vite HTTP server to listen on a TCP port");
        }
        const vitePort = viteAddress.port;
        for (const [path, authorization] of [
          ["/api/state", undefined],
          ["/files/123/report.pdf", "Bearer caller-token"],
        ] as const) {
          const response = await fetch(`http://127.0.0.1:${vitePort}${path}`, {
            headers: authorization ? { authorization } : {},
          });
          expect(response.status).toBe(200);
          expect(await response.json()).toEqual({
            project: index === 0 ? "first" : "second",
            host: `127.0.0.1:${port}`,
            origin: target,
            authorization: authorization ?? "Bearer synthetic-operator-token",
            path,
            fetchSite: "same-origin",
          });
        }
      } finally {
        await vite.close();
      }
    }
  } finally {
    await Promise.all(desks.map((desk) => new Promise<void>((resolve) => desk.close(() => resolve()))));
  }
});

it("uses the default loopback port only when VRN_PORT is absent and rejects malformed targets", () => {
  expect(createDeskProxy(undefined)["/api"]?.target).toBe("http://127.0.0.1:8791");
  for (const invalid of ["0", "65536", "1e2", "127.0.0.1:9456", "https://example.invalid"]) {
    expect(() => createDeskProxy(invalid)).toThrow("VRN_PORT");
  }
});
