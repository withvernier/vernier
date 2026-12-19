import { ChevronDown } from "lucide-react";
import { useMemo, useState } from "react";
import { MarkdownProse } from "@/components/ui/markdown";
import { cn } from "@/lib/cn";
import type { StreamEntity } from "@/lib/stream-items";
import { type Review, splitProposal } from "./timeline";

/** Shorten long raw hex digests (e.g. evidence_sha256=64-hex) so prose cards never break mid-hash. */
export function formatReadableProse(raw: string): string {
  return raw.replace(
    /\b(evidence_sha256|sha256)=([0-9a-f]{12})[0-9a-f]{20,}\b/gi,
    (_m, key: string, head: string) => `\`${key}=${head}…\``,
  );
}

function normalizeProseForCompare(raw: string): string {
  return raw
    .replace(/```[\s\S]*?```/g, " ")
    .replace(/[`*_~>#[\]()]/g, " ")
    .replace(/\s+/g, " ")
    .trim()
    .toLowerCase();
}

/** True when a summary/preview text is already contained in or opens the full rendered body. */
export function isTextRedundantWithBody(
  summary: string | undefined,
  body: string | undefined,
): boolean {
  const normSummary = normalizeProseForCompare(summary ?? "")
    .replace(/(?:\.{3}|…)+$/, "")
    .trim();
  const normBody = normalizeProseForCompare(body ?? "");
  if (!normSummary || !normBody) return false;
  if (normBody.includes(normSummary)) return true;
  if (
    normSummary.length >= 40 &&
    normBody.startsWith(normSummary.slice(0, 40))
  ) {
    return true;
  }
  return normSummary.length >= 16 && normBody.startsWith(normSummary);
}

/** True when closedReason already appears verbatim inside a system letter of the thread. */
export function isClosedReasonInLetters(
  closedReason: string | null | undefined,
  letters: StreamEntity["letters"],
): boolean {
  const reason = closedReason?.trim();
  if (!reason || letters.length === 0) return false;
  return letters.some((letter) => {
    const isSystem =
      letter.sender.trim().toLowerCase() === "система" ||
      (letter.senderKind as string | undefined) === "system" ||
      letter.body.trimStart().startsWith("Задача закрыта оператором");
    return isSystem && letter.body.includes(reason);
  });
}

export { EvidenceList } from "./review-proof";

export function DiffCommentsList({
  comments,
}: {
  comments?: Review["diffComments"];
}) {
  if (!comments?.length) return null;
  return (
    <ul data-slot="diff-comments-list" className="space-y-1.5 pt-1">
      {comments.map((c) => (
        <li
          key={c.id}
          className="rounded-md border border-border-subtle bg-surface/80 px-2.5 py-1.5 text-[12px]"
        >
          <div className="flex flex-wrap items-center gap-1.5 font-mono text-[11px] text-muted-foreground">
            <span className="font-medium text-foreground">
              {c.filePath}:{c.lineNumber}
            </span>
            {c.commitSha && <span>{c.commitSha.slice(0, 7)}</span>}
          </div>
          <p className="mt-0.5 text-foreground-secondary">{c.body}</p>
        </li>
      ))}
    </ul>
  );
}

interface TaskDescriptionBlockProps {
  entity: StreamEntity;
  incoming: boolean;
  sourceBody?: string;
  renderedBody?: string;
  cleanTitle: string;
}

export function TaskDescriptionBlock({
  entity,
  incoming,
  sourceBody,
  renderedBody,
  cleanTitle,
}: TaskDescriptionBlockProps) {
  const [descExpanded, setDescExpanded] = useState(false);

  const taskDescription = useMemo(() => {
    if (incoming) return "";
    let candidate = "";
    if (sourceBody) {
      const prose = splitProposal(sourceBody).text.trim();
      if (prose) candidate = prose;
    }
    if (!candidate) {
      const proposalDoc = entity.openspecFiles.find((f) =>
        f.path.endsWith("proposal.md"),
      );
      if (proposalDoc?.body?.trim()) {
        candidate = proposalDoc.body.trim();
      }
    }
    if (!candidate) {
      const sum = entity.summary?.trim() ?? "";
      if (
        sum &&
        sum.toLowerCase() !== cleanTitle.toLowerCase() &&
        sum.toLowerCase() !== (entity.parts[0]?.text ?? "").trim().toLowerCase()
      ) {
        candidate = sum;
      }
    }
    if (!candidate) return "";
    if (renderedBody && isTextRedundantWithBody(candidate, renderedBody)) {
      return "";
    }
    return candidate;
  }, [
    incoming,
    sourceBody,
    renderedBody,
    entity.openspecFiles,
    entity.summary,
    entity.parts,
    cleanTitle,
  ]);

  const descNeedsClamp = useMemo(() => {
    if (!taskDescription) return false;
    return (
      taskDescription.length > 380 || taskDescription.split("\n").length > 7
    );
  }, [taskDescription]);

  if (!taskDescription) return null;

  const isClamped = descNeedsClamp && !descExpanded;

  return (
    <div data-task-description={entity.code} className="relative min-w-0">
      <div
        data-slot="task-description-content"
        data-clamped={isClamped ? "true" : "false"}
        className={cn(
          "min-w-0",
          isClamped &&
            "max-h-[160px] overflow-hidden pb-6 [mask-image:linear-gradient(to_bottom,black_60%,transparent_100%)] [-webkit-mask-image:linear-gradient(to_bottom,black_60%,transparent_100%)]",
        )}
      >
        <MarkdownProse
          content={formatReadableProse(taskDescription)}
          className="text-[13px] leading-[1.58] text-foreground/90 [&_ol]:min-w-0 [&_ul]:min-w-0 [&_li]:min-w-0 [&_li]:break-words"
        />
      </div>
      {descNeedsClamp && (
        <div
          data-slot="task-description-toggle-row"
          className={cn(
            "flex justify-center",
            isClamped
              ? "pointer-events-none absolute inset-x-0 bottom-0"
              : "mt-1.5",
          )}
        >
          <button
            type="button"
            data-slot="task-description-toggle"
            aria-expanded={descExpanded}
            onClick={() => setDescExpanded((v) => !v)}
            className="pointer-events-auto inline-flex items-center gap-1.5 rounded-full border border-border-subtle bg-surface/90 px-3 py-1 text-[11.5px] font-medium text-foreground-secondary shadow-xs backdrop-blur-xs hover:border-border hover:bg-surface-hover hover:text-foreground transition-colors cursor-pointer"
          >
            {descExpanded ? "Свернуть описание" : "Показать полностью"}
            <ChevronDown
              className={cn(
                "size-3 transition-transform duration-150",
                descExpanded && "rotate-180",
              )}
            />
          </button>
        </div>
      )}
    </div>
  );
}
