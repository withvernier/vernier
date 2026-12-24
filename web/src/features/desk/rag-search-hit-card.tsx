import { BookOpen, Check, Copy, FileText } from "lucide-react";
import type { RAGAuthority, RAGReadResponse, RAGSearchHit } from "@/api/desk/rag";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { MarkdownProse } from "@/components/ui/markdown";
import { VernierURIBadge } from "@/components/ui/vernier-uri-badge";
import { t } from "@/lib/i18n";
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

  return (
    <div data-rag-hit={hit.uri} className="space-y-1.5 rounded-xl border border-border bg-surface p-3 coss-panel">
      <div className="flex items-start justify-between gap-2">
        <div className="min-w-0">
          {openLegacyDoc ? (
            <button
              type="button"
              data-rag-open-title={hit.uri}
              onClick={() => openLegacyDoc(hit.uri)}
              className="block max-w-full cursor-pointer text-left text-[13px] font-medium leading-snug text-foreground hover:underline"
            >
              {hit.title}
            </button>
          ) : (
            <div className="text-[13px] font-medium leading-snug text-foreground">{hit.title}</div>
          )}
          <div className="truncate font-mono text-[11px] text-muted-foreground">
            {hit.section_path}
          </div>
        </div>
        <div className="flex flex-wrap items-center justify-end gap-1">
          <Badge variant="neutral" data-knowledge-source={hit.source_key}>{hit.source_key}</Badge>
          <Badge variant={hit.trust === "trusted" ? "success" : "warning"} data-rag-trust={hit.trust}>{hit.trust}</Badge>
          <Badge variant={auth.variant}>{auth.label}</Badge>
          <Badge variant="outline" mono>{formatRAGScore(hit.score)}</Badge>
        </div>
      </div>
      {hit.snippet && <p className="line-clamp-3 text-[12px] leading-relaxed text-muted-foreground">{hit.snippet}</p>}
      <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
        {resource ? (
          <VernierURIBadge resource={resource} />
        ) : (
          <span className="min-w-0 flex-1 truncate font-mono text-[10.5px] text-muted-foreground/80">{hit.uri}</span>
        )}
        <div className="flex shrink-0 items-center gap-1">
          {!resource && (
            <Button variant="ghost" size="xs" data-rag-copy-uri={hit.uri} onClick={() => onCopyUri(hit.uri)}>
              {isCopied ? <Check className="size-3" /> : <Copy className="size-3" />}
              {isCopied ? t("common.copied") : t("rag.copyUri")}
            </Button>
          )}
          <Button variant="outline" size="xs" data-rag-read-uri={hit.uri} disabled={isLoading} onClick={() => onToggleRead(hit.uri)}>
            <FileText className="size-3" />
            {isLoading ? t("rag.loadingShort") : isExpanded ? t("common.hide") : t("rag.sectionBtn")}
          </Button>
          {openLegacyDoc && (
            <Button variant="outline" size="xs" data-rag-open-uri={hit.uri} onClick={() => openLegacyDoc(hit.uri)}>
              <BookOpen className="size-3" />
              {t("common.open")}
            </Button>
          )}
        </div>
      </div>
      {isExpanded && (
        <div data-rag-preview={hit.uri} className="mt-2 space-y-1.5 rounded-lg border border-border-subtle bg-surface-subtle/50 p-3">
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
