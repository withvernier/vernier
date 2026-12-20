import * as React from "react";
import {
  AlertTriangle,
  BookOpen,
  Code2,
  FileCode2,
  FileText,
  Lock,
  Network,
  Sparkles,
  StickyNote,
  Terminal,
} from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Kbd } from "@/components/ui/kbd";
import { cn } from "@/lib/cn";
import { type MessageKey, useT } from "@/lib/i18n";
import { ScrollFade } from "@/lib/use-scroll-fade";
import type { SearchItemKind, UniversalSearchItem } from "./types";

const KIND_LABEL_KEY: Record<SearchItemKind, MessageKey> = {
  task: "search.kindTask",
  adr: "search.kindAdr",
  spec: "search.kindSpec",
  c4: "search.kindC4",
  doc: "search.kindDoc",
  note: "search.kindNote",
  code: "search.kindCode",
  command: "search.kindCommand",
};

const ACTION_LABEL_KEY: Record<SearchItemKind, MessageKey> = {
  task: "search.previewOpenTask",
  adr: "search.previewOpenDoc",
  spec: "search.previewOpenDoc",
  c4: "search.previewOpenDoc",
  doc: "search.previewOpenDoc",
  note: "search.previewOpenNote",
  code: "search.previewCopyPath",
  command: "search.previewRunCommand",
};

export function SearchKindIcon({
  kind,
  className = "size-3.5",
}: {
  kind: SearchItemKind;
  className?: string;
}) {
  switch (kind) {
    case "task":
      return <Sparkles className={className} />;
    case "adr":
      return <BookOpen className={className} />;
    case "spec":
      return <FileCode2 className={className} />;
    case "c4":
      return <Network className={className} />;
    case "note":
      return <StickyNote className={className} />;
    case "code":
      return <Code2 className={className} />;
    case "command":
      return <Terminal className={className} />;
    default:
      return <FileText className={className} />;
  }
}

export function searchKindLabelKey(kind: SearchItemKind): MessageKey {
  return KIND_LABEL_KEY[kind];
}

function PreviewPrefixLegend() {
  const tr = useT();
  const rows: Array<{ prefix: string; label: string }> = [
    { prefix: "#", label: tr("search.previewPrefixTasks") },
    { prefix: "@", label: tr("search.previewPrefixDocs") },
    { prefix: "/", label: tr("search.previewPrefixCode") },
    { prefix: ">", label: tr("search.previewPrefixCommands") },
  ];
  return (
    <div
      data-search-preview-empty="true"
      className="flex h-full flex-col justify-center gap-3 p-5 text-[12px] text-muted-foreground"
    >
      <div className="text-[11px] font-semibold uppercase tracking-[0.06em] text-muted-foreground/80">
        {tr("search.previewEmptyTitle")}
      </div>
      <div className="space-y-1.5">
        {rows.map((r) => (
          <div key={r.prefix} className="flex items-center justify-between gap-2">
            <span>{r.label}</span>
            <Kbd>{r.prefix}</Kbd>
          </div>
        ))}
      </div>
    </div>
  );
}

function PreviewHeaderBadges({ item }: { item: UniversalSearchItem }) {
  const tr = useT();
  return (
    <div className="flex flex-wrap items-center gap-1.5">
      <Badge variant="outline" className="gap-1">
        <SearchKindIcon kind={item.kind} className="size-3" />
        <span>{tr(KIND_LABEL_KEY[item.kind])}</span>
      </Badge>
      {item.code && item.kind !== "code" && (
        <Badge variant="outline" mono>
          {item.code}
        </Badge>
      )}
      {item.status && !item.stale && (
        <Badge variant="neutral">{item.status}</Badge>
      )}
      {item.stale && (
        <Badge variant="warning" data-search-stale-badge="true" className="gap-1">
          <AlertTriangle className="size-3" />
          <span>
            {tr("search.staleBadge")}
            {item.status ? ` · ${item.status}` : ""}
          </span>
        </Badge>
      )}
      {item.isPrivate && (
        <Badge variant="outline" className="gap-1">
          <Lock className="size-2.5" />
          <span>{tr("search.privateBadge")}</span>
        </Badge>
      )}
    </div>
  );
}

function PreviewBodyContent({ item }: { item: UniversalSearchItem }) {
  const tr = useT();
  if (item.kind === "command") {
    return (
      <div className="space-y-3 pt-1">
        {(item.snippet || item.hint) && (
          <p className="text-[12.5px] leading-relaxed text-foreground-secondary break-words">
            {item.snippet || item.hint}
          </p>
        )}
        <div className="overflow-hidden rounded-xl border border-border-subtle bg-surface/85 divide-y divide-border-subtle/70 text-[12px]">
          {item.group && (
            <div className="flex items-center justify-between gap-2 px-3 py-2">
              <span className="text-muted-foreground">
                {tr("search.previewCommandCategory")}
              </span>
              <span className="font-medium text-foreground">{item.group}</span>
            </div>
          )}
          {item.shortcut && (
            <div className="flex items-center justify-between gap-2 px-3 py-2">
              <span className="text-muted-foreground">
                {tr("search.previewCommandShortcut")}
              </span>
              <Kbd>{item.shortcut}</Kbd>
            </div>
          )}
          <div className="flex items-center justify-between gap-2 px-3 py-2">
            <span className="text-muted-foreground">
              {tr("search.previewCommandAction")}
            </span>
            <span className="font-medium text-foreground-secondary">
              {tr(ACTION_LABEL_KEY.command)}
            </span>
          </div>
        </div>
        <p className="text-[11.5px] leading-relaxed text-muted-foreground">
          {tr("search.previewCommandHint")}
        </p>
      </div>
    );
  }
  if (item.snippet) {
    return item.kind === "code" ? (
      <pre className="overflow-x-auto rounded-lg border border-border-subtle bg-surface/80 p-2.5 font-mono text-[11.5px] leading-relaxed text-foreground-secondary whitespace-pre-wrap break-words">
        {item.snippet}
      </pre>
    ) : (
      <p className="text-[12.5px] leading-relaxed text-foreground-secondary whitespace-pre-wrap break-words">
        {item.snippet}
      </p>
    );
  }
  if (item.hint) {
    return (
      <p className="text-[12px] leading-relaxed text-muted-foreground break-words">
        {item.hint}
      </p>
    );
  }
  return null;
}

export function UniversalSearchPreview({
  item,
  className,
}: {
  item: UniversalSearchItem | null;
  className?: string;
}) {
  const tr = useT();

  if (!item) {
    return (
      <aside
        data-search-preview="true"
        className={cn(
          "hidden min-[900px]:flex min-h-0 flex-col border-l border-border-subtle bg-surface-subtle/25",
          className,
        )}
      >
        <PreviewPrefixLegend />
      </aside>
    );
  }

  const locationLabel =
    item.path && item.line
      ? `${item.path}:${item.line}`
      : item.path || (item.code && item.code !== item.title ? item.code : null);

  return (
    <aside
      data-search-preview="true"
      data-preview-kind={item.kind}
      className={cn(
        "hidden min-[900px]:flex min-h-0 flex-col border-l border-border-subtle bg-surface-subtle/25",
        className,
      )}
    >
      <ScrollFade fadeSize={20} className="min-h-0 flex-1 overflow-y-auto no-scrollbar p-4 space-y-3">
        <PreviewHeaderBadges item={item} />

        <div className="space-y-1">
          <h3 className="text-[14.5px] font-semibold leading-snug text-foreground break-words">
            {item.title}
          </h3>
          {locationLabel && (
            <div className="flex items-center gap-1.5 font-mono text-[11px] text-muted-foreground break-all">
              <span>{locationLabel}</span>
              {item.line && (
                <span className="shrink-0 text-muted-foreground/75">
                  · {tr("search.previewLine", { line: item.line })}
                </span>
              )}
            </div>
          )}
        </div>

        {item.stale && (
          <p className="border-l-2 border-warning-border pl-2.5 text-[11.5px] leading-relaxed text-warning-fg">
            {tr("search.previewStaleNotice")}
          </p>
        )}

        <PreviewBodyContent item={item} />
      </ScrollFade>

      <div className="shrink-0 flex items-center justify-between gap-2 border-t border-border-subtle/80 px-4 py-2 text-[11px] text-muted-foreground">
        <span className="inline-flex items-center gap-1.5">
          <Kbd>↵</Kbd>
          <span>{tr(item.fileTarget ? "search.previewOpenFile" : ACTION_LABEL_KEY[item.kind])}</span>
        </span>
        {item.shortcut && <Kbd>{item.shortcut}</Kbd>}
      </div>
    </aside>
  );
}
