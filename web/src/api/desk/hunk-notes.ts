import {
  QueryClient,
  QueryClientContext,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import * as React from "react";
import { z } from "zod";
import {
  getGetReviewDetailQueryKey,
  getGetStateQueryKey,
  getGetTaskDetailQueryKey,
} from "@/api/generated/desk";
import { deskFetch, getDeskApiError } from "./http-helpers";

export const HUNK_NOTE_STATUSES = ["active", "resolved", "promoted"] as const;
export type HunkNoteStatus = (typeof HUNK_NOTE_STATUSES)[number];
export type EditableHunkNoteStatus = "active" | "resolved";

const optionalPositiveInt = z
  .number()
  .int()
  .positive()
  .nullable()
  .transform((v) => v ?? undefined)
  .optional();
const optionalString = z
  .string()
  .nullable()
  .transform((v) => v ?? undefined)
  .optional();

export const operatorHunkNoteSchema = z.object({
  id: z.number().int().positive(),
  parent_note_id: optionalPositiveInt,
  task_id: z.string(),
  part: z.string().default(""),
  request_id: optionalPositiveInt,
  live_snapshot_id: optionalPositiveInt,
  tree_sha: optionalString,
  repo: z.string().default(""),
  file_path: z.string(),
  blob_oid: optionalString,
  hunk_header: optionalString,
  hunk_fingerprint: optionalString,
  line_key: optionalString,
  author_id: z.string().default(""),
  body: z.string(),
  status: z.enum(HUNK_NOTE_STATUSES),
  promoted_comment_id: optionalPositiveInt,
  confidentiality: z.string().default("private"),
  stale: z.boolean().default(false),
  current_blob_oid: optionalString,
  latest_request_id: optionalPositiveInt,
  latest_tree_sha: optionalString,
  created_at: z.string(),
  updated_at: z.string(),
});

export type OperatorHunkNote = z.infer<typeof operatorHunkNoteSchema>;

export const operatorHunkNotesListResponseSchema = z.object({
  task_id: z.string(),
  confidentiality: z.string().default("private"),
  notes: z
    .array(operatorHunkNoteSchema)
    .nullable()
    .optional()
    .transform((items) => items ?? []),
});

export type OperatorHunkNotesListResponse = z.infer<
  typeof operatorHunkNotesListResponseSchema
>;

export const deleteOperatorHunkNoteResponseSchema = z.object({
  deleted: z.boolean(),
  id: z.number().int().positive(),
});

export type DeleteOperatorHunkNoteResponse = z.infer<
  typeof deleteOperatorHunkNoteResponseSchema
>;

export const promoteOperatorHunkNoteResponseSchema = z.object({
  note: operatorHunkNoteSchema,
  promoted_comment_id: z.number().int().positive(),
  request_id: z.number().int().positive(),
});

export type PromoteOperatorHunkNoteResponse = z.infer<
  typeof promoteOperatorHunkNoteResponseSchema
>;

export interface ListHunkNotesParams {
  part?: string;
  requestId?: number;
  status?: HunkNoteStatus;
}

export interface CreateOperatorHunkNoteInput {
  parent_note_id?: number;
  part?: string;
  request_id?: number;
  live_snapshot_id?: number;
  tree_sha?: string;
  repo?: string;
  file_path?: string;
  blob_oid?: string;
  hunk_header?: string;
  hunk_fingerprint?: string;
  line_key?: string;
  body: string;
}

export interface UpdateOperatorHunkNoteInput {
  body?: string;
  status?: EditableHunkNoteStatus;
}

export interface PromoteOperatorHunkNoteInput {
  request_id?: number;
  line_number?: number;
  line_key?: string;
  commit_sha?: string;
  body?: string;
}

const INERT_HUNK_NOTES_QUERY_CLIENT = new QueryClient({
  defaultOptions: {
    queries: {
      enabled: false,
      retry: false,
      staleTime: Number.POSITIVE_INFINITY,
    },
  },
});

function buildHunkNotesBasePath(taskRef: string): string {
  const clean = taskRef.trim();
  if (!clean) {
    throw new Error("Task reference is required for hunk notes.");
  }
  return `/api/tasks/${encodeURIComponent(clean)}/hunk-notes`;
}

export function getTaskHunkNotesQueryKey(
  taskRef: string | null | undefined,
  params?: ListHunkNotesParams,
) {
  const cleanRef = taskRef?.trim() ?? "";
  return [
    "desk",
    "hunk-notes",
    cleanRef,
    {
      part: params?.part?.trim() || undefined,
      requestId:
        typeof params?.requestId === "number" && params.requestId > 0
          ? params.requestId
          : undefined,
      status: params?.status || undefined,
    },
  ] as const;
}

export function isHunkNotesAccessDenied(error: unknown): boolean {
  const apiError = getDeskApiError(error);
  return apiError?.status === 403 || apiError?.status === 401;
}

export async function listTaskHunkNotes(
  taskRef: string,
  params?: ListHunkNotesParams,
  signal?: AbortSignal,
): Promise<OperatorHunkNotesListResponse> {
  const raw = await deskFetch<unknown>(buildHunkNotesBasePath(taskRef), {
    method: "GET",
    cache: "no-store",
    signal,
    query: {
      part: params?.part?.trim() || undefined,
      request_id:
        typeof params?.requestId === "number" && params.requestId > 0
          ? params.requestId
          : undefined,
      status: params?.status || undefined,
    },
  });
  return operatorHunkNotesListResponseSchema.parse(raw);
}

export async function createTaskHunkNote(
  taskRef: string,
  input: CreateOperatorHunkNoteInput,
): Promise<OperatorHunkNote> {
  const raw = await deskFetch<unknown>(buildHunkNotesBasePath(taskRef), {
    method: "POST",
    cache: "no-store",
    json: input,
  });
  return operatorHunkNoteSchema.parse(raw);
}

export async function updateTaskHunkNote(
  taskRef: string,
  noteId: number,
  input: UpdateOperatorHunkNoteInput,
): Promise<OperatorHunkNote> {
  const raw = await deskFetch<unknown>(
    `${buildHunkNotesBasePath(taskRef)}/${noteId}`,
    {
      method: "PATCH",
      cache: "no-store",
      json: input,
    },
  );
  return operatorHunkNoteSchema.parse(raw);
}

export async function deleteTaskHunkNote(
  taskRef: string,
  noteId: number,
): Promise<DeleteOperatorHunkNoteResponse> {
  const raw = await deskFetch<unknown>(
    `${buildHunkNotesBasePath(taskRef)}/${noteId}`,
    {
      method: "DELETE",
      cache: "no-store",
    },
  );
  return deleteOperatorHunkNoteResponseSchema.parse(raw);
}

export async function promoteTaskHunkNote(
  taskRef: string,
  noteId: number,
  input: PromoteOperatorHunkNoteInput = {},
): Promise<PromoteOperatorHunkNoteResponse> {
  const raw = await deskFetch<unknown>(
    `${buildHunkNotesBasePath(taskRef)}/${noteId}/promote`,
    {
      method: "POST",
      cache: "no-store",
      json: input,
    },
  );
  return promoteOperatorHunkNoteResponseSchema.parse(raw);
}

export function useTaskHunkNotes(
  taskRef: string | null | undefined,
  params?: ListHunkNotesParams,
  options?: { enabled?: boolean },
) {
  const contextClient = React.useContext(QueryClientContext);
  const queryClient = contextClient ?? INERT_HUNK_NOTES_QUERY_CLIENT;
  const cleanRef = taskRef?.trim() ?? "";
  const enabled = Boolean(
    contextClient && cleanRef && (options?.enabled ?? true),
  );

  return useQuery(
    {
      queryKey: getTaskHunkNotesQueryKey(cleanRef, params),
      queryFn: ({ signal }) => listTaskHunkNotes(cleanRef, params, signal),
      enabled,
      retry: false,
      staleTime: 15_000,
    },
    queryClient,
  );
}

export function useTaskHunkNoteMutations(taskRef: string | null | undefined) {
  const contextClient = React.useContext(QueryClientContext);
  const queryClient = contextClient ?? INERT_HUNK_NOTES_QUERY_CLIENT;
  const cleanRef = taskRef?.trim() ?? "";

  const invalidateNotes = React.useCallback(async () => {
    if (!contextClient || !cleanRef) return;
    await contextClient.invalidateQueries({
      queryKey: ["desk", "hunk-notes", cleanRef],
    });
  }, [contextClient, cleanRef]);

  const createNote = useMutation(
    {
      mutationFn: (input: CreateOperatorHunkNoteInput) =>
        createTaskHunkNote(cleanRef, input),
      onSuccess: invalidateNotes,
    },
    queryClient,
  );

  const updateNote = useMutation(
    {
      mutationFn: ({
        noteId,
        input,
      }: {
        noteId: number;
        input: UpdateOperatorHunkNoteInput;
      }) => updateTaskHunkNote(cleanRef, noteId, input),
      onSuccess: invalidateNotes,
    },
    queryClient,
  );

  const deleteNote = useMutation(
    {
      mutationFn: (noteId: number) => deleteTaskHunkNote(cleanRef, noteId),
      onSuccess: invalidateNotes,
    },
    queryClient,
  );

  const promoteNote = useMutation(
    {
      mutationFn: ({
        noteId,
        input,
      }: {
        noteId: number;
        input?: PromoteOperatorHunkNoteInput;
      }) => promoteTaskHunkNote(cleanRef, noteId, input),
      onSuccess: async (resp) => {
        await invalidateNotes();
        if (!contextClient || !cleanRef) return;
        await Promise.all([
          contextClient.invalidateQueries({
            queryKey: getGetTaskDetailQueryKey(cleanRef),
          }),
          contextClient.invalidateQueries({
            queryKey: getGetReviewDetailQueryKey(String(resp.request_id)),
          }),
          contextClient.invalidateQueries({
            queryKey: getGetStateQueryKey(),
          }),
        ]);
      },
    },
    queryClient,
  );

  return { createNote, updateNote, deleteNote, promoteNote };
}

export { useQueryClient };
