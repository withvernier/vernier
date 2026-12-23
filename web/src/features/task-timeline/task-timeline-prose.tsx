import { ChevronDown } from "lucide-react";
import { useMemo, useState } from "react";
import { MarkdownProse } from "@/components/ui/markdown";
import { cn } from "@/lib/cn";
import type { StreamEntity } from "@/lib/stream-items";
import {
  isSystemThreadMessage,
  matchSystemCloseNoticeBody,
} from "@/lib/thread-tree";
import { type Review, splitProposal } from "./timeline";

const LONG_HASH_RE =
  /\b(evidence_sha256|sha256)=([0-9a-f]{12})[0-9a-f]{20,}\b/gi;
const FENCE_OPEN_RE = /^[ \t]*(?:(`{3,})([^`]*)|(~{3,})(.*))$/;
const BACKTICK_CLOSE_RE = /^[ \t]*(`{3,})[ \t]*$/;
const TILDE_CLOSE_RE = /^[ \t]*(~{3,})[ \t]*$/;

/** Shorten long raw hex digests (e.g. evidence_sha256=64-hex) in prose outside fenced code blocks. */
export function formatReadableProse(raw: string): string {
  if (!raw.includes("=")) return raw;
  let fence: { char: "`" | "~"; len: number } | null = null;
  const out: string[] = [];
  let pos = 0;

  while (pos <= raw.length) {
    const nl = raw.indexOf("\n", pos);
    const hasNl = nl !== -1;
    const lineEnd = hasNl ? nl + 1 : raw.length;
    const rawLine = raw.slice(pos, lineEnd);
    const stripped = rawLine.replace(/\r?\n$/, "");

    if (fence) {
      out.push(rawLine);
      const closeMatch =
        fence.char === "`"
          ? BACKTICK_CLOSE_RE.exec(stripped)
          : TILDE_CLOSE_RE.exec(stripped);
      if (closeMatch && closeMatch[1].length >= fence.len) {
        fence = null;
      }
    } else {
      const openMatch = FENCE_OPEN_RE.exec(stripped);
      if (openMatch) {
        const marker = openMatch[1] ?? openMatch[3];
        fence = { char: openMatch[1] ? "`" : "~", len: marker.length };
        out.push(rawLine);
      } else {
        out.push(
          rawLine.replace(
            LONG_HASH_RE,
            (_m, key: string, head: string) => `\`${key}=${head}…\``,
          ),
        );
      }
    }

    if (!hasNl) break;
    pos = lineEnd;
  }

  return out.join("");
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
  const normalizedReason = reason.replace(/\r\n/g, "\n");
  return letters.some((letter) => {
    if (!isSystemThreadMessage(letter)) return false;
    const closeNotice = matchSystemCloseNoticeBody(letter.body);
    if (closeNotice.matched) {
      return Boolean(
        closeNotice.reason && closeNotice.reason.includes(normalizedReason),
      );
    }
    return letter.body.replace(/\r\n/g, "\n").includes(normalizedReason);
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
  excludeText?: string;
  cleanTitle: string;
  compactClamp?: boolean;
  heading?: string;
}

function resolveTaskDescription({
  entity,
  incoming,
  sourceBody,
  renderedBody,
  excludeText,
  cleanTitle,
}: Pick<
  TaskDescriptionBlockProps,
  | "entity"
  | "incoming"
  | "sourceBody"
  | "renderedBody"
  | "excludeText"
  | "cleanTitle"
>): string {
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
  if (excludeText && isTextRedundantWithBody(candidate, excludeText)) {
    return "";
  }
  return candidate;
}

export function TaskDescriptionBlock({
  entity,
  incoming,
  sourceBody,
  renderedBody,
  excludeText,
  cleanTitle,
  compactClamp = false,
  heading,
}: TaskDescriptionBlockProps) {
  const [descExpanded, setDescExpanded] = useState(false);

  const taskDescription = useMemo(
    () =>
      resolveTaskDescription({
        entity,
        incoming,
        sourceBody,
        renderedBody,
        excludeText,
        cleanTitle,
      }),
    [entity, incoming, sourceBody, renderedBody, excludeText, cleanTitle],
  );

  const descNeedsClamp = useMemo(() => {
    if (!taskDescription) return false;
    if (compactClamp) {
      return (
        taskDescription.length > 720 || taskDescription.split("\n").length > 10
      );
    }
    return (
      taskDescription.length > 900 || taskDescription.split("\n").length > 14
    );
  }, [taskDescription, compactClamp]);

  if (!taskDescription) return null;

  const isClamped = descNeedsClamp && !descExpanded;

  return (
    <div
      data-task-description={entity.code}
      className={cn(
        "relative min-w-0",
        heading && "border-t border-border/60 pt-3.5 space-y-2",
      )}
    >
      {heading && (
        <div className="text-[11px] font-semibold uppercase tracking-[0.06em] text-muted-foreground">
          {heading}
        </div>
      )}
      <div
        data-slot="task-description-content"
        data-clamped={isClamped ? "true" : "false"}
        className={cn(
          "min-w-0",
          isClamped &&
            (compactClamp
              ? "max-h-[240px] overflow-hidden [mask-image:linear-gradient(to_bottom,black_75%,transparent_100%)] [-webkit-mask-image:linear-gradient(to_bottom,black_75%,transparent_100%)]"
              : "max-h-[300px] overflow-hidden [mask-image:linear-gradient(to_bottom,black_78%,transparent_100%)] [-webkit-mask-image:linear-gradient(to_bottom,black_78%,transparent_100%)]"),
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
          className="mt-1 flex justify-start"
        >
          <button
            type="button"
            data-slot="task-description-toggle"
            aria-expanded={descExpanded}
            onClick={() => setDescExpanded((v) => !v)}
            className="inline-flex items-center gap-1 rounded-md py-0.5 text-xs font-medium text-muted-foreground hover:text-foreground transition-colors cursor-pointer"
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
