import { afterEach, expect, it } from "bun:test";
import type { Command } from "@/api/generated/model";
import { loadTaskFile, MAX_FILE_BYTES, submitTaskDraft, taskTitleTooLong, validTaskFiles } from "./task-files";

const original = globalThis.fetch;
afterEach(() => { globalThis.fetch = original; });

function mockStorage() {
  const blobs = new Map<string, string>();
  const requests: string[] = [];
  globalThis.fetch = (async (input, init) => {
    const url = String(input);
    requests.push(url);
    expect(new Headers(init?.headers).get("X-VRN-Desk")).toBe("1");
    if (init?.method === "POST") {
      expect(url).toBe("/api/blobs");
      const body = String(init.body);
      expect(body.length).toBeLessThan(128 * 1024);
      const data = JSON.parse(body).data_base64;
      const size_bytes = atob(data).length;
      expect(size_bytes).toBeLessThanOrEqual(90 * 1024);
      const sha256 = (blobs.size + 1).toString(16).padStart(64, "0");
      blobs.set(sha256, data);
      return Response.json({ sha256, size_bytes });
    }
    const sha256 = url.split("/").pop() ?? "";
    const data_base64 = blobs.get(sha256);
    if (!data_base64) return new Response(null, { status: 404 });
    return Response.json({ sha256, data_base64, size_bytes: atob(data_base64).length });
  }) as typeof fetch;
  return { blobs, requests };
}

it("enforces the aggregate byte and count limits before any upload", async () => {
  const { requests } = mockStorage();
  const file = new File(["a"], "note.txt");
  const max = new File([new Uint8Array(MAX_FILE_BYTES)], "large.bin");
  expect(validTaskFiles([max])).toBe(true);
  expect(validTaskFiles(Array(8).fill(file))).toBe(true);
  expect(validTaskFiles(Array(9).fill(file))).toBe(false);
  expect(validTaskFiles([{ name: "test", size: 2 }])).toBe(false);
  const draft = { files: [max, file], onCreated: () => {} };
  const error = await submitTaskDraft(draft, "title", "", "", 1, async () => ({ task: "" })).catch(e => e);
  expect(error.message).toBe("Invalid attachments");
  expect(requests).toHaveLength(0);
});

it("round trips binary chunks and empty files via opaque manifests and one private letter", async () => {
  const { blobs } = mockStorage();
  const bytes = Uint8Array.from({ length: 190 * 1024 }, (_, i) => i % 256);
  const files = [new File([bytes], "личное [1].png", { type: "image/png" }), new File([], "empty")];
  const sent: Command[] = [];
  let created = "";
  await submitTaskDraft({ files, onCreated: id => { created = id; } }, "Title", "Context", "repo", 41,
    async command => {
      sent.push(command);
      return { task: "task-id", rev: 45, letter: 3 };
    });
  expect(blobs.size).toBe(5);
  expect(created).toBe("task-id");
  expect(sent.map(c => c.Action)).toEqual(["create", "receive"]);
  expect(sent[0].Body).toBe("");
  expect(sent[1].Task).toBe(created);
  expect(sent[1].Rev).toBe(45);
  expect(sent[1].Private).toBe(true);
  expect(sent[1].Publish).toBe(false);
  expect(sent[1].Body).toMatch(/^Context\n\n\[file 1\]/);
  expect(sent[1].Body).not.toContain(files[0].name);
  const ids = [...sent[1].Body.matchAll(/#vrn-file-([a-f0-9]{64})/g)].map(m => m[1]);
  expect(ids).toHaveLength(2);
  const loaded = await loadTaskFile(ids[0]);
  expect(loaded.name).toBe(files[0].name);
  expect(loaded.type).toBe("image/png");
  expect(new Uint8Array(await loaded.arrayBuffer())).toEqual(bytes);
  expect((await loadTaskFile(ids[1])).size).toBe(0);
});

it("never creates on failed upload and never creates twice on a letter retry", async () => {
  globalThis.fetch = (async () => Response.json({}, { status: 500 })) as typeof fetch;
  const calls: string[] = [];
  let taskId = "";
  const draft = { files: [new File(["x"], "a.txt")], onCreated: (id: string) => { taskId = id; } };
  const send = async (c: Command) => {
    calls.push(c.Action);
    if (c.Action === "receive" && c.Rev === 2) throw new Error("conflict");
    return { task: "id", rev: 2, letter: 10 };
  };
  const attempt = (rev: number) => submitTaskDraft({ ...draft, taskId }, "title", "body", "", rev, send);
  expect(await attempt(1).catch(e => e.status)).toBe(500);
  expect(calls).toHaveLength(0);
  mockStorage();
  expect(await attempt(1).catch(e => e.message)).toBe("conflict");
  expect(await attempt(3)).toBe("id");
  expect(calls).toEqual(["create", "receive", "receive"]);
});

it("rejects malformed or oversized manifests before requesting any chunks", async () => {
  const { blobs, requests } = mockStorage();
  const id = "a".repeat(64);
  for (const data of [{ size: MAX_FILE_BYTES + 1 }, { chunks: ["../x"] }, { name: "../x" }, { size: 0 }]) {
    blobs.set(id, btoa(JSON.stringify({
      kind: "vrn-file-v1", name: "file", type: "", size: 1, chunks: [id], ...data,
    })));
    expect(await loadTaskFile(id).catch(() => null)).toBeNull();
  }
  expect(requests).toHaveLength(4);
});


it("rejects oversized titles and messages before storing files, counting Unicode code points", async () => {
  const { requests } = mockStorage();
  const draft = { files: [new File(["x"], "note.txt")], onCreated: () => {} };
  const submit = (title: string, body: string) =>
    submitTaskDraft(draft, title, body, "", 1, async () => { throw new Error("Unexpected command"); });
  const title = "🌍".repeat(160);
  expect(taskTitleTooLong(title)).toBe(false);
  expect(await submit(title + "x", "").catch(e => e.message)).toBe("Invalid task title");
  expect(await submit(title, "я".repeat(65536)).catch(e => e.message)).toContain("Message exceeds");
  expect(requests).toHaveLength(0);
});
