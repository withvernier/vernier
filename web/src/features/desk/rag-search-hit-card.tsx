import { ArrowRight, Check, Copy, FileText } from "lucide-react";
import type { RAGAuthority, RAGReadResponse, RAGSearchHit } from "@/api/desk/rag";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { MarkdownProse } from "@/components/ui/markdown";
import { VernierURIBadge } from "@/components/ui/vernier-uri-badge";
import { cn } from "@/lib/cn";
import { t } from "@/lib/i18n";
import { stripMarkdownInline } from "@/lib/strip-markdown";
import { ScrollFade } from "@/lib/use-scroll-fade";
import { parseVernierUri, type ResourceRef, VernierUriError } from "@/lib/vernier-uri";

export const RAG_AUTHORITY_META: Record<
  RAGAuthority,
  { label: string; option: string; variant: "info" | "default" | "neutral" | "outline" }
> = {
  1: { get label() { return t("rag.auth1Label"); }, get option() { return t("rag.auth1Option"); }, variant: "info" },
  2: { get label() { return t("rag.auth2Label"); }, get option() { return t("rag.auth2Option"); }, variant: "default" },
  3: { get label() { return t("rag.auth3Label"); }, get option() { return t("rag.auth3Option"); }, variant: "neutral" },
  4: { get label() { return t("rag.auth4Label"); }, get option() { return t("rag.auth4Option"); }, variant: "outline" },
};

export function formatRAGScore(score: number): string {
  if (!Number.isFinite(score)) return "0.00";
  return score >= 0.01 || score === 0 ? score.toFixed(2) : score.toFixed(3);
}

export function cleanRAGSnippet(raw: string): string {
  if (!raw) return "";
  const withoutHtml = raw
    .replace(/<!--[\s\S]*?-->/g, " ")
    .replace(/<\/?[a-zA-Z][a-zA-Z0-9-]*(?:\s[^<>]*)?\/?>/g, " ");
  return stripMarkdownInline(withoutHtml);
}

function isMarkdownRAGPreview(uri: string, content: string): boolean {
  const clean = uri.split("#")[0]?.split("?")[0]?.toLowerCase() ?? "";
  if (clean.endsWith(".md") || clean.endsWith(".mdx") || clean.endsWith(".markdown")) {
    return true;
  }
  return /^#{1,6}\s|^```/m.test(content);
}

export function ragResourceFromUri(uri: string): ResourceRef | undefined {
  if (!/^vernier:\/\//i.test(uri)) return undefined;

  try {
    const { authority, kind, object_id, project } = parseVernierUri(uri);
    if (kind === "knowledge_document" && authority.kind === "instance" && project?.startsWith("id/")) {
      return { kind, object_id, instance_id: authority.value, project_id: project.slice(3) };
    }
  } catch (error) {
    if (!(error instanceof VernierUriError)) throw error;
  }
  return undefined;
}

export interface RAGSearchHitCardProps {
  hit: RAGSearchHit;
  copiedUri: string | null;
  preview: RAGReadResponse | null;
  loadingUri: string | null;
  onCopyUri: (uri: string) => void;
  onToggleRead: (uri: string) => void;
  onOpenDoc?: (uri: string) => void;
}

export function RAGSearchHitCard({
  hit,
  copiedUri,
  preview,
  loadingUri,
  onCopyUri,
  onToggleRead,
  onOpenDoc,
}: RAGSearchHitCardProps) {
  const auth = RAG_AUTHORITY_META[hit.authority] ?? RAG_AUTHORITY_META[4];
  const resource = ragResourceFromUri(hit.uri);
  // The Desk document sheet takes legacy RAG queries. The badge opens v3 resources.
  const openLegacyDoc = resource ? undefined : onOpenDoc;
  const isExpanded = preview?.uri === hit.uri;
  const isLoading = loadingUri === hit.uri;
  const isCopied = copiedUri === hit.uri;
  const previewText = preview?.content ?? "";
  const renderMarkdown = isExpanded && previewText.length > 0 && isMarkdownRAGPreview(hit.uri, previewText);
  const sectionPath = hit.section_path.trim();
  const eyebrowLabel = sectionPath ? `${hit.source_key} · ${sectionPath}` : hit.source_key;
  const snippet = cleanRAGSnippet(hit.snippet);

  const cardBody = (
    <>
      <div className="flex w-full items-center justify-between gap-2">
        <span className="min-w-0 truncate font-mono text-[11px] font-medium text-muted-foreground">
          {eyebrowLabel}
        </span>
        {openLegacyDoc && (
          <span className="inline-flex shrink-0 items-center gap-1 text-[10.5px] text-muted-foreground opacity-0 transition-opacity group-hover:opacity-100 group-focus-within:opacity-100">
            {t("knowledge.openBeside")}
            <ArrowRight className="size-3" />
          </span>
        )}
      </div>
      <div
        data-rag-open-title={openLegacyDoc ? hit.uri : undefined}
        className="text-[13px] font-semibold leading-snug text-foreground"
      >
        {hit.title}
      </div>
      <div className="flex flex-wrap items-center gap-1">
        <Badge variant="neutral" data-knowledge-source={hit.source_key}>{hit.source_key}</Badge>
        <Badge variant={hit.trust === "trusted" ? "success" : "warning"} data-rag-trust={hit.trust}>{hit.trust}</Badge>
        <Badge variant={auth.variant}>{auth.label}</Badge>
        <Badge variant="outline" mono>{formatRAGScore(hit.score)}</Badge>
      </div>
      {snippet && (
        <p className="line-clamp-2 text-[12px] leading-snug text-muted-foreground">
          {snippet}
        </p>
      )}
    </>
  );

  return (
    <div
      data-rag-hit={hit.uri}
      className={cn(
        "group flex flex-col rounded-xl border border-border bg-surface coss-panel transition-all",
        openLegacyDoc && "hover:border-border-strong hover:bg-surface-subtle/40",
      )}
    >
      {openLegacyDoc ? (
        <button
          type="button"
          data-rag-open-uri={hit.uri}
          onClick={() => openLegacyDoc(hit.uri)}
          className="flex w-full cursor-pointer flex-col gap-1 px-3.5 pt-2.5 pb-1.5 text-left"
        >
          {cardBody}
        </button>
      ) : (
        <div className="flex w-full flex-col gap-1 px-3.5 pt-2.5 pb-1.5 text-left">
          {cardBody}
        </div>
      )}
      <div className="flex flex-wrap items-center justify-between gap-2 px-3.5 pt-1 pb-2.5">
        {resource ? (
          <VernierURIBadge resource={resource} />
        ) : (
          <span className="min-w-0 flex-1 truncate font-mono text-[10.5px] text-muted-foreground/75">{hit.uri}</span>
        )}
        <div className="flex shrink-0 items-center gap-1">
          {!resource && (
            <Button variant="ghost" size="xs" data-rag-copy-uri={hit.uri} onClick={() => onCopyUri(hit.uri)}>
              {isCopied ? <Check className="size-3" /> : <Copy className="size-3" />}
              {isCopied ? t("common.copied") : t("rag.copyUri")}
            </Button>
          )}
          <Button variant="ghost" size="xs" data-rag-read-uri={hit.uri} disabled={isLoading} onClick={() => onToggleRead(hit.uri)}>
            <FileText className="size-3" />
            {isLoading ? t("rag.loadingShort") : isExpanded ? t("common.hide") : t("rag.sectionBtn")}
          </Button>
        </div>
      </div>
      {isExpanded && (
        <div data-rag-preview={hit.uri} className="mx-3.5 mb-2.5 space-y-1.5 rounded-lg border border-border-subtle bg-surface-subtle/50 p-3">
          <div className="flex items-center justify-between gap-2 font-mono text-[10.5px] text-muted-foreground">
            <span>sha:{preview.content_sha256.slice(0, 12)}</span>
            {preview.tainted && <Badge variant="warning">tainted</Badge>}
          </div>
          <ScrollFade fadeSize={16} className="max-h-60 overflow-y-auto break-words text-[12.5px] leading-relaxed text-foreground-secondary [overflow-wrap:anywhere]">
            {renderMarkdown ? (
              <MarkdownProse content={previewText} className="text-[12.5px]" />
            ) : (
              <div className="whitespace-pre-wrap">{previewText || t("rag.emptyContent")}</div>
            )}
          </ScrollFade>
        </div>
      )}
    </div>
  );
}
