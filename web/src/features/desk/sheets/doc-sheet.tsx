import * as React from "react";
import { BookOpen, X } from "lucide-react";
import { toString as markdownText } from "mdast-util-to-string";
import remarkGfm from "remark-gfm";
import remarkParse from "remark-parse";
import { unified } from "unified";
import { EXIT, visit } from "unist-util-visit";
import { getRAGRead, type RAGReadResponse } from "@/api/desk/rag";
import { SelectionToolbar } from "@/components/dice/selection-toolbar";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { EmptyState } from "@/components/ui/empty-state";
import { MarkdownProse, stripYamlFrontmatter } from "@/components/ui/markdown";
import { Tooltip } from "@/components/ui/tooltip";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import { InteractiveC4Map } from "@/features/desk/c4-node-sheet";
import { RAG_AUTHORITY_META } from "@/features/desk/knowledge-rag-section";
import type {
  EdgeKind,
  GraphNode,
  RealityGraph,
} from "@/lib/reality-graph";
import { useScrollFadeCallback } from "@/lib/use-scroll-fade";
import { usePreserveSheetScroll } from "@/lib/use-sheet-scroll";
import { normalizeSpecSlug, useDeskNav } from "@/lib/nav-graph";
import { type Locale, useLocale, useT } from "@/lib/i18n";
import { humanDocStatusMeta } from "./sheet-labels";
import { SheetActions } from "./sheet-actions";
import { useIndexedDoc } from "./use-indexed-doc";
import {
  DocDriftForm,
  DocRelatedScope,
  DocRequirements,
  DocSections,
  DocSheetHeader,
  DocTitle,
} from "./doc-sheet-sections";

function MissingDocSheetView({
  displayQuery,
  isLoading,
  errorMessage,
  onCloseSheet,
  onOpenKnowledge,
}: {
  displayQuery: string;
  isLoading: boolean;
  errorMessage: string | null;
  onCloseSheet: () => void;
  onOpenKnowledge?: () => void;
}) {
  const headerLabel = displayQuery || "Документ";
  return (
    <div className="flex h-full min-h-0 flex-col overflow-hidden">
      <header className="shrink-0 flex h-11 items-center justify-between gap-2 border-b border-border-subtle px-5 overflow-hidden">
        <div className="flex flex-1 items-center gap-2 min-w-0 overflow-hidden">
          <BookOpen className="size-3.5 text-muted-foreground shrink-0" />
          <Badge
            variant="outline"
            mono
            title={headerLabel}
            className="min-w-0 max-w-full shrink overflow-hidden"
          >
            <span className="truncate">{headerLabel}</span>
          </Badge>
          <Badge
            variant={isLoading ? "neutral" : "warning"}
            dot
            className="shrink-0"
          >
            {isLoading ? "Загрузка…" : "Не найден"}
          </Badge>
        </div>
        <div className="flex items-center gap-1 shrink-0">
          <Tooltip content="Закрыть лист (W)">
            <Button
              variant="ghost"
              size="icon-sm"
              data-sheet-close="true"
              aria-label="Закрыть лист"
              onMouseDown={(e) => e.stopPropagation()}
              onClick={(e) => {
                e.stopPropagation();
                onCloseSheet();
              }}
            >
              <X className="size-3.5" />
            </Button>
          </Tooltip>
        </div>
      </header>
      <div className="flex flex-1 min-w-0 flex-col items-center justify-center gap-3 overflow-hidden p-8 text-center">
        <div className="text-[14px] font-semibold text-foreground">
          {isLoading
            ? "Загружаем документ из индекса…"
            : "Документ не найден или не проиндексирован"}
        </div>
        <p className="w-full max-w-[360px] break-words text-[12.5px] leading-relaxed text-muted-foreground">
          {isLoading ? (
            <>
              Читаем{" "}
              <span className="font-mono text-foreground break-all [overflow-wrap:anywhere]">
                {displayQuery}
              </span>{" "}
              из целевой ветки Git.
            </>
          ) : (
            <>
              Запрошенный документ{" "}
              <span className="font-mono text-foreground break-all [overflow-wrap:anywhere]">
                {displayQuery}
              </span>{" "}
              отсутствует в базе знаний проекта (ADR, OpenSpec, C4, docs/,
              README.md).
            </>
          )}
        </p>
        {errorMessage && !isLoading && (
          <p className="w-full max-w-[360px] break-words text-[11.5px] leading-relaxed text-warning-fg">
            {errorMessage}
          </p>
        )}
        {onOpenKnowledge && !isLoading && (
          <Button variant="outline" size="sm" onClick={onOpenKnowledge}>
            <BookOpen className="size-3.5" />
            Открыть каталог Знаний
          </Button>
        )}
      </div>
    </div>
  );
}

export type DocSheetProps = {
  doc: KnowledgeDoc | undefined;
  missingDocQuery?: string;
  isLive?: boolean;
  graph?: RealityGraph;
  onFoldSheet?: () => void;
  onCloseSheet: () => void;
  onOpenC4Node?: (nodeId: string) => void;
  onOpenDoc?: (docQuery: string) => void;
  onOpenKnowledge?: () => void;
  onReportDrift?: (statement: string, reason: string) => void | Promise<void>;
  onUseInPlan?: (
    quote: string,
    dest: "plan" | "openspec" | "adr",
  ) => void | Promise<void>;
  onDisputeQuote?: (quote: string, reason: string) => void | Promise<void>;
};

function resolveDocNodeId(
  activeDoc: KnowledgeDoc,
  isIndexedFallback: boolean,
): string | null {
  if (isIndexedFallback) return null;
  if (activeDoc.category === "adr") {
    return `adr:${activeDoc.code.toUpperCase()}`;
  }
  if (activeDoc.category === "spec") {
    return `spec:${normalizeSpecSlug(activeDoc.code)}`;
  }
  return null;
}

function collectAdrPeerIntoPassport(
  graph: RealityGraph,
  peer: GraphNode,
  edgeKind: EdgeKind,
  specSlug: string,
  c4Set: Set<string>,
  activeTasks: Set<string>,
): void {
  if (peer.kind === "c4_component" && edgeKind === "governs_component") {
    const caps = (peer.meta?.c4Node?.capabilities ?? []).map(normalizeSpecSlug);
    if (caps.length === 0 || caps.includes(specSlug)) {
      c4Set.add(peer.id.replace(/^c4:/, ""));
    }
    return;
  }
  if (peer.isArchived || edgeKind === "mentions") return;
  if (peer.kind === "task") {
    activeTasks.add(peer.id);
    return;
  }
  if (peer.kind === "plan" || peer.kind === "diff") {
    const taskId = `task:${peer.id.slice(5)}`;
    if (!graph.nodesById.get(taskId)?.isArchived) {
      activeTasks.add(taskId);
    }
  }
}

function collectFromGoverningAdr(
  graph: RealityGraph,
  adrNodeId: string,
  specSlug: string,
  c4Set: Set<string>,
  activeTasks: Set<string>,
): void {
  for (const adrEdge of graph.adjByNodeId.get(adrNodeId) ?? []) {
    const peerId = adrEdge.from === adrNodeId ? adrEdge.to : adrEdge.from;
    const peer = graph.nodesById.get(peerId);
    if (!peer) continue;
    collectAdrPeerIntoPassport(
      graph,
      peer,
      adrEdge.kind,
      specSlug,
      c4Set,
      activeTasks,
    );
  }
}

function collectDocGraphScope(
  activeDoc: KnowledgeDoc,
  docNodeId: string,
  graph: RealityGraph,
  c4Set: Set<string>,
  capSet: Set<string>,
  activeTasks: Set<string>,
): void {
  const specSlug =
    activeDoc.category === "spec" ? normalizeSpecSlug(activeDoc.code) : "";
  for (const e of graph.adjByNodeId.get(docNodeId) ?? []) {
    const otherId = e.from === docNodeId ? e.to : e.from;
    const other = graph.nodesById.get(otherId);
    if (!other) continue;
    if (other.kind === "c4_component") {
      c4Set.add(other.id.replace(/^c4:/, ""));
    } else if (other.kind === "openspec" && activeDoc.category === "adr") {
      capSet.add(other.id.replace(/^spec:/, ""));
    } else if (other.kind === "task" && !other.isArchived) {
      activeTasks.add(other.id);
    } else if (
      other.kind === "adr" &&
      activeDoc.category === "spec" &&
      e.kind === "governs_capability"
    ) {
      collectFromGoverningAdr(graph, other.id, specSlug, c4Set, activeTasks);
    }
  }
}

function buildDocPassport(
  activeDoc: KnowledgeDoc | undefined,
  graph: RealityGraph | undefined,
  isIndexedFallback: boolean,
) {
  if (!activeDoc) return null;
  const docNodeId = resolveDocNodeId(activeDoc, isIndexedFallback);
  const c4Set = new Set<string>(activeDoc.affectsC4 ?? []);
  const capSet = new Set<string>(
    (activeDoc.capabilities ?? []).map(normalizeSpecSlug).filter(Boolean),
  );
  const activeTasks = new Set<string>();

  if (graph && docNodeId) {
    collectDocGraphScope(
      activeDoc,
      docNodeId,
      graph,
      c4Set,
      capSet,
      activeTasks,
    );
  }

  return {
    statusMeta: humanDocStatusMeta(activeDoc.status),
    c4Ids: Array.from(c4Set),
    capabilities: Array.from(capSet),
    activeTaskCount: activeTasks.size,
  };
}

export type DocPassport = NonNullable<ReturnType<typeof buildDocPassport>>;

export function useDocDrift(onReportDrift: DocSheetProps["onReportDrift"]) {
  const [driftOpen, setDriftOpen] = React.useState(false);
  const [driftStatement, setDriftStatement] = React.useState("");
  const [driftReason, setDriftReason] = React.useState("");
  const [submittingDrift, setSubmittingDrift] = React.useState(false);

  async function submitDrift(e: React.FormEvent, activeDoc: KnowledgeDoc) {
    e.preventDefault();
    const stmt = driftStatement.trim();
    if (!stmt || submittingDrift) return;
    const reason = driftReason.trim() || `Дрейф документа ${activeDoc.code}`;
    setSubmittingDrift(true);
    try {
      await onReportDrift?.(stmt, reason);
      setDriftStatement("");
      setDriftReason("");
      setDriftOpen(false);
    } finally {
      setSubmittingDrift(false);
    }
  }

  return {
    driftOpen,
    setDriftOpen,
    driftStatement,
    setDriftStatement,
    driftReason,
    setDriftReason,
    submittingDrift,
    submitDrift,
  };
}

function ragURIFromQuery(query?: string): string | undefined {
  const normalized = query?.trim();
  if (normalized?.startsWith("rag://")) return normalized;
  if (!normalized || !/^\/(?:%[\da-f]{2})+$/i.test(normalized)) return;
  try {
    const uri = decodeURIComponent(normalized.slice(1));
    return uri.startsWith("rag://") ? uri : undefined;
  } catch {
    return undefined;
  }
}

const ragMarkdownParser = unified().use(remarkParse).use(remarkGfm);

function cleanRAGTitle(title: string): string {
  return title.replaceAll("`", "").trim();
}

function ragMarkdownBody(doc: RAGReadResponse): string | undefined {
  // The index can wrap these formats in generated headings and fences.
  if (!doc.content || /\.(?:json|ya?ml|txt)$/i.test(doc.uri)) return;

  const source = stripYamlFrontmatter(doc.content);
  const tree = ragMarkdownParser.parse(source);
  let isMarkdown = /\.(?:mdx?|markdown)$/i.test(doc.uri);
  if (!isMarkdown) {
    visit(tree, (node) => {
      const offset = node.position?.start.offset;
      if (node.type === "heading" || (node.type === "code" && offset !== undefined &&
        (source.startsWith("```", offset) || source.startsWith("~~~", offset)))) {
        isMarkdown = true;
        return EXIT;
      }
    });
  }
  if (!isMarkdown) return;

  const heading = tree.children.find((node) => node.type === "heading" && node.depth === 1);
  const start = heading?.position?.start.offset;
  const end = heading?.position?.end.offset;
  const title = cleanRAGTitle(doc.title);
  if (heading?.type === "heading" && start !== undefined && end !== undefined && title) {
    const rawTitleStart = heading.children[0]?.position?.start.offset;
    const rawTitleEnd = heading.children.at(-1)?.position?.end.offset;
    const rawTitle = source.slice(rawTitleStart ?? start, rawTitleEnd ?? end);
    if (cleanRAGTitle(markdownText(heading)) === title || cleanRAGTitle(rawTitle) === title) {
      return source.slice(0, start) + source.slice(end);
    }
  }
  return source;
}

const RAG_SOURCE_LABELS: Partial<Record<Locale, { trusted: string; untrusted: string; external: string }>> = {
  ru: { trusted: "Проверенный источник", untrusted: "Непроверенный источник", external: "Внешний источник" },
  en: { trusted: "Verified source", untrusted: "Unverified source", external: "External input" },
};

function RAGDocSheet({ uri, isLive = true, onFoldSheet, onCloseSheet }:
  Pick<DocSheetProps, "isLive" | "onFoldSheet" | "onCloseSheet"> & { uri: string }) {
  const t = useT();
  const [locale] = useLocale();
  const sourceLabels = RAG_SOURCE_LABELS[locale] ?? RAG_SOURCE_LABELS.en!;
  const [doc, setDoc] = React.useState<RAGReadResponse | null>(null);
  const [error, setError] = React.useState<string | null>(null);
  const [attempt, retry] = React.useReducer((count: number) => count + 1, 0);
  React.useEffect(() => {
    if (!isLive) return;
    const request = new AbortController();
    void getRAGRead(uri, 256 * 1024, request.signal).then(
      (data) => { if (!request.signal.aborted) setDoc(data); },
      (err: unknown) => { if (!request.signal.aborted) setError(err instanceof Error ? err.message : String(err)); },
    );
    return () => request.abort();
  }, [uri, isLive, attempt]);

  const authority = doc && (RAG_AUTHORITY_META[doc.authority] ?? RAG_AUTHORITY_META[4]);
  const markdown = React.useMemo(() => doc ? ragMarkdownBody(doc) : undefined, [doc]);
  return (
    <div className="flex h-full min-h-0 flex-col overflow-hidden">
      <header className="flex h-11 shrink-0 items-center justify-between gap-2 border-b border-border-subtle px-5">
        <div className="flex min-w-0 items-center gap-2">
          <BookOpen className="size-3.5 shrink-0 text-l2-fg" />
          <Badge variant="outline" mono title={uri} className="min-w-0 overflow-hidden">
            <span className="truncate">{uri}</span>
          </Badge>
        </div>
        <div className="flex shrink-0 items-center gap-1">
          <SheetActions onFoldSheet={onFoldSheet} onCloseSheet={onCloseSheet} stopClosePropagation t={t} />
        </div>
      </header>
      <div className="min-h-0 flex-1 overflow-y-auto px-5 py-5">
        {!isLive ? <EmptyState>{t("rag.offlineNotice")}</EmptyState> : error !== null ? (
          <div role="alert" className="space-y-2">
            <EmptyState title={t("rag.readError")} description={error} />
            <Button size="sm" variant="outline" onClick={() => { setError(null); retry(); }}>{t("common.retry")}</Button>
          </div>
        ) : doc ? (
          <article className="mx-auto max-w-[760px] space-y-3">
            <h2 className="break-words text-[20px] font-semibold">{cleanRAGTitle(doc.title) || uri}</h2>
            <div className="flex flex-wrap gap-1.5">
              {authority && <Badge variant={authority.variant}>{authority.label}</Badge>}
              <Badge variant={doc.trust === "trusted" ? "success" : "warning"} title={`trust: ${doc.trust}`}>
                {doc.trust === "trusted" ? sourceLabels.trusted : sourceLabels.untrusted}
              </Badge>
              {doc.tainted && (
                <Badge variant="warning" data-rag-doc-tainted="true" title="IFC tainted">
                  {sourceLabels.external}
                </Badge>
              )}
            </div>
            {markdown?.trim() ? <MarkdownProse content={markdown} stripFrontmatter={false} /> : (
              <div className="whitespace-pre-wrap break-words font-mono text-[13px] leading-relaxed [overflow-wrap:anywhere]">
                {(markdown === undefined && doc.content) || t("rag.emptyContent")}
              </div>
            )}
          </article>
        ) : <EmptyState role="status">{t("common.loading")}</EmptyState>}
      </div>
    </div>
  );
}

export const DocSheet = React.memo(function DocSheet(props: DocSheetProps) {
  const uri = ragURIFromQuery(props.missingDocQuery);
  if (uri) {
    return <RAGDocSheet key={uri} uri={uri} isLive={props.isLive} onFoldSheet={props.onFoldSheet} onCloseSheet={props.onCloseSheet} />;
  }
  return <CatalogDocSheet {...props} />;
});

function CatalogDocSheet({
  doc,
  missingDocQuery,
  isLive,
  graph,
  onFoldSheet,
  onCloseSheet,
  onOpenC4Node,
  onOpenDoc,
  onOpenKnowledge,
  onReportDrift,
  onUseInPlan,
  onDisputeQuote,
}: DocSheetProps) {
  const containerRef = React.useRef<HTMLDivElement>(null);
  const docScrollElRef = React.useRef<HTMLDivElement | null>(null);
  const docScrollRef = useScrollFadeCallback<HTMLDivElement>("y", { fadeSize: 26 }, docScrollElRef);
  const deskNav = useDeskNav();
  const drift = useDocDrift(onReportDrift);
  const {
    resolvedDoc: activeDoc,
    isIndexedFallback,
    displayQuery,
    isLoading,
    errorMessage,
  } = useIndexedDoc({ doc, query: missingDocQuery, isLive });
  const docScrollKey = `doc:${(activeDoc?.code ?? displayQuery).toLowerCase()}`;
  usePreserveSheetScroll(docScrollKey, docScrollElRef, { disabled: !activeDoc });

  const passport = React.useMemo(
    () => buildDocPassport(activeDoc, graph, isIndexedFallback),
    [activeDoc, graph, isIndexedFallback],
  );

  const handleOpenCapability = React.useCallback(
    (slug: string) => {
      const query = `openspec/specs/${slug}`;
      if (onOpenDoc) onOpenDoc(query);
      else deskNav?.openKnowledge({ docQuery: query });
    },
    [onOpenDoc, deskNav],
  );

  if (!activeDoc || !passport) {
    return (
      <MissingDocSheetView
        displayQuery={displayQuery}
        isLoading={isLoading}
        errorMessage={errorMessage}
        onCloseSheet={onCloseSheet}
        onOpenKnowledge={onOpenKnowledge}
      />
    );
  }

  return (
    <div className="flex h-full min-h-0 flex-col overflow-hidden">
      <DocSheetHeader
        activeDoc={activeDoc}
        passport={passport}
        drift={drift}
        onReportDrift={onReportDrift}
        onFoldSheet={onFoldSheet}
        onCloseSheet={onCloseSheet}
      />

      <div
        ref={docScrollRef}
        className="@container min-h-0 flex-1 overflow-y-auto px-5 py-5 pb-6"
      >
        <div ref={containerRef} className="mx-auto max-w-[760px] space-y-5">
          {drift.driftOpen && onReportDrift && (
            <DocDriftForm activeDoc={activeDoc} drift={drift} />
          )}

          <DocTitle
            activeDoc={activeDoc}
            passport={passport}
            graph={graph}
            isIndexedFallback={isIndexedFallback}
          />

          <DocRequirements activeDoc={activeDoc} />
          <DocSections activeDoc={activeDoc} />

          {activeDoc.c4Nodes && activeDoc.relations && (
            <InteractiveC4Map
              nodes={activeDoc.c4Nodes}
              relations={activeDoc.relations}
              graph={graph}
              onOpenC4Node={onOpenC4Node}
            />
          )}

          <DocRelatedScope
            passport={passport}
            onOpenC4Node={onOpenC4Node}
            handleOpenCapability={handleOpenCapability}
          />
        </div>

        <SelectionToolbar
          containerRef={containerRef}
          sourceLabel={activeDoc.code}
          onUseInPlan={onUseInPlan}
          onDisputeQuote={
            onDisputeQuote ??
            (onReportDrift
              ? (quote, reason) => onReportDrift(quote, reason)
              : undefined)
          }
        />
      </div>
    </div>
  );
}
