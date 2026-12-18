import { defineConfig } from "orval";

export default defineConfig({
  desk: {
    input: {
      target: "./openapi.json",
    },
    output: {
      mode: "split",
      target: "./src/api/generated/desk.ts",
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
          useQuery: true,
          useMutation: true,
          signal: true,
        },
      },
    },
  },
});
