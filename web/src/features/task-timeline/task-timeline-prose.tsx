import { ChevronDown } from "lucide-react";
import type { Nodes } from "mdast";
import { useMemo, useState } from "react";
import { MarkdownProse } from "@/components/ui/markdown";
import { cn } from "@/lib/cn";
import { type Locale, useLocale } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { stripLeadingYamlFrontmatter } from "@/lib/strip-markdown";
import {
  isSystemThreadMessage,
  matchSystemCloseNoticeBody,
} from "@/lib/thread-tree";
import {
  parseTimelineMarkdown,
  type Review,
  splitProposal,
  walkTimelineMarkdown,
} from "./timeline";

const LONG_HASH_RE = /(?:evidence_sha256|sha256)=[0-9a-f]{32,}/i;
// Remark recognizes Markdown links and GFM autolinks. Bare URIs with other
// schemes (such as ftp://) can still occur inside a text node.
const PROSE_HASH_RE =
  /\b[a-z][a-z\d+.-]*:\/\/[^\s<>]+|(?<![\p{L}\p{M}\p{N}_/?&#=%\\`])(evidence_sha256|sha256)=([0-9a-f]{12})[0-9a-f]{20,}(?![\p{L}\p{M}\p{N}_`])/giu;

function timelineProseSource(raw: string): string {
  const prose = stripLeadingYamlFrontmatter(raw);
  // Remark reports offsets from after the BOM, so slice the same source it sees.
  return prose.startsWith("\uFEFF") ? prose.slice(1) : prose;
}

/** Shorten checksums in prose while preserving quoted text, links and code. */
export function formatReadableProse(raw: string): string {
  if (!LONG_HASH_RE.test(raw)) return raw;
  const source = timelineProseSource(raw);
  let consumed = 0;
  const output: string[] = [];
  walkTimelineMarkdown(parseTimelineMarkdown(source), (node) => {
    if (node.type === "blockquote" || node.type === "link" || node.type === "linkReference") {
      return false;
    }
    if (node.type !== "text" || !node.position) return;
    const { start, end } = node.position;
    if (start.offset === undefined || end.offset === undefined) return;
    const text = source.slice(start.offset, end.offset);
    for (const match of text.matchAll(PROSE_HASH_RE)) {
      const [assignment, key, head] = match;
      if (!key) continue;
      const from: number = start.offset + match.index;
      const to = from + assignment.length;
      // An inserted delimiter must not merge with a neighboring code span.
      if (source[from - 1] === "`" || source[to] === "`") continue;
      output.push(source.slice(consumed, from), `\`${key}=${head}…\``);
      consumed = to;
    }
  });
  if (!output.length) return raw;
  const prefix = raw.slice(0, raw.length - source.length);
  return prefix + output.join("") + source.slice(consumed);
}

function comparisonText(
  node: Nodes,
  source: string,
  literals: Map<string, number>,
): string {
  switch (node.type) {
    case "text":
      return node.value.replace(/\s+/g, " ");
    case "break":
      return " ";
    case "inlineCode":
      return comparisonLiteral(node.type, node.value, literals);
    case "code":
      return comparisonLiteral(node.type, [node.lang, node.meta, node.value], literals);
    case "root":
    case "list":
    case "listItem":
    case "table":
    case "tableRow":
      return node.children.map((child) => comparisonText(child, source, literals)).join("\n");
    case "paragraph":
    case "heading":
    case "emphasis":
    case "strong":
    case "tableCell":
      return node.children.map((child) => comparisonText(child, source, literals)).join("");
    default: {
      const start = node.position?.start.offset;
      const end = node.position?.end.offset;
      if (start === undefined || end === undefined) return "";
      return comparisonLiteral(node.type, source.slice(start, end), literals);
    }
  }
}

function comparisonLiteral(
  type: Nodes["type"],
  value: string | (string | null | undefined)[],
  literals: Map<string, number>,
): string {
  const key = JSON.stringify([type, value]);
  const id = literals.get(key) ?? literals.size;
  literals.set(key, id);
  // Remark replaces NULs in text. Delimit each literal so its contents cannot
  // satisfy a prose match, while the same literal still compares equal.
  return `\0${id}\0`;
}

/** True when the complete summary is already present in the rendered body. */
export function isTextRedundantWithBody(
  summary: string | undefined,
  body: string | undefined,
): boolean {
  if (!summary?.trim() || !body?.trim()) return false;
  if (summary === body) return true;
  const literals = new Map<string, number>();
  const comparable = (raw: string) => {
    const source = timelineProseSource(raw.replace(/\r\n?/g, "\n"));
    return comparisonText(parseTimelineMarkdown(source), source, literals).trim();
  };
  const fullSummary = comparable(summary);
  if (!fullSummary) return false;
  const bodyText = comparable(body);
  const preview = fullSummary.replace(/(?:\.{3}|…)+$/, "").trimEnd();
  if (
    preview && preview !== fullSummary && bodyText.startsWith(preview) &&
    hasRightBoundary(bodyText, preview.length)
  ) {
    return true;
  }
  for (
    let start = bodyText.indexOf(fullSummary);
    start !== -1;
    start = bodyText.indexOf(fullSummary, start + 1)
  ) {
    const end = start + fullSummary.length;
    const leftBoundary = start === 0 || /[\s([{“‘"]/.test(bodyText[start - 1]);
    if (leftBoundary && hasRightBoundary(bodyText, end)) return true;
  }
  return false;
}

function hasRightBoundary(text: string, end: number): boolean {
  return /^(?:$|[\s)\]},!?;:”’"]|\.(?:$|\s))/.test(text.slice(end, end + 2));
}

function isTitleOnlySummary(summary: string, cleanTitle: string): boolean {
  const title = cleanTitle.trim().toLowerCase();
  if (summary.trim().toLowerCase() === title) return true;
  const source = timelineProseSource(summary);
  const { children } = parseTimelineMarkdown(source);
  const first = children[0];
  return children.length === 1 && first.type === "heading" &&
    comparisonText(first, source, new Map()).trim().toLowerCase() === title;
}

/** True when a system letter already displays the same complete reason. */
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
    const letterReason = closeNotice.matched
      ? closeNotice.reason
      : letter.body.replace(/\r\n/g, "\n").trim();
    return letterReason === normalizedReason;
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
  let candidate = sourceBody ? splitProposal(sourceBody).text : "";
  if (!candidate.trim()) {
    const proposalDoc = entity.openspecFiles.find(
      (file) => file.path.split("/").at(-1) === "proposal.md" && file.body?.trim(),
    );
    candidate = proposalDoc?.body ?? "";
  }
  if (!candidate.trim()) {
    const summary = entity.summary ?? "";
    const sum = summary.trim();
    if (
      sum &&
      !isTitleOnlySummary(summary, cleanTitle) &&
      sum.toLowerCase() !== (entity.parts[0]?.text ?? "").trim().toLowerCase()
    ) {
      candidate = summary;
    }
  }
  if (!candidate.trim()) return "";
  if (renderedBody && isTextRedundantWithBody(candidate, renderedBody)) {
    return "";
  }
  if (excludeText && isTextRedundantWithBody(candidate, excludeText)) {
    return "";
  }
  return candidate;
}

const DESCRIPTION_TOGGLE_LABELS = {
  en: { show: "Show full description", hide: "Collapse description" },
  ru: { show: "Показать полностью", hide: "Свернуть описание" },
  "zh-CN": { show: "显示完整描述", hide: "收起描述" },
  ja: { show: "説明をすべて表示", hide: "説明を折りたたむ" },
  de: { show: "Vollständige Beschreibung anzeigen", hide: "Beschreibung einklappen" },
  es: { show: "Mostrar descripción completa", hide: "Contraer descripción" },
  fr: { show: "Afficher la description complète", hide: "Réduire la description" },
  ko: { show: "전체 설명 보기", hide: "설명 접기" },
  "pt-BR": { show: "Mostrar descrição completa", hide: "Recolher descrição" },
} satisfies Record<Locale, { show: string; hide: string }>;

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
  const [locale] = useLocale();
  const labels = DESCRIPTION_TOGGLE_LABELS[locale];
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
            {descExpanded ? labels.hide : labels.show}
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
