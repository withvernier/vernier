import { listReviewArtifacts } from "@/api/generated/desk";
import { deskFetchText } from "@/api/mutator";

export type ReviewArtifactKind =
  | "screenshot"
  | "command_log"
  | "http_trace"
  | "terminal_capture";
export type ReviewArtifactProvenance = "harness_captured" | "agent_uploaded";
export type ReviewArtifactVariant =
  | ""
  | "before"
  | "after"
  | "desktop"
  | "mobile";

export interface ReviewArtifact {
  id: number;
  request_id?: number | null;
  run_id?: number | null;
  task_key: string;
  part_key: string;
  tree_sha: string;
  kind: ReviewArtifactKind;
  provenance: ReviewArtifactProvenance;
  caption: string;
  group_key: string;
  variant: ReviewArtifactVariant;
  media_type: string;
  size_bytes: number;
  blob_sha256: string;
  content_url: string;
  created_at: string;
}

export interface ReviewArtifactsResponse {
  artifacts: ReviewArtifact[];
}

export async function getReviewArtifacts(
  requestId: number,
  options?: RequestInit,
): Promise<ReviewArtifactsResponse> {
  const data = await listReviewArtifacts(
    { request_id: String(requestId) },
    options,
  );
  return {
    artifacts: (data.artifacts ?? []) as ReviewArtifact[],
  };
}

export async function getReviewArtifactContent(
  contentUrl: string,
  options?: RequestInit,
): Promise<{ text: string; contentType: string }> {
  return deskFetchText(contentUrl, {
    method: "GET",
    credentials: "same-origin",
    ...options,
  });
}
