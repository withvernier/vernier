import * as React from "react";
import ReactMarkdown, { type Components } from "react-markdown";
import remarkGfm from "remark-gfm";
import { MarkdownCodeBlock } from "@/components/ui/markdown-code-block";
import {
  classifyEntityRef,
  extractReactNodeText,
  findInlineEntityRefs,
  handleMarkdownLinkClick,
  matchServerPlanBlock,
  normalizeIndentedPlanBlocks,
  resolveMarkdownLink,
  resolveRepositoryFileLink,
  resolveTableCellStyle,
  stripYamlFrontmatter,
  type EntityRefDescriptor,
  type MarkdownCodeNode,
  type MarkdownLinkClickEvent,
  type MarkdownLinkTarget,
} from "@/components/ui/markdown-helpers";
import { PlanDraftBlock, type PlanDraftBlockRole } from "@/components/ui/plan-draft-block";
import { TaskFileLink } from "@/components/ui/task-file-link";
import { cn } from "@/lib/cn";
import { useDeskNav, type DeskNavigator } from "@/lib/nav-graph";
import {
  extractProposalPlanDraft,
  parseProposalPlanDraftPayload,
  type ProposalPlanBlockMatch,
} from "@/lib/proposal-plan-draft";

export {
  handleMarkdownLinkClick,
  resolveMarkdownLink,
  stripYamlFrontmatter,
  type MarkdownLinkClickEvent,
  type MarkdownLinkTarget,
};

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

export interface MarkdownLinkProps {
  href?: string;
  children?: React.ReactNode;
  id?: string;
  className?: string;
  "aria-describedby"?: string;
  "aria-label"?: string;
  "data-footnote-ref"?: string | boolean;
  "data-footnote-backref"?: string | boolean;
}

interface FileMarkdownOptions {
  link: React.ComponentType<MarkdownLinkProps>;
  code: React.ComponentType<{ text: string; language?: string }>;
}

interface MarkdownRenderState {
  cleaned: string;
  blocks: ProposalPlanBlockMatch[];
  allowOneClickPlanDraft: boolean;
  serverBlockAlreadyExtracted: boolean;
  filePreview?: FileMarkdownOptions;
  nav: DeskNavigator | null;
}

const InLinkContext = React.createContext(false);
const InPreContext = React.createContext(false);
const InBlockquoteContext = React.createContext(false);
const MarkdownRenderContext = React.createContext<MarkdownRenderState>({
  cleaned: "",
  blocks: [],
  allowOneClickPlanDraft: false,
  serverBlockAlreadyExtracted: false,
  nav: null,
});

export function MarkdownLink({
  href,
  children,
  id,
  className,
  "aria-describedby": ariaDescribedBy,
  "aria-label": ariaLabel,
  "data-footnote-ref": dataFootnoteRef,
  "data-footnote-backref": dataFootnoteBackref,
}: MarkdownLinkProps) {
  const nav = useDeskNav();
  const target = resolveMarkdownLink(href);

  const wrappedChildren = (
    <InLinkContext.Provider value={true}>{children}</InLinkContext.Provider>
  );

  if (target.kind === "file") {
    return <TaskFileLink id={target.id}>{wrappedChildren}</TaskFileLink>;
  }

  const source = resolveRepositoryFileLink(href, target, Boolean(nav?.openFile));
  if (source) {
    return (
      <button
        type="button"
        data-markdown-link-kind="repository-file"
        className="inline text-l2-fg underline decoration-dotted underline-offset-2"
        onClick={(event) => {
          event.stopPropagation();
          nav?.openFile?.(source);
        }}
      >
        {wrappedChildren}
      </button>
    );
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
        {wrappedChildren}
      </a>
    );
  }

  if (target.kind === "footnote") {
    return (
      <a
        href={target.href}
        id={id}
        className={className}
        aria-describedby={ariaDescribedBy}
        aria-label={ariaLabel}
        data-footnote-ref={dataFootnoteRef}
        data-footnote-backref={dataFootnoteBackref}
        data-markdown-link-kind="footnote"
        onClick={(e) => handleMarkdownLinkClick(target, e, nav)}
      >
        {wrappedChildren}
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
        {wrappedChildren}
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
        {wrappedChildren}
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
      {wrappedChildren}
    </a>
  );
}

function renderEntityRefButton(
  descriptor: EntityRefDescriptor,
  nav: DeskNavigator,
  key: string,
  variant: "inline" | "code" = "inline",
): React.ReactElement {
  const isDoc = descriptor.kind !== "task";

  return (
    <button
      key={key}
      type="button"
      data-flow-link={descriptor.flowLink}
      data-entity-ref-kind={variant}
      onClick={(e) => {
        e.stopPropagation();
        if (descriptor.kind === "task") {
          nav.openTask(descriptor.target);
        } else {
          nav.openKnowledge({ docQuery: descriptor.target });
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
      {descriptor.displayLabel}
    </button>
  );
}

function MarkdownAnchor({
  node: _node,
  ...props
}: MarkdownLinkProps & { node?: unknown }) {
  const { filePreview } = React.useContext(MarkdownRenderContext);
  const LinkComponent = filePreview?.link ?? MarkdownLink;
  return (
    <InLinkContext.Provider value={true}>
      <LinkComponent {...props} />
    </InLinkContext.Provider>
  );
}

function MarkdownCode({
  node: _node,
  className: codeClassName,
  children,
  ...rest
}: React.HTMLAttributes<HTMLElement> & { node?: unknown }) {
  const { nav } = React.useContext(MarkdownRenderContext);
  const inLink = React.useContext(InLinkContext);
  const inPre = React.useContext(InPreContext);
  const rawText =
    typeof children === "string"
      ? children
      : Array.isArray(children) &&
          children.length === 1 &&
          typeof children[0] === "string"
        ? children[0]
        : null;

  if (nav && !inLink && !inPre && !codeClassName && rawText !== null && !rawText.includes("\n")) {
    const descriptor = classifyEntityRef(rawText);
    if (descriptor) {
      return renderEntityRefButton(descriptor, nav, `code-${rawText}`, "code");
    }
  }

  return (
    <code className={codeClassName} {...rest}>
      {children}
    </code>
  );
}

function MarkdownPreBlock({
  node,
  children,
}: {
  node?: MarkdownCodeNode;
  children?: React.ReactNode;
}) {
  const {
    cleaned,
    blocks,
    allowOneClickPlanDraft,
    serverBlockAlreadyExtracted,
    filePreview,
  } = React.useContext(MarkdownRenderContext);
  const inBlockquote = React.useContext(InBlockquoteContext);
  const RenderFileCode = filePreview?.code;

  const child =
    React.Children.count(children) === 1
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
  const rawCode = extractReactNodeText(child?.props?.children);

  if (RenderFileCode) {
    return (
      <MarkdownCodeBlock language={language} rawCode={rawCode}>
        <RenderFileCode text={rawCode} language={language} />
      </MarkdownCodeBlock>
    );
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
      <InPreContext.Provider value={true}>
        <MarkdownCodeBlock language={language} rawCode={rawCode}>
          {children}
        </MarkdownCodeBlock>
      </InPreContext.Provider>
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

const SKIP_LINKIFY_TYPES = new Set<unknown>([
  "code",
  "pre",
  "a",
  "button",
  "area",
  "base",
  "br",
  "col",
  "embed",
  "hr",
  "img",
  "input",
  "link",
  "meta",
  "param",
  "source",
  "track",
  "wbr",
  MarkdownLink,
  MarkdownAnchor,
  MarkdownCode,
  MarkdownPreBlock,
]);

function linkifyNode(
  node: React.ReactNode,
  nav: DeskNavigator | null,
  keyPrefix = "",
): React.ReactNode {
  if (!nav || node == null || typeof node === "boolean") return node;

  if (typeof node === "string") {
    const matches = findInlineEntityRefs(node);
    if (matches.length === 0) return node;

    const parts: React.ReactNode[] = [];
    let last = 0;

    for (let idx = 0; idx < matches.length; idx += 1) {
      const match = matches[idx];
      if (match.start > last) {
        parts.push(node.slice(last, match.start));
      }
      parts.push(
        renderEntityRefButton(match.descriptor, nav, `${keyPrefix}-ref-${idx}`, "inline"),
      );
      last = match.end;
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
    if (SKIP_LINKIFY_TYPES.has(node.type)) {
      return node;
    }
    if (node.props.children != null) {
      const nextChildren = linkifyNode(node.props.children, nav, `${keyPrefix}-el`);
      if (nextChildren !== node.props.children) {
        return React.cloneElement(node, { children: nextChildren });
      }
    }
  }

  return node;
}

const REMARK_PLUGINS = [remarkGfm];
const MemoizedReactMarkdown = React.memo(ReactMarkdown);

function MarkdownParagraph({ children }: React.HTMLAttributes<HTMLParagraphElement>) {
  const { nav } = React.useContext(MarkdownRenderContext);
  return <p>{linkifyNode(children, nav, "p")}</p>;
}

function MarkdownListItem({ id, className, children }: React.LiHTMLAttributes<HTMLLIElement>) {
  const { nav } = React.useContext(MarkdownRenderContext);
  return <li id={id} className={className}>{linkifyNode(children, nav, "li")}</li>;
}

function MarkdownTableCell({ style, align, children }: React.TdHTMLAttributes<HTMLTableCellElement>) {
  const { nav } = React.useContext(MarkdownRenderContext);
  return (
    <td style={resolveTableCellStyle(style, align)} className="border-b border-border-subtle px-2.5 py-1.5 align-top">
      {linkifyNode(children, nav, "td")}
    </td>
  );
}

function MarkdownTableHeader({ style, align, children }: React.ThHTMLAttributes<HTMLTableCellElement>) {
  const { nav } = React.useContext(MarkdownRenderContext);
  const cellStyle = resolveTableCellStyle(style, align);
  return (
    <th
      style={cellStyle}
      className={cn(
        "border-b border-border bg-surface-subtle/50 px-2.5 py-1.5 text-[12px] font-medium text-foreground",
        !cellStyle?.textAlign && "text-left",
      )}
    >
      {linkifyNode(children, nav, "th")}
    </th>
  );
}

function MarkdownTable({ children }: React.TableHTMLAttributes<HTMLTableElement>) {
  return (
    <div className="w-full overflow-x-auto rounded-lg border border-border-subtle">
      <table className="w-full border-collapse text-[12.5px]">{children}</table>
    </div>
  );
}

function MarkdownBlockquote({ children }: React.BlockquoteHTMLAttributes<HTMLQuoteElement>) {
  const { nav } = React.useContext(MarkdownRenderContext);
  return (
    <InBlockquoteContext.Provider value={true}>
      <blockquote>{linkifyNode(children, nav, "bq")}</blockquote>
    </InBlockquoteContext.Provider>
  );
}

function MarkdownFilePreviewImg({ alt }: React.ImgHTMLAttributes<HTMLImageElement>) {
  return <span>{alt}</span>;
}

const MARKDOWN_COMPONENTS: Components = {
  a: MarkdownAnchor,
  p: MarkdownParagraph,
  li: MarkdownListItem,
  td: MarkdownTableCell,
  th: MarkdownTableHeader,
  table: MarkdownTable,
  blockquote: MarkdownBlockquote,
  pre: MarkdownPreBlock,
  code: MarkdownCode,
};

const FILE_PREVIEW_MARKDOWN_COMPONENTS: Components = {
  ...MARKDOWN_COMPONENTS,
  img: MarkdownFilePreviewImg,
};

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
    const base = stripFrontmatter ? stripYamlFrontmatter(content) : content;
    return filePreview
      ? { text: base, blocks: [] as ProposalPlanBlockMatch[] }
      : normalizeIndentedPlanBlocks(base, extractProposalPlanDraft(base).blocks);
  }, [content, stripFrontmatter, filePreview]);

  const renderState = React.useMemo<MarkdownRenderState>(
    () => ({
      cleaned,
      blocks: draftBlocks,
      allowOneClickPlanDraft,
      serverBlockAlreadyExtracted,
      filePreview,
      nav,
    }),
    [cleaned, draftBlocks, allowOneClickPlanDraft, serverBlockAlreadyExtracted, filePreview, nav],
  );
  const components = filePreview ? FILE_PREVIEW_MARKDOWN_COMPONENTS : MARKDOWN_COMPONENTS;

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
      <MarkdownRenderContext.Provider value={renderState}>
        <MemoizedReactMarkdown remarkPlugins={REMARK_PLUGINS} components={components}>
          {cleaned}
        </MemoizedReactMarkdown>
      </MarkdownRenderContext.Provider>
    </div>
  );
});
