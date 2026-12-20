import { z } from "zod";
import { getBlob, postBlob } from "@/api/generated/desk";
import type { ActionResult, Command } from "@/api/generated/model";
import { makeCommand } from "./commands";

// Match Desk's Unicode rune limit, including non-BMP characters.
export const MAX_TASK_TITLE = 160;
export function taskTitleTooLong(title: string): boolean {
  return Array.from(title.trim()).length > MAX_TASK_TITLE;
}

export const MAX_FILES = 8;
export const MAX_FILE_BYTES = 10 * 1024 * 1024;
// POST accepts 100 KiB raw and 128 KiB JSON including base64 overhead.
const CHUNK = 90 * 1024;
const sha = z.string().regex(/^[0-9a-f]{64}$/);
const manifestSchema = z.object({
  kind: z.literal("vrn-file-v1"),
  name: z.string().min(1).max(1024).regex(/^[^/\\\p{Cc}]+$/u),
  type: z.string().max(128),
  size: z.number().int().min(0).max(MAX_FILE_BYTES),
  chunks: z.array(sha).max(Math.ceil(MAX_FILE_BYTES / CHUNK)),
}).refine(m => m.chunks.length === Math.ceil(m.size / CHUNK));

export function validTaskFiles(files: readonly unknown[]): files is readonly File[] {
  if (files.length > MAX_FILES) return false;
  let size = 0;
  for (const file of files) {
    if (!(file instanceof File) || !manifestSchema.shape.name.safeParse(file.name).success ||
        file.type.length > 128) return false;
    size += file.size;
  }
  return size <= MAX_FILE_BYTES;
}

async function store(bytes: Uint8Array): Promise<string> {
  let data = "";
  for (let i = 0; i < bytes.length; i += 8192) {
    data += String.fromCharCode(...bytes.subarray(i, i + 8192));
  }
  const result = await postBlob({ data_base64: btoa(data), media_type: "application/octet-stream" });
  if (result.size_bytes !== bytes.length) throw new Error("Invalid blob size");
  return sha.parse(result.sha256);
}

async function saveFile(file: File) {
  const chunks: string[] = [];
  for (let i = 0; i < file.size; i += CHUNK) {
    chunks.push(await store(new Uint8Array(await file.slice(i, i + CHUNK).arrayBuffer())));
  }
  const manifest = { kind: "vrn-file-v1", name: file.name, type: file.type, size: file.size, chunks };
  return store(new TextEncoder().encode(JSON.stringify(manifest)));
}

async function read(id: string, signal?: AbortSignal) {
  // Desk verifies the stored content against its digest on every GET.
  const blob = await getBlob(sha.parse(id), { signal });
  if (blob.sha256 !== id || blob.data_base64.length > CHUNK * 4 / 3) throw new Error("Invalid blob");
  const bytes = Uint8Array.from(atob(blob.data_base64), c => c.charCodeAt(0));
  if (bytes.length !== blob.size_bytes) throw new Error("Invalid blob size");
  return bytes;
}

export async function loadTaskFile(id: string, signal?: AbortSignal): Promise<File> {
  const json = new TextDecoder().decode(await read(id, signal));
  const manifest = manifestSchema.parse(JSON.parse(json));
  const parts: BlobPart[] = [];
  for (const digest of manifest.chunks) {
    const bytes = await read(digest, signal);
    const expected = Math.min(CHUNK, manifest.size - parts.length * CHUNK);
    if (bytes.length !== expected) throw new Error("Invalid file chunk");
    parts.push(bytes);
  }
  return new File(parts, manifest.name, { type: manifest.type });
}

export interface DraftSubmission {
  files: File[];
  taskId?: string;
  onCreated: (taskId: string) => void;
}

// Only the explicit submit path writes blobs. Never add a public zone reference.
// 'create' ignores Body, so save the draft in a letter linked to the returned task.
export async function submitTaskDraft(
  draft: DraftSubmission, title: string, body: string, repo: string, rev: number,
  send: (command: Command) => Promise<ActionResult>,
): Promise<string> {
  if (!title.trim() || taskTitleTooLong(title)) throw new Error("Invalid task title");
  if (!validTaskFiles(draft.files)) throw new Error("Invalid attachments");
  // Reserve space for the task ID and digest links before uploading any bytes.
  const textWithLinks = (ids: string[]) => [
    body, ...ids.map((id, i) => `[file ${i + 1}](#vrn-file-${id})`),
  ].filter(Boolean).join("\n\n");
  const letter = makeCommand({
    Action: "receive", Rev: rev, Title: title, Private: true,
    Body: textWithLinks(draft.files.map(() => "0".repeat(64))),
  });
  if (new TextEncoder().encode(JSON.stringify(letter)).length + 64 > 128 * 1024) {
    throw new Error("Message exceeds 128 KiB");
  }
  const ids: string[] = [];
  for (const file of draft.files) ids.push(await saveFile(file));
  const text = textWithLinks(ids);
  letter.Body = text;
  let task = draft.taskId;
  if (!task) {
    const created = await send(makeCommand({ Action: "create", Title: title, Repo: repo, Rev: rev }));
    task = created.task?.trim();
    if (!task) throw new Error("Missing task ID");
    draft.onCreated(task);
    if (text && !created.rev) throw new Error("Missing task revision");
    letter.Rev = created.rev ?? rev;
  }
  if (text) {
    const result = await send({ ...letter, Task: task });
    if (!result.letter) throw new Error("Missing letter ID");
  }
  return task;
}
