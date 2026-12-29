import { readFileSync, writeFileSync } from "node:fs";
import { resolve } from "node:path";
import { defineConfig } from "orval";

const DESK_CLIENT_TARGET = "./src/api/generated/desk.ts";

// Keep v7-compatible untagged queryKey return types on get*QueryKey helpers
// while preserving DataTag typing on get*QueryOptions and use* hooks,
// and alias the OpenAPI `Record` model so it does not shadow TypeScript's
// built-in `Record<K, V>` utility type in generated helpers.
function postProcessDeskClient(): void {
  const filePath = resolve(import.meta.dirname, DESK_CLIENT_TARGET);
  const content = readFileSync(filePath, "utf8");
  const updated = content
    .replace(
      /^(\s*)return queryKey as DataTag<typeof queryKey, .*>;$/gm,
      "$1return queryKey;",
    )
    .replace(/^(\s*)Record,$/gm, "$1Record as ReviewArtifactRecord,")
    .replace(
      /\b(Promise|deskFetch)<Record(\[\])?>/g,
      "$1<ReviewArtifactRecord$2>",
    );
  if (updated !== content) {
    writeFileSync(filePath, updated, "utf8");
  }
}

export default defineConfig({
  desk: {
    input: {
      target: "./openapi.json",
    },
    output: {
      mode: "split",
      target: DESK_CLIENT_TARGET,
      schemas: "./src/api/generated/model",
      client: "react-query",
      httpClient: "fetch",
      clean: true,
      override: {
        mutator: {
          path: "./src/api/mutator.ts",
          name: "deskFetch",
        },
        fetch: {
          includeHttpResponseReturnType: false,
        },
        query: {
          signal: true,
        },
        operations: {
          "post-search": {
            contentType: {
              include: ["application/json"],
            },
          },
        },
      },
    },
    hooks: {
      afterAllFilesWrite: postProcessDeskClient,
    },
  },
});
