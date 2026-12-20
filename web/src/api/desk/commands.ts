import type { Command, DiffCommentInput, MergeRequest, StateSnapshot } from "@/api/generated/model";
import { DeskApiError } from "@/api/mutator";
import type { DeskInboxItem } from "./types";

export function makeCommand(partial: Partial<Command> & { Action: string; Rev: number }): Command {
  return {
    Action: partial.Action,
    Answer: partial.Answer ?? "",
    Body: partial.Body ?? "",
    Branch: partial.Branch ?? "",
    Change: partial.Change ?? "",
    Decisions: partial.Decisions ?? null,
    Group: partial.Group ?? false,
    Holder: partial.Holder ?? "",
    ID: partial.ID ?? 0,
    Issue: partial.Issue ?? "",
    JiraBody: partial.JiraBody ?? "",
    Options: partial.Options ?? null,
    PDF: partial.PDF ?? null,
    Parent: partial.Parent ?? "",
    Part: partial.Part ?? "",
    Plan: partial.Plan ?? 0,
    Private: partial.Private ?? false,
    Publish: partial.Publish ?? false,
    Recipient: partial.Recipient ?? "",
    Replace: partial.Replace ?? false,
    Repo: partial.Repo ?? "",
    Rev: partial.Rev,
    Root: partial.Root ?? "",
    Rows: partial.Rows ?? null,
    Run: partial.Run ?? 0,
    SHA: partial.SHA ?? "",
    Sender: partial.Sender ?? "",
    Spec: partial.Spec ?? "",
    Task: partial.Task ?? "",
    Title: partial.Title ?? "",
    Verdict: partial.Verdict ?? "",
    command_id:
      partial.command_id ??
      (typeof crypto !== "undefined" && crypto.randomUUID
        ? crypto.randomUUID()
        : `cmd-${Date.now()}-${Math.random().toString(36).slice(2)}`),
    reason: partial.reason,
    status: partial.status,
    confirm_l3: partial.confirm_l3,
    page_sha256: partial.page_sha256,
    diff_comments: partial.diff_comments,
    ...(partial.approve_plan !== undefined
      ? { approve_plan: partial.approve_plan }
      : {}),
  };
}

function nextRevFromResponse(res: unknown, fallbackRev: number): number {
  if (res && typeof res === "object" && "rev" in res) {
    const candidate = (res as { rev?: unknown }).rev;
    if (typeof candidate === "number" && Number.isFinite(candidate)) {
      return candidate;
    }
  }
  return fallbackRev + 1;
}

export function resolveDefaultRepo(snap?: StateSnapshot): string {
  const project = snap?.project?.trim() ?? "";
  if (!project) return "";
  const repos = snap?.repos;
  if (
    repos &&
    Object.keys(repos).length > 0 &&
    !Object.hasOwn(repos, project)
  ) {
    return "";
  }
  return project;
}

export type DeskMergeRequest = MergeRequest & {
  cleanup_worktree?: boolean;
};

export function isConflictError(err: unknown): boolean {
  if (err instanceof DeskApiError) return err.status === 409;
  if (typeof err === "object" && err !== null && "status" in err) {
    return (err as { status?: unknown }).status === 409;
  }
  return false;
}

function buildReturnMergeCommand(params: {
  item: DeskInboxItem;
  reason?: string;
  rev: number;
  defaultRepo?: string;
  diffComments?: DiffCommentInput[];
}): Command {
  const { item, reason, rev, defaultRepo, diffComments } = params;
  const merge = item.liveRef?.merge;
  const task = item.liveRef?.taskId?.trim() || merge?.tasks?.[0]?.trim() || "";
  const id = item.liveRef?.requestId ?? 0;
  const sha = merge?.sha?.trim() || merge?.commits?.[0]?.trim() || "";
  if (!task && id <= 0 && !sha) {
    throw new Error(
      `Не удалось определить целевой запрос для ${item.task || "элемента"} (нет task/requestId/sha)`,
    );
  }
  return makeCommand({
    Action: "return_merge",
    Task: task,
    Part: item.liveRef?.partKey?.trim() || item.part?.trim() || "",
    ID: id,
    SHA: sha,
    Repo: merge?.repo?.trim() || defaultRepo?.trim() || "",
    Body: reason ?? "",
    Rev: rev,
    diff_comments: diffComments?.length ? diffComments : undefined,
  });
}

export async function executeDecideItemsBatch(params: {
  targets: DeskInboxItem[];
  verdict: "approved" | "returned";
  reason?: string;
  initialRev: number;
  defaultRepo?: string;
  cleanupWorktree?: boolean;
  diffComments?: DiffCommentInput[];
  postAction: (data: Command) => Promise<unknown>;
  postMerge: (data: DeskMergeRequest) => Promise<unknown>;
}): Promise<number> {
  const {
    targets,
    verdict,
    reason,
    initialRev,
    defaultRepo,
    cleanupWorktree = false,
    diffComments,
    postAction,
    postMerge,
  } = params;
  let curRev = initialRev;
  for (const item of targets) {
    if (item.liveRef?.merge) {
      if (verdict === "approved") {
        const m = item.liveRef.merge;
        const req: DeskMergeRequest = {
          repo: m.repo,
          target: m.target,
          sha: m.sha,
          source: m.source,
          targetHead: m.targetHead,
          syncHead: m.syncHead,
          updateCheckout: m.updateCheckout,
          rev: curRev,
          confirm_l4: true,
          cleanup_worktree: cleanupWorktree,
          command_id: crypto.randomUUID?.() ?? `merge-${Date.now()}`,
        };
        const res = await postMerge(req);
        curRev = nextRevFromResponse(res, curRev);
      } else {
        const res = await postAction(
          buildReturnMergeCommand({
            item,
            reason,
            rev: curRev,
            defaultRepo,
            diffComments,
          }),
        );
        curRev = nextRevFromResponse(res, curRev);
      }
    } else if (item.liveRef?.requestId) {
      const res = await postAction(
        makeCommand({
          Action: verdict === "approved" ? "approve" : "return",
          ID: item.liveRef.requestId,
          Body: reason ?? "",
          Rev: curRev,
          confirm_l3: item.level === "L3" ? true : undefined,
          diff_comments: verdict === "returned" && diffComments?.length ? diffComments : undefined,
        }),
      );
      curRev = nextRevFromResponse(res, curRev);
    } else if (item.liveRef?.critical && item.liveRef?.letterId) {
      if (verdict === "returned" && !reason?.trim()) {
        throw new Error("Укажите, что доработать");
      }
      const res = await postAction(
        makeCommand({
          Action: "decide_critical",
          ID: item.liveRef.letterId,
          Task: item.liveRef.taskId ?? "",
          Plan: item.liveRef.critical.plan ?? 1,
          Part: item.liveRef.critical.part,
          Verdict: verdict === "approved" ? "approve" : "return",
          Body: reason ?? "",
          Rev: curRev,
          page_sha256: item.liveRef.critical.page_sha256 ?? "",
          confirm_l3: true,
        }),
      );
      curRev = nextRevFromResponse(res, curRev);
    } else if (item.liveRef?.letterId) {
      const res = await postAction(
        makeCommand({
          Action: verdict === "approved" ? "take" : "dismiss",
          ID: item.liveRef.letterId,
          Task: item.liveRef.taskId ?? "",
          Repo: verdict === "approved" ? (defaultRepo ?? "") : "",
          Body: reason ?? "",
          Rev: curRev,
        }),
      );
      curRev = nextRevFromResponse(res, curRev);
    } else {
      throw new Error(
        `Не удалось определить целевой запрос для ${item.task || "элемента"} (нет requestId/letterId)`,
      );
    }
  }
  return curRev;
}
