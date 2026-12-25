import { afterEach, describe, expect, it } from "bun:test";
import { DeskApiError } from "@/api/mutator";
import {
  createTaskHunkNote,
  deleteTaskHunkNote,
  getTaskHunkNotesQueryKey,
  isHunkNotesAccessDenied,
  listTaskHunkNotes,
  type OperatorHunkNote,
  promoteTaskHunkNote,
  updateTaskHunkNote,
} from "./hunk-notes";

const ORIGINAL_FETCH = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = ORIGINAL_FETCH;
});

function makeNoteFixture(overrides: Partial<OperatorHunkNote> = {}): OperatorHunkNote {
  return {
    id: 42,
    task_id: "task-uuid-1214",
    part: "R3",
    request_id: 3126,
    tree_sha: "a".repeat(40),
    repo: "vernier",
    file_path: "web/src/features/desk/sheets/diff-sheet.tsx",
    blob_oid: "b".repeat(40),
    hunk_header: "@@ -10,4 +10,8 @@ export function DiffSheet()",
    line_key: "web/src/features/desk/sheets/diff-sheet.tsx:12",
    author_id: "operator:local",
    body: "Проверить границу приватности перед promote",
    status: "active",
    confidentiality: "private",
    stale: false,
    created_at: "2026-12-26T00:10:00Z",
    updated_at: "2026-12-26T00:10:00Z",
    ...overrides,
  };
}

describe("hunk-notes API client", () => {
  it("builds deterministic query keys and lists private hunk notes with query filters", async () => {
    expect(getTaskHunkNotesQueryKey("VRN-1214", { part: "R3", status: "active" })).toEqual([
      "desk",
      "hunk-notes",
      "VRN-1214",
      { part: "R3", requestId: undefined, status: "active" },
    ]);

    const seen: { url: string; method?: string }[] = [];
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      seen.push({ url, method: init?.method });
      return new Response(
        JSON.stringify({
          task_id: "task-uuid-1214",
          confidentiality: "private",
          notes: [
            makeNoteFixture({ id: 10, stale: true, current_blob_oid: "c".repeat(40) }),
            makeNoteFixture({ id: 11, parent_note_id: 10, body: "Согласен, уточним при возврате" }),
          ],
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }) as unknown as typeof fetch;

    const resp = await listTaskHunkNotes("VRN-1214", {
      part: "R3",
      requestId: 3126,
      status: "active",
    });

    expect(seen).toHaveLength(1);
    expect(seen[0].method).toBe("GET");
    expect(seen[0].url).toContain("/api/tasks/VRN-1214/hunk-notes");
    expect(seen[0].url).toContain("part=R3");
    expect(seen[0].url).toContain("request_id=3126");
    expect(seen[0].url).toContain("status=active");
    expect(resp.confidentiality).toBe("private");
    expect(resp.notes).toHaveLength(2);
    expect(resp.notes[0].stale).toBe(true);
    expect(resp.notes[0].current_blob_oid).toBe("c".repeat(40));
    expect(resp.notes[1].parent_note_id).toBe(10);
  });

  it("normalizes null notes list from server to empty array", async () => {
    globalThis.fetch = (async () =>
      new Response(
        JSON.stringify({
          task_id: "task-uuid-1214",
          confidentiality: "private",
          notes: null,
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      )) as unknown as typeof fetch;

    const resp = await listTaskHunkNotes("VRN-1214");
    expect(resp.notes).toEqual([]);
  });

  it("creates root note and threaded reply via POST /api/tasks/{id}/hunk-notes", async () => {
    const payloads: Array<{ url: string; method?: string; body: unknown }> = [];
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      const body = init?.body ? JSON.parse(String(init.body)) : undefined;
      payloads.push({ url, method: init?.method, body });
      const isReply = Boolean(body?.parent_note_id);
      return new Response(
        JSON.stringify(
          makeNoteFixture({
            id: isReply ? 51 : 50,
            parent_note_id: isReply ? body.parent_note_id : undefined,
            body: body.body,
          }),
        ),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }) as unknown as typeof fetch;

    const root = await createTaskHunkNote("VRN-1214", {
      part: "R3",
      request_id: 3126,
      repo: "vernier",
      file_path: "web/src/features/desk/sheets/diff-sheet.tsx",
      blob_oid: "b".repeat(40),
      hunk_header: "@@ -10,4 +10,8 @@",
      body: "Проверить утечку в контекст агента",
    });
    expect(root.id).toBe(50);

    const reply = await createTaskHunkNote("VRN-1214", {
      parent_note_id: root.id,
      body: "Проверено: ACL закрыт для agent и viewer",
    });
    expect(reply.id).toBe(51);
    expect(reply.parent_note_id).toBe(50);

    expect(payloads).toHaveLength(2);
    expect(payloads[0].method).toBe("POST");
    expect(payloads[0].url).toContain("/api/tasks/VRN-1214/hunk-notes");
    expect(payloads[1].body).toEqual({
      parent_note_id: 50,
      body: "Проверено: ACL закрыт для agent и viewer",
    });
  });

  it("updates, deletes, and explicitly promotes a hunk note", async () => {
    const requests: Array<{ url: string; method?: string; body?: unknown }> = [];
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      const body = init?.body ? JSON.parse(String(init.body)) : undefined;
      requests.push({ url, method: init?.method, body });

      if (init?.method === "PATCH") {
        return new Response(
          JSON.stringify(makeNoteFixture({ id: 50, status: "resolved", body: "Обновлённый текст" })),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.endsWith("/promote")) {
        return new Response(
          JSON.stringify({
            note: makeNoteFixture({ id: 50, status: "promoted", promoted_comment_id: 777 }),
            promoted_comment_id: 777,
            request_id: 3126,
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      return new Response(JSON.stringify({ deleted: true, id: 50 }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;

    const updated = await updateTaskHunkNote("VRN-1214", 50, {
      body: "Обновлённый текст",
      status: "resolved",
    });
    expect(updated.status).toBe("resolved");
    expect(updated.body).toBe("Обновлённый текст");

    const promoted = await promoteTaskHunkNote("VRN-1214", 50, {
      request_id: 3126,
      line_number: 18,
      commit_sha: "1234567890abcdef",
      body: "Публичное замечание после promote",
    });
    expect(promoted.promoted_comment_id).toBe(777);
    expect(promoted.request_id).toBe(3126);
    expect(promoted.note.status).toBe("promoted");

    const deleted = await deleteTaskHunkNote("VRN-1214", 50);
    expect(deleted).toEqual({ deleted: true, id: 50 });

    expect(requests.map((r) => `${r.method} ${r.url.replace(/^https?:\/\/[^/]+/, "")}`)).toEqual([
      "PATCH /api/tasks/VRN-1214/hunk-notes/50",
      "POST /api/tasks/VRN-1214/hunk-notes/50/promote",
      "DELETE /api/tasks/VRN-1214/hunk-notes/50",
    ]);
  });

  it("identifies 401/403 access-denied responses fail-closed", () => {
    expect(isHunkNotesAccessDenied(new DeskApiError(403, "Forbidden"))).toBe(true);
    expect(isHunkNotesAccessDenied(new DeskApiError(401, "Unauthorized"))).toBe(true);
    expect(isHunkNotesAccessDenied(new DeskApiError(404, "Not Found"))).toBe(false);
    expect(isHunkNotesAccessDenied(new DeskApiError(500, "Server Error"))).toBe(false);
    expect(isHunkNotesAccessDenied(new Error("network"))).toBe(false);
  });
});
