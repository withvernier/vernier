import { Check, Copy } from "lucide-react";
import * as React from "react";
import { Button } from "@/components/ui/button";
import { useClipboard } from "@/components/ui/use-clipboard";
import { VirtualList } from "@/components/ui/virtual-list";
import { proofLabels } from "@/features/task-timeline/review-proof-labels";
import { cn } from "@/lib/cn";
import { plural, useLocale, useT } from "@/lib/i18n";
import {
  type ArtifactTextLoadState,
  classifyLogLine,
  createArtifactTextLoader,
  logKindLabelOf,
  normalizeTerminalLogLines,
  type ReviewArtifact,
} from "./review-artifacts-model";

function renderTerminalLogLine(line: string) {
  const tone = classifyLogLine(line);
  return (
    <span
      data-log-line-tone={tone}
      className={cn(
        "block min-w-max whitespace-pre rounded-xs px-1",
        tone === "error" && "bg-danger-bg/45 text-danger-fg",
        tone === "pass" && "bg-success-bg/40 text-success-fg",
        tone === "normal" && "text-foreground-secondary",
      )}
    >
      {line || " "}
    </span>
  );
}

function useArtifactLogContent(artifact: ReviewArtifact | undefined, open: boolean) {
  const [retrySeq, setRetrySeq] = React.useState(0);
  const [textState, setTextState] = React.useState<ArtifactTextLoadState>({
    content: undefined,
    loading: false,
    error: null,
  });
  const loaderRef = React.useRef<ReturnType<typeof createArtifactTextLoader> | null>(null);
  const lastRetryRef = React.useRef(0);
  if (!loaderRef.current) loaderRef.current = createArtifactTextLoader();

  React.useEffect(() => {
    loaderRef.current?.reset();
    setTextState({ content: undefined, loading: false, error: null });
  }, [artifact?.content_url]);

  React.useEffect(() => {
    if (!open || !artifact) return;
    const forceRetry = retrySeq !== lastRetryRef.current;
    lastRetryRef.current = retrySeq;
    return loaderRef.current?.load(artifact.content_url, setTextState, forceRetry);
  }, [open, artifact, retrySeq]);

  const lines = React.useMemo(
    () =>
      textState.content !== undefined
        ? normalizeTerminalLogLines(textState.content)
        : [],
    [textState.content],
  );
  const retry = React.useCallback(() => setRetrySeq((n) => n + 1), []);
  return { ...textState, lines, retry };
}

function QuietTerminalEmpty({
  noLogsLabel,
  commitSha,
  treeSha,
}: {
  noLogsLabel: string;
  commitSha?: string;
  treeSha?: string;
}) {
  return (
    <div className="rounded-lg border border-border/60 bg-surface/85 px-3 py-2 text-[11.5px] text-muted-foreground">
      {noLogsLabel}
      {commitSha && (
        <span className="ml-2 font-mono text-[11px]">
          commit {commitSha.slice(0, 8)}
        </span>
      )}
      {treeSha && (
        <span className="ml-2 font-mono text-[11px]">
          tree {treeSha.slice(0, 8)}
        </span>
      )}
    </div>
  );
}

export function QuietTerminalPanel({
  artifact,
  open,
  commitSha,
  treeSha,
}: {
  artifact?: ReviewArtifact;
  open: boolean;
  commitSha?: string;
  treeSha?: string;
}) {
  const tr = useT();
  const [locale] = useLocale();
  const labels = proofLabels[locale];
  const { content, loading, error, lines, retry } = useArtifactLogContent(
    artifact,
    open,
  );
  const linesLabel = React.useMemo(
    () =>
      plural(lines.length, {
        one: tr("sheet.artifactsLinesCountOne"),
        few: tr("sheet.artifactsLinesCountFew"),
        many: tr("sheet.artifactsLinesCountMany"),
        other: tr("sheet.artifactsLinesCountMany"),
      }),
    [lines.length, tr],
  );
  const { copied, copy } = useClipboard(content, 1600);

  if (!artifact) {
    return (
      <QuietTerminalEmpty
        noLogsLabel={labels.noLogs}
        commitSha={commitSha}
        treeSha={treeSha}
      />
    );
  }

  return (
    <div className="overflow-hidden rounded-lg border border-border/60 bg-surface/85">
      <div className="flex items-center justify-between gap-2 border-b border-border/50 px-3 py-1.5 text-[11px] text-muted-foreground">
        <div className="flex flex-wrap items-center gap-2 font-mono">
          <span>
            {artifact.kind !== "screenshot"
              ? logKindLabelOf(artifact.kind)
              : logKindLabelOf("command_log")}
          </span>
          {content !== undefined && <span>· {linesLabel}</span>}
          {commitSha && <span>· {commitSha.slice(0, 8)}</span>}
        </div>
        {content !== undefined && (
          <Button
            variant="ghost"
            size="xs"
            onClick={copy}
            className="h-6 px-2 text-[11px]"
          >
            {copied ? <Check className="size-3" /> : <Copy className="size-3" />}
            {copied ? tr("common.copied") : tr("common.copy")}
          </Button>
        )}
      </div>

      <div className="p-3">
        {loading && (
          <p className="font-mono text-[11.5px] text-muted-foreground">
            {tr("sheet.artifactsLoadingOutput")}
          </p>
        )}
        {error && (
          <div className="flex items-center justify-between gap-2 text-xs">
            <span className="text-warning-fg">{error}</span>
            <Button variant="ghost" size="xs" onClick={retry}>
              {tr("common.retry")}
            </Button>
          </div>
        )}
        {content !== undefined && (
          <VirtualList
            as="pre"
            items={lines}
            estimateSize={20}
            threshold={150}
            overscan={20}
            measureDynamic
            maxHeightClassName="max-h-80"
            data-artifact-log-output={artifact.id}
            renderItem={renderTerminalLogLine}
            className="overflow-x-auto overflow-y-auto whitespace-pre font-mono text-[11.5px] leading-relaxed"
          />
        )}
      </div>
    </div>
  );
}
