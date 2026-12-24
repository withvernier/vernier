import { z } from "zod";
import { deskFetch } from "./http-helpers";

const attentionCount = z.number().int().nonnegative();
const taskAttentionSchema = z.object({
  task_id: z.string(),
  entries: z
    .array(
      z.object({
        id: z.number().int(),
        source_letter_id: z.number().int(),
        source_uri: z.string(),
        status: z.string(),
        created_at: z.string(),
        completed_at: z.string().optional(),
      }),
    )
    .nullable()
    .transform((entries) => entries ?? []),
  summary: z.object({
    status: z.enum([
      "empty",
      "pending",
      "processing",
      "needs_operator",
      "processed",
    ]),
    total: attentionCount,
    by_status: z.record(z.string(), attentionCount),
  }),
});

export type TaskAttention = z.infer<typeof taskAttentionSchema>;

export async function fetchTaskAttention(
  taskId: string,
  signal?: AbortSignal,
): Promise<TaskAttention> {
  const response = await deskFetch<unknown>(
    `/api/tasks/${encodeURIComponent(taskId)}/attention`,
    {
      method: "GET",
      cache: "no-store",
      signal,
    },
  );
  return taskAttentionSchema.parse(response);
}
