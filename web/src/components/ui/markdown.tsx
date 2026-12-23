import * as React from "react";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { MarkdownCodeBlock } from "@/components/ui/markdown-code-block";
import { PlanDraftBlock, type PlanDraftBlockRole } from "@/components/ui/plan-draft-block";
import { TaskFileLink } from "@/components/ui/task-file-link";
import { cn } from "@/lib/cn";
import {
  isIndexedKnowledgeDocPath,
  parseRepositoryFileTarget,
  useDeskNav,
  type DeskNavigator,
} from "@/lib/nav-graph";
import {
  extractProposalPlanDraft,
  parseProposalPlanDraftPayload,
  type ProposalPlanBlockMatch,
} from "@/lib/proposal-plan-draft";

type BunImportMeta = ImportMeta & {
  require?: (specifier: string) => Record<string, unknown>;
};

const bunRequire =
  typeof window === "undefined"
    ? (import.meta as BunImportMeta).require
    : undefined;

const LazyMermaidBlock = (
  typeof bunRequire === "function"
    ? bunRequire("./mermaid-block").MermaidBlock
    : React.lazy(() =>
        import("@/components/ui/mermaid-block").then((m) => ({
          default: m.MermaidBlock,
        })),
      )
) as typeof import("@/components/ui/mermaid-block").MermaidBlock;

const INLINE_REF_RE =
  /\b(VRN-\d+|ADR-\d{3,4})\b|(openspec\/specs\/[a-z0-9-]+(?:\/spec\.md)?)(?![a-z0-9/_-])/gi;
const EXACT_ENTITY_CODE_RE =
  /^(?:VRN-\d+|ADR-\d{3,4}|openspec\/specs\/[a-z0-9-]+(?:\/spec\.md)?)$/i;
const FRONTMATTER_RE =
  /^---\r?\n[A-Za-z_][A-Za-z0-9_.-]*:[^\r\n]*\r?\n(?:(?:[A-Za-z_][A-Za-z0-9_.-]*:[^\r\n]*|[ \t][^\r\n]*|-[ \t][^\r\n]*|#[^\r\n]*)?\r?\n)*---(?:[ \t]*\r?\n+|[ \t]*$)/;
const SKIP_LINKIFY_TAGS = new Set(["code", "pre", "a", "button"]);
const HASH_TASK_RE = /^#?(VRN-\d+)$/i;
const TRAILING_HASH_TASK_RE = /#(VRN-\d+)$/i;
const EXTERNAL_HTTP_RE = /^https?:\/\//i;
const URI_SCHEME_RE = /^[a-z][a-z0-9+.-]*:/i;
const ADR_REF_RE = /\b(ADR-\d{3,4})\b/i;
const OPENSPEC_HREF_RE = /(?:^|\/)(openspec\/specs\/[a-z0-9-]+)(?:\/spec\.md)?$/i;
const MARKDOWN_DOC_EXT_RE = /\.md$/i;
const ANY_FILE_EXT_RE = /\.[a-z0-9]+$/i;

export type MarkdownLinkTarget =
  | { kind: "file"; id: string }
  | { kind: "task"; code: string }
  | { kind: "doc"; docQuery: string }
  | { kind: "external"; href: string }
  | { kind: "blocked"; href: string };

export interface MarkdownLinkClickEvent {
  preventDefault: () => void;
  stopPropagation: () => void;
}

export function resolveMarkdownLink(rawHref?: string): MarkdownLinkTarget {
  const trimmed = (rawHref ?? "").trim();
  if (!trimmed) {
    return { kind: "blocked", href: "" };
  }

  const file = /^#vrn-file-([a-f0-9]{64})$/.exec(trimmed);
  if (file) return { kind: "file", id: file[1] };

  const taskMatch = HASH_TASK_RE.exec(trimmed) ?? TRAILING_HASH_TASK_RE.exec(trimmed);
  if (taskMatch?.[1]) {
    return { kind: "task", code: taskMatch[1].toUpperCase() };
  }

  if (EXTERNAL_HTTP_RE.test(trimmed)) {
    return { kind: "external", href: trimmed };
  }

  if (URI_SCHEME_RE.test(trimmed) || trimmed.startsWith("//")) {
    return { kind: "blocked", href: trimmed };
  }

  if (trimmed.startsWith("#")) {
    const adrHash = /^#(ADR-\d{3,4})$/i.exec(trimmed);
    if (adrHash?.[1]) {
      return { kind: "doc", docQuery: adrHash[1].toUpperCase() };
    }
    return { kind: "blocked", href: trimmed };
  }

  const withoutFragment = trimmed.split(/[?#]/, 1)[0] ?? "";
  const hasNonMdExt = ANY_FILE_EXT_RE.test(withoutFragment) && !MARKDOWN_DOC_EXT_RE.test(withoutFragment);

  if (!hasNonMdExt) {
    const adrMatch = ADR_REF_RE.exec(withoutFragment);
    if (adrMatch?.[1]) {
      return { kind: "doc", docQuery: adrMatch[1].toUpperCase() };
    }

    const specMatch = OPENSPEC_HREF_RE.exec(withoutFragment);
    if (specMatch?.[1]) {
      return { kind: "doc", docQuery: specMatch[1].toLowerCase() };
    }

    if (MARKDOWN_DOC_EXT_RE.test(withoutFragment)) {
      const normalizedPath = withoutFragment.replace(/^(?:\.\.\/|\.\/|\/)+/, "");
      if (normalizedPath) {
        return { kind: "doc", docQuery: normalizedPath };
      }
    }
  }

  return { kind: "blocked", href: trimmed };
}

export function handleMarkdownLinkClick(
  target: MarkdownLinkTarget,
  e: MarkdownLinkClickEvent,
  nav: DeskNavigator | null,
): void {
  if (target.kind === "external") {
    e.stopPropagation();
    return;
  }
  e.preventDefault();
  e.stopPropagation();
  if (target.kind === "task") {
    nav?.openTask(target.code);
  } else if (target.kind === "doc") {
    nav?.openKnowledge({ docQuery: target.docQuery });
  }
}

export function MarkdownLink({
  href,
  children,
}: {
  href?: string;
  children?: React.ReactNode;
}) {
  const nav = useDeskNav();
  const target = resolveMarkdownLink(href);
  if (target.kind === "file") return <TaskFileLink id={target.id}>{children}</TaskFileLink>;
  // In card content, a repository path opens a sheet. The same renderer in
  // public prose retains its existing document and external link behavior.
  const source = nav?.openFile && (target.kind === "blocked" ||
    (target.kind === "doc" && !ADR_REF_RE.test(target.docQuery) && !isIndexedKnowledgeDocPath(target.docQuery)))
    ? parseRepositoryFileTarget(href ?? "") : undefined;
  if (source && /[./]/.test(source.path)) {
    return <button type="button" data-markdown-link-kind="repository-file"
      className="inline text-l2-fg underline decoration-dotted underline-offset-2"
      onClick={event => {
        event.stopPropagation();
        nav?.openFile?.(source);
      }}>{children}</button>;
  }

  if (target.kind === "external") {
    return (
      <a
        href={target.href}
        target="_blank"
        rel="noopener noreferrer"
        data-markdown-link-kind="external"
        onClick={(e) => handleMarkdownLinkClick(target, e, nav)}
      >
        {children}
      </a>
    );
  }

  if (target.kind === "task") {
    return (
      <a
        href={`#${target.code}`}
        data-flow-link={`entity:${target.code}`}
        data-markdown-link-kind="task"
        onClick={(e) => handleMarkdownLinkClick(target, e, nav)}
      >
        {children}
      </a>
    );
  }

  if (target.kind === "doc") {
    return (
      <a
        href={`#doc:${target.docQuery}`}
        data-flow-link={`doc:${target.docQuery.toLowerCase()}`}
        data-markdown-link-kind="doc"
        onClick={(e) => handleMarkdownLinkClick(target, e, nav)}
      >
        {children}
      </a>
    );
  }

  return (
    <a
      href={target.href.startsWith("#") ? target.href : "#"}
      data-markdown-link-kind="blocked"
      title={target.href || undefined}
      onClick={(e) => handleMarkdownLinkClick(target, e, nav)}
    >
      {children}
    </a>
  );
}

function renderEntityRefButton(
  raw: string,
  nav: DeskNavigator,
  key: string,
  variant: "inline" | "code" = "inline",
): React.ReactElement {
  const isCtx = /^VRN-\d+$/i.test(raw);
  const isAdr = /^ADR-\d{3,4}$/i.test(raw);
  const isSpec = /^openspec\/specs\//i.test(raw);
  const upper = raw.toUpperCase();
  const specSlug = isSpec
    ? raw.replace(/^openspec\/specs\//i, "").replace(/\/spec\.md$/i, "").toLowerCase()
    : "";
  const isDoc = isAdr || isSpec;

  const flowLink = isCtx
    ? `entity:${upper}`
    : isAdr
      ? `doc:${upper.toLowerCase()}`
      : `doc:openspec/specs/${specSlug}`;

  const displayLabel = isCtx || isAdr ? upper : raw;

  return (
    <button
      key={key}
      type="button"
      data-flow-link={flowLink}
      data-entity-ref-kind={variant}
      onClick={(e) => {
        e.stopPropagation();
        if (isCtx) {
          nav.openTask(upper);
        } else if (isAdr) {
          nav.openKnowledge({ docQuery: upper });
        } else {
          nav.openKnowledge({ docQuery: `openspec/specs/${specSlug}` });
        }
      }}
      className={cn(
        variant === "code"
          ? "inline rounded-[5px] border px-1.5 py-0.5 font-mono text-[12px] font-medium underline decoration-dotted underline-offset-[3px] transition-colors duration-150 cursor-pointer"
          : "inline rounded-sm px-0.5 font-mono text-[0.91em] font-medium underline decoration-dotted underline-offset-[3px] transition-colors duration-150 cursor-pointer",
        "focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--ring)]",
        variant === "code"
          ? isDoc
            ? "border-l2-border/75 bg-l2-bg/45 text-l2-fg hover:bg-l2-bg/80 hover:decoration-solid"
            : "border-border-subtle bg-surface-subtle/80 text-foreground hover:border-l1-border hover:bg-l1-bg/65 hover:text-l1-fg hover:decoration-solid"
          : isDoc
            ? "text-l2-fg hover:bg-l2-bg/70 hover:decoration-solid"
            : "text-foreground hover:bg-l1-bg/70 hover:text-l1-fg hover:decoration-solid",
      )}
    >
      {displayLabel}
    </button>
  );
}

function linkifyNode(
  node: React.ReactNode,
  nav: DeskNavigator | null,
  keyPrefix = "",
): React.ReactNode {
  if (!nav || node == null || typeof node === "boolean") return node;

  if (typeof node === "string") {
    INLINE_REF_RE.lastIndex = 0;
    if (!INLINE_REF_RE.test(node)) return node;
    INLINE_REF_RE.lastIndex = 0;

    const parts: React.ReactNode[] = [];
    let last = 0;
    let idx = 0;

    for (const match of node.matchAll(INLINE_REF_RE)) {
      const start = match.index ?? 0;
      const raw = match[0];
      if (start > last) {
        parts.push(node.slice(last, start));
      }

      parts.push(renderEntityRefButton(raw, nav, `${keyPrefix}-ref-${idx++}`, "inline"));

      last = start + raw.length;
    }

    if (last < node.length) {
      parts.push(node.slice(last));
    }
    return parts;
  }

  if (Array.isArray(node)) {
    return node.map((child, i) => linkifyNode(child, nav, `${keyPrefix}-${i}`));
  }

  if (React.isValidElement<{ children?: React.ReactNode }>(node)) {
    if (
      (typeof node.type === "string" && SKIP_LINKIFY_TAGS.has(node.type)) ||
      node.type === MarkdownLink
    ) {
      return node;
    }
    if (node.props.children !== undefined) {
      return React.cloneElement(node, {
        children: linkifyNode(node.props.children, nav, `${keyPrefix}-el`),
      });
    }
  }

  return node;
}

const InBlockquoteContext = React.createContext(false);

interface MarkdownCodeNode {
  position?: {
    start?: { offset?: number };
    end?: { offset?: number };
  };
}

function matchServerPlanBlock(
  blocks: ProposalPlanBlockMatch[],
  cleaned: string,
  node: MarkdownCodeNode | undefined,
  rawCode: string,
): ProposalPlanBlockMatch | null {
  const start = node?.position?.start?.offset;
  const end = node?.position?.end?.offset;
  if (typeof start === "number" && typeof end === "number") {
    const slice = cleaned.slice(start, end);
    if (!slice.trimStart().startsWith("```")) return null;
    for (const block of blocks) {
      if (
        start >= block.start &&
        start <= block.end &&
        end <= block.end + 2 &&
        /^[ \t]*$/.test(cleaned.slice(block.start, start))
      ) {
        return block;
      }
    }
    return null;
  }
  const normalized = rawCode.trim();
  return blocks.find((b) => b.rawPayload.trim() === normalized) ?? null;
}

interface FileMarkdownOptions {
  link: typeof MarkdownLink;
  code: React.ComponentType<{ text: string; language?: string }>;
}

function MarkdownPreBlock({
  node,
  children,
  cleaned,
  blocks,
  allowOneClickPlanDraft,
  serverBlockAlreadyExtracted,
  renderFileCode: RenderFileCode,
}: {
  node?: MarkdownCodeNode;
  children?: React.ReactNode;
  cleaned: string;
  blocks: ProposalPlanBlockMatch[];
  allowOneClickPlanDraft: boolean;
  serverBlockAlreadyExtracted: boolean;
  renderFileCode?: FileMarkdownOptions["code"];
}) {
  const inBlockquote = React.useContext(InBlockquoteContext);
  const child = React.Children.count(children) === 1
    ? (React.Children.only(children) as React.ReactElement<{
        className?: string;
        children?: React.ReactNode;
      }>)
    : null;
  const langTokens = (child?.props?.className ?? "").split(/\s+/).filter(Boolean);
  const isExactVrnPlan = langTokens.includes("language-vrn-plan");
  const isMermaid = langTokens.includes("language-mermaid");
  const langToken = langTokens.find((t) => t.startsWith("language-"));
  const language = langToken ? langToken.slice("language-".length) : undefined;

  const rawCode =
    typeof child?.props?.children === "string"
      ? child.props.children
      : Array.isArray(child?.props?.children)
        ? child.props.children.join("")
        : "";

  if (RenderFileCode) {
    return <MarkdownCodeBlock language={language} rawCode={rawCode}>
      <RenderFileCode text={rawCode} language={language} />
    </MarkdownCodeBlock>;
  }

  if (isMermaid) {
    return (
      <React.Suspense fallback={null}>
        <LazyMermaidBlock code={rawCode} />
      </React.Suspense>
    );
  }

  if (!isExactVrnPlan || inBlockquote) {
    return (
      <MarkdownCodeBlock language={language} rawCode={rawCode}>
        {children}
      </MarkdownCodeBlock>
    );
  }

  const matched = matchServerPlanBlock(blocks, cleaned, node, rawCode);
  const totalServerBlocks = blocks.length + (serverBlockAlreadyExtracted ? 1 : 0);

  if (matched) {
    const effectiveIndex = matched.index + (serverBlockAlreadyExtracted ? 1 : 0);
    const role: PlanDraftBlockRole =
      effectiveIndex === 0 ? "server-selected" : "server-ignored";
    return (
      <PlanDraftBlock
        parsed={matched.parsed}
        rawCode={matched.parsed.ok ? rawCode : matched.rawPayload}
        role={role}
        blockNumber={effectiveIndex + 1}
        totalServerBlocks={totalServerBlocks}
        allowOneClickPlanDraft={allowOneClickPlanDraft}
      />
    );
  }

  return (
    <PlanDraftBlock
      parsed={parseProposalPlanDraftPayload(rawCode)}
      rawCode={rawCode}
      role="non-server-fence"
      totalServerBlocks={totalServerBlocks}
      allowOneClickPlanDraft={allowOneClickPlanDraft}
    />
  );
}

const INDENTED_PLAN_FENCE_RE = /^(?: {4,}| *\t)/;

function normalizeIndentedPlanBlocks(
  raw: string,
  blocks: ProposalPlanBlockMatch[],
): { text: string; blocks: ProposalPlanBlockMatch[] } {
  let out = "", cursor = 0, changed = false;
  for (const b of blocks) {
    if (!INDENTED_PLAN_FENCE_RE.test(raw.slice(b.start, b.end))) continue;
    const sep = b.rawPayload === "" || b.rawPayload.endsWith("\n") ? "" : "\n";
    out += `${raw.slice(cursor, b.start)}\`\`\`vrn-plan\n${b.rawPayload}${sep}\`\`\``;
    cursor = b.end;
    changed = true;
  }
  if (!changed) return { text: raw, blocks };
  const text = out + raw.slice(cursor);
  return { text, blocks: extractProposalPlanDraft(text).blocks };
}

interface MarkdownProseProps {
  content: string;
  className?: string;
  allowOneClickPlanDraft?: boolean;
  serverBlockAlreadyExtracted?: boolean;
  stripFrontmatter?: boolean;
  filePreview?: FileMarkdownOptions;
}

export const MarkdownProse = React.memo(function MarkdownProse({
  content,
  className,
  allowOneClickPlanDraft = false,
  serverBlockAlreadyExtracted = false,
  stripFrontmatter = true,
  filePreview,
}: MarkdownProseProps) {
  const nav = useDeskNav();
  const { text: cleaned, blocks: draftBlocks } = React.useMemo(() => {
    const base = stripFrontmatter ? content.replace(FRONTMATTER_RE, "") : content;
    return filePreview
      ? { text: base, blocks: [] as ProposalPlanBlockMatch[] }
      : normalizeIndentedPlanBlocks(base, extractProposalPlanDraft(base).blocks);
  }, [content, stripFrontmatter, filePreview]);

  return (
    <div
      data-slot="markdown-prose"
      className={cn(
        "min-w-0 max-w-full break-words [overflow-wrap:anywhere] space-y-3 text-[13.5px] leading-[1.7] text-foreground-secondary",
        "[&_h1]:font-heading [&_h1]:text-[17.5px] [&_h1]:font-semibold [&_h1]:tracking-[-0.02em] [&_h1]:text-foreground [&_h1]:pt-2 [&_h1]:first:pt-0",
        "[&_h2]:font-heading [&_h2]:text-[15px] [&_h2]:font-semibold [&_h2]:tracking-[-0.015em] [&_h2]:text-foreground [&_h2]:pt-2 [&_h2]:first:pt-0",
        "[&_h3]:font-heading [&_h3]:text-[13.5px] [&_h3]:font-semibold [&_h3]:text-foreground [&_h3]:pt-1 [&_h3]:first:pt-0",
        "[&_h4]:text-[13px] [&_h4]:font-semibold [&_h4]:text-foreground [&_h4]:pt-1",
        "[&_strong]:font-semibold [&_strong]:text-foreground",
        "[&_hr]:my-4 [&_hr]:border-border-subtle",
        "[&_ul]:list-disc [&_ul]:pl-5 [&_ul]:space-y-1.5 [&_ul_ul]:mt-1",
        "[&_ol]:list-decimal [&_ol]:pl-5 [&_ol]:space-y-1.5 [&_ol_ol]:mt-1",
        "[&_li::marker]:text-muted-foreground/70",
        "[&_blockquote]:border-l-2 [&_blockquote]:border-border-strong [&_blockquote]:bg-surface-subtle/35 [&_blockquote]:rounded-r-lg [&_blockquote]:py-1.5 [&_blockquote]:pl-3.5 [&_blockquote]:pr-3 [&_blockquote]:italic [&_blockquote]:text-muted-foreground",
        "[&_code]:rounded-[5px] [&_code]:border [&_code]:border-border-subtle [&_code]:bg-surface-subtle/80 [&_code]:px-1.5 [&_code]:py-0.5 [&_code]:font-mono [&_code]:text-[12px] [&_code]:text-foreground",
        "[&_pre]:overflow-x-auto [&_pre]:rounded-xl [&_pre]:border [&_pre]:border-border-subtle [&_pre]:bg-surface-subtle/60 [&_pre]:p-3.5 [&_pre]:text-[12px] [&_pre]:leading-relaxed [&_pre_code]:border-0 [&_pre_code]:bg-transparent [&_pre_code]:p-0",
        "[&_a]:text-foreground [&_a]:underline [&_a]:decoration-border-strong [&_a]:underline-offset-[3px] [&_a]:transition-colors hover:[&_a]:decoration-foreground",
        "[&_input[type=checkbox]]:mr-1.5 [&_input[type=checkbox]]:accent-primary",
        className,
      )}
    >
      <ReactMarkdown
        remarkPlugins={[remarkGfm]}
        components={{
          a: filePreview?.link ?? MarkdownLink,
          img: filePreview ? ({ alt }) => <span>{alt}</span> : undefined,
          p: ({ children }) => <p>{linkifyNode(children, nav, "p")}</p>,
          li: ({ children }) => <li>{linkifyNode(children, nav, "li")}</li>,
          td: ({ children }) => (
            <td className="border-b border-border-subtle px-2.5 py-1.5 align-top">
              {linkifyNode(children, nav, "td")}
            </td>
          ),
          th: ({ children }) => (
            <th className="border-b border-border bg-surface-subtle/50 px-2.5 py-1.5 text-left text-[12px] font-medium text-foreground">
              {linkifyNode(children, nav, "th")}
            </th>
          ),
          table: ({ children }) => (
            <div className="w-full overflow-x-auto rounded-lg border border-border-subtle">
              <table className="w-full border-collapse text-[12.5px]">{children}</table>
            </div>
          ),
          blockquote: ({ children }) => (
            <InBlockquoteContext.Provider value={true}>
              <blockquote>{linkifyNode(children, nav, "bq")}</blockquote>
            </InBlockquoteContext.Provider>
          ),
          pre: ({ node, children }) => (
            <MarkdownPreBlock
              node={node as MarkdownCodeNode | undefined}
              cleaned={cleaned}
              blocks={draftBlocks}
              allowOneClickPlanDraft={allowOneClickPlanDraft}
              serverBlockAlreadyExtracted={serverBlockAlreadyExtracted}
              renderFileCode={filePreview?.code}
            >
              {children}
            </MarkdownPreBlock>
          ),
          code: ({ className: codeClassName, children, ...rest }) => {
            const rawText =
              typeof children === "string"
                ? children
                : Array.isArray(children) &&
                    children.length === 1 &&
                    typeof children[0] === "string"
                  ? children[0]
                  : null;
            if (
              nav &&
              !codeClassName &&
              rawText !== null &&
              !rawText.includes("\n") &&
              EXACT_ENTITY_CODE_RE.test(rawText)
            ) {
              return renderEntityRefButton(rawText, nav, `code-${rawText}`, "code");
            }
            return (
              <code className={codeClassName} {...rest}>
                {children}
              </code>
            );
          },
        }}
      >
        {cleaned}
      </ReactMarkdown>
    </div>
  );
});
