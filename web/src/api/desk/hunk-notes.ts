import {
  QueryClient,
  QueryClientContext,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import * as React from "react";
import {
  createTaskHunkNote as createTaskHunkNoteApi,
  deleteTaskHunkNote as deleteTaskHunkNoteApi,
  getGetReviewDetailQueryKey,
  getGetStateQueryKey,
  getGetTaskDetailQueryKey,
  listTaskHunkNotes as listTaskHunkNotesApi,
  promoteTaskHunkNote as promoteTaskHunkNoteApi,
  updateTaskHunkNote as updateTaskHunkNoteApi,
} from "@/api/generated/desk";
import type {
  CreateOperatorHunkNoteInput as GeneratedCreateOperatorHunkNoteInput,
  DeleteOperatorHunkNoteResponse as GeneratedDeleteOperatorHunkNoteResponse,
  OperatorHunkNote as GeneratedOperatorHunkNote,
  OperatorHunkNotesListResponse as GeneratedOperatorHunkNotesListResponse,
  PromoteOperatorHunkNoteInput as GeneratedPromoteOperatorHunkNoteInput,
  PromoteOperatorHunkNoteResponse as GeneratedPromoteOperatorHunkNoteResponse,
  UpdateOperatorHunkNoteInput as GeneratedUpdateOperatorHunkNoteInput,
} from "@/api/generated/model";
import { getDeskApiError } from "./http-helpers";

export const HUNK_NOTE_STATUSES = ["active", "resolved", "promoted"] as const;
export type HunkNoteStatus = (typeof HUNK_NOTE_STATUSES)[number];
export type EditableHunkNoteStatus = "active" | "resolved";

const HUNK_NOTE_STATUS_SET = new Set<string>(HUNK_NOTE_STATUSES);

export type OperatorHunkNote = Omit<GeneratedOperatorHunkNote, "status"> & {
  status: HunkNoteStatus;
};

export interface OperatorHunkNotesListResponse {
  task_id: string;
  confidentiality: string;
  notes: OperatorHunkNote[];
}

export type DeleteOperatorHunkNoteResponse = GeneratedDeleteOperatorHunkNoteResponse;

export type PromoteOperatorHunkNoteResponse = Omit<
  GeneratedPromoteOperatorHunkNoteResponse,
  "note"
> & {
  note: OperatorHunkNote;
};

export interface ListHunkNotesParams {
  part?: string;
  requestId?: number;
  status?: HunkNoteStatus;
}

export type CreateOperatorHunkNoteInput = GeneratedCreateOperatorHunkNoteInput;

export interface UpdateOperatorHunkNoteInput
  extends Omit<GeneratedUpdateOperatorHunkNoteInput, "status"> {
  status?: EditableHunkNoteStatus;
}

export type PromoteOperatorHunkNoteInput = GeneratedPromoteOperatorHunkNoteInput;

function optionalPositiveInt(value: number | null | undefined): number | undefined {
  return typeof value === "number" && Number.isInteger(value) && value > 0
    ? value
    : undefined;
}

function optionalString(value: string | null | undefined): string | undefined {
  return typeof value === "string" ? value : undefined;
}

function normalizeHunkNote(raw: GeneratedOperatorHunkNote): OperatorHunkNote {
  if (!HUNK_NOTE_STATUS_SET.has(raw.status)) {
    throw new Error(`Invalid hunk note status: ${String(raw.status)}`);
  }
  return {
    id: raw.id,
    parent_note_id: optionalPositiveInt(raw.parent_note_id),
    task_id: raw.task_id,
    part: raw.part ?? "",
    request_id: optionalPositiveInt(raw.request_id),
    live_snapshot_id: optionalPositiveInt(raw.live_snapshot_id),
    tree_sha: optionalString(raw.tree_sha),
    repo: raw.repo ?? "",
    file_path: raw.file_path,
    blob_oid: optionalString(raw.blob_oid),
    hunk_header: optionalString(raw.hunk_header),
    hunk_fingerprint: optionalString(raw.hunk_fingerprint),
    line_key: optionalString(raw.line_key),
    author_id: raw.author_id ?? "",
    body: raw.body,
    status: raw.status as HunkNoteStatus,
    promoted_comment_id: optionalPositiveInt(raw.promoted_comment_id),
    confidentiality: raw.confidentiality ?? "private",
    stale: Boolean(raw.stale),
    current_blob_oid: optionalString(raw.current_blob_oid),
    latest_request_id: optionalPositiveInt(raw.latest_request_id),
    latest_tree_sha: optionalString(raw.latest_tree_sha),
    created_at: raw.created_at,
    updated_at: raw.updated_at,
  };
}

function normalizeHunkNotesList(
  raw: GeneratedOperatorHunkNotesListResponse,
): OperatorHunkNotesListResponse {
  return {
    task_id: raw.task_id,
    confidentiality: raw.confidentiality ?? "private",
    notes: Array.isArray(raw.notes) ? raw.notes.map(normalizeHunkNote) : [],
  };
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

function requireEncodedTaskRef(taskRef: string): string {
  const clean = taskRef.trim();
  if (!clean) {
    throw new Error("Task reference is required for hunk notes.");
  }
  return encodeURIComponent(clean);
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
  const raw = await listTaskHunkNotesApi(
    requireEncodedTaskRef(taskRef),
    {
      part: params?.part?.trim() || undefined,
      request_id:
        typeof params?.requestId === "number" && params.requestId > 0
          ? params.requestId
          : undefined,
      status: params?.status || undefined,
    },
    { cache: "no-store", signal },
  );
  return normalizeHunkNotesList(raw);
}

export async function createTaskHunkNote(
  taskRef: string,
  input: CreateOperatorHunkNoteInput,
): Promise<OperatorHunkNote> {
  const raw = await createTaskHunkNoteApi(requireEncodedTaskRef(taskRef), input, {
    cache: "no-store",
  });
  return normalizeHunkNote(raw);
}

export async function updateTaskHunkNote(
  taskRef: string,
  noteId: number,
  input: UpdateOperatorHunkNoteInput,
): Promise<OperatorHunkNote> {
  const raw = await updateTaskHunkNoteApi(
    requireEncodedTaskRef(taskRef),
    noteId,
    input,
    { cache: "no-store" },
  );
  return normalizeHunkNote(raw);
}

export async function deleteTaskHunkNote(
  taskRef: string,
  noteId: number,
): Promise<DeleteOperatorHunkNoteResponse> {
  return deleteTaskHunkNoteApi(requireEncodedTaskRef(taskRef), noteId, {
    cache: "no-store",
  });
}

export async function promoteTaskHunkNote(
  taskRef: string,
  noteId: number,
  input: PromoteOperatorHunkNoteInput = {},
): Promise<PromoteOperatorHunkNoteResponse> {
  const raw = await promoteTaskHunkNoteApi(
    requireEncodedTaskRef(taskRef),
    noteId,
    input,
    { cache: "no-store" },
  );
  return {
    note: normalizeHunkNote(raw.note),
    promoted_comment_id: raw.promoted_comment_id,
    request_id: raw.request_id,
  };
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
