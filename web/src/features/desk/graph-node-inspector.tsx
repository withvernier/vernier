import {
  ArrowDownLeft,
  ArrowUpRight,
  Crosshair,
  ExternalLink,
  FileCode2,
  Focus,
  Pin,
  PinOff,
  Route,
  X,
} from "lucide-react";
import * as React from "react";
import {
  type ContractFileRef,
  PinnedCodeExcerpt,
  parseRepoFileRef,
} from "@/features/desk/c4-node-contracts";
import { nodeToneColor } from "@/features/desk/graph-geometry";
import type { GraphReachMode } from "@/features/desk/use-graph-archify";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import type { ContextLayer, GraphNode, NodeKind, RealityGraph } from "@/lib/reality-graph";

export interface GraphNodeInspectorProps {
  node: GraphNode;
  graph: RealityGraph;
  isBfsCenter: boolean;
  reachMode: GraphReachMode;
  upstreamCount: number;
  downstreamCount: number;
  isPinnedWorkingSet: boolean;
  onClose: () => void;
  onOpenSheet: (node: GraphNode) => void;
  onSetBfsCenter: (nodeId: string) => void;
  onReachModeChange: (next: GraphReachMode) => void;
  onToggleWorkingSetPin: (nodeId: string) => void;
  onStartRouteFrom: (nodeId: string) => void;
  onSelectNeighbor: (nodeId: string) => void;
}

interface NeighborEntry {
  key: string;
  peer: GraphNode;
  label: string;
  tier: string;
}

function kindLabel(kind: NodeKind, t: ReturnType<typeof useT>): string {
  const map: Record<NodeKind, string> = {
    c4_component: t("graph.kindC4"), adr: t("graph.kindAdr"), openspec: t("graph.kindSpec"),
    task: t("graph.kindTask"), plan: t("graph.kindPlan"), diff: t("graph.kindDiff"),
    signal: t("graph.kindSignal"), claim: t("graph.kindClaim"),
  };
  return map[kind];
}

function layerLabel(layer: ContextLayer, t: ReturnType<typeof useT>): string {
  const map: Record<ContextLayer, string> = {
    boundary: t("graph.layerBoundary"), intent: t("graph.layerIntent"),
    work: t("graph.layerWork"), proof: t("graph.layerProof"), signal: t("graph.layerSignal"),
  };
  return map[layer];
}

function collectNodeNeighbors(graph: RealityGraph, nodeId: string) {
  const incoming: NeighborEntry[] = [];
  const outgoing: NeighborEntry[] = [];
  const seenIn = new Set<string>();
  const seenOut = new Set<string>();
  for (const edge of graph.adjByNodeId.get(nodeId) ?? []) {
    if (edge.from === edge.to) continue;
    const isOut = edge.from === nodeId;
    const peerId = isOut ? edge.to : edge.from;
    const peer = graph.nodesById.get(peerId);
    if (!peer) continue;
    if (isOut) {
      if (seenOut.has(peerId)) continue;
      seenOut.add(peerId);
      outgoing.push({ key: edge.id, peer, label: edge.forwardLabel, tier: edge.tier });
    } else {
      if (seenIn.has(peerId)) continue;
      seenIn.add(peerId);
      incoming.push({ key: edge.id, peer, label: edge.reverseLabel || edge.forwardLabel, tier: edge.tier });
    }
  }
  return { incoming, outgoing };
}

function extractNodeFileRefs(node: GraphNode, graph: RealityGraph): ContractFileRef[] {
  const candidates: Array<string | undefined> = [];
  if (node.meta?.doc?.filePath) candidates.push(node.meta.doc.filePath);
  if (node.meta?.doc?.code) candidates.push(node.meta.doc.code);
  for (const tr of node.meta?.c4Node?.traces ?? []) candidates.push(tr.file);
  for (const p of node.meta?.c4Node?.codePaths ?? []) candidates.push(p);
  for (const p of node.meta?.entity?.paths ?? []) candidates.push(p);
  for (const f of node.meta?.entity?.openspecFiles ?? []) candidates.push(f.path);
  for (const p of node.meta?.entity?.oobCommit?.files ?? []) candidates.push(p);
  for (const edge of graph.adjByNodeId.get(node.id) ?? []) {
    if (edge.provenance.locator) candidates.push(edge.provenance.locator);
    if (edge.typescript?.samples?.[0]) candidates.push(edge.typescript.samples[0]);
  }
  const refs: ContractFileRef[] = [];
  const seen = new Set<string>();
  for (const raw of candidates) {
    const parsed = parseRepoFileRef(raw);
    if (!parsed || seen.has(parsed.path)) continue;
    seen.add(parsed.path);
    refs.push(parsed);
    if (refs.length >= 8) break;
  }
  return refs;
}

function InspectorHeader({ node, onClose }: { node: GraphNode; onClose: () => void }) {
  const t = useT();
  return (
    <div className="relative shrink-0 border-b border-border-subtle px-3.5 py-2.5">
      <span
        aria-hidden="true"
        style={{ backgroundColor: nodeToneColor(node) }}
        className="absolute inset-y-2.5 left-0 w-[3px] rounded-r-full"
      />
      <div className="flex items-start justify-between gap-2 pl-1">
        <div className="min-w-0 flex-1 space-y-1">
          <div className="flex flex-wrap items-center gap-1 font-mono text-[10px]">
            <span className="rounded-md border border-border-subtle bg-surface-subtle px-1.5 py-0.5 font-semibold text-foreground">
              {kindLabel(node.kind, t)}
            </span>
            <span className="rounded-md border border-border-subtle/80 bg-surface px-1.5 py-0.5 text-muted-foreground">
              {t("graph.inspectorLayerLabel")}: {layerLabel(node.layer, t)}
            </span>
            {node.status && (
              <span className="rounded-md border border-border-subtle/80 bg-surface-subtle/70 px-1.5 py-0.5 text-foreground-secondary">
                {node.status}
              </span>
            )}
          </div>
          <div className="font-mono text-[11.5px] font-semibold text-foreground break-words">{node.badge}</div>
          <h3 className="text-[13px] font-semibold leading-snug text-foreground break-words">{node.title}</h3>
          {node.subtitle && <div className="text-[11px] text-muted-foreground truncate">{node.subtitle}</div>}
        </div>
        <button
          type="button" data-graph-inspector-close="true" aria-label={t("graph.inspectorClose")}
          title={t("graph.inspectorClose")} onClick={onClose}
          className="inline-flex size-6 shrink-0 items-center justify-center rounded-lg text-muted-foreground transition-colors hover:bg-surface-subtle hover:text-foreground cursor-pointer"
        >
          <X className="size-3.5" />
        </button>
      </div>
    </div>
  );
}

function InspectorActions({
  node, isBfsCenter, reachMode, upstreamCount, downstreamCount, isPinnedWorkingSet,
  onOpenSheet, onSetBfsCenter, onReachModeChange, onToggleWorkingSetPin, onStartRouteFrom,
}: Pick<
  GraphNodeInspectorProps,
  | "node" | "isBfsCenter" | "reachMode" | "upstreamCount" | "downstreamCount"
  | "isPinnedWorkingSet" | "onOpenSheet" | "onSetBfsCenter" | "onReachModeChange"
  | "onToggleWorkingSetPin" | "onStartRouteFrom"
>) {
  const t = useT();
  const reachOptions: Array<{ id: GraphReachMode; label: string }> = [
    { id: "all", label: t("graph.reachAll") }, { id: "upstream", label: t("graph.reachUpstream") },
    { id: "downstream", label: t("graph.reachDownstream") }, { id: "both", label: t("graph.reachBoth") },
  ];
  return (
    <>
      <div className="grid grid-cols-2 gap-1.5">
        <button
          type="button" data-inspector-open-sheet="true" onClick={() => onOpenSheet(node)}
          className="col-span-2 inline-flex h-8 items-center justify-center gap-1.5 rounded-xl border border-foreground/20 bg-foreground px-3 text-[12px] font-medium text-background transition-opacity hover:opacity-90 cursor-pointer"
        >
          <ExternalLink className="size-3.5 shrink-0" />
          <span>{t("graph.inspectorOpenSheet")}</span>
        </button>
        <button
          type="button" data-inspector-bfs-center="true" aria-pressed={isBfsCenter}
          onClick={() => onSetBfsCenter(node.id)}
          className={cn(
            "inline-flex h-7 items-center justify-center gap-1 rounded-lg border px-2 text-[11px] font-medium transition-colors cursor-pointer",
            isBfsCenter ? "border-c4-border bg-c4-bg/75 text-c4-fg" : "border-border bg-surface-subtle/60 text-foreground-secondary hover:border-border-strong hover:text-foreground",
          )}
        >
          <Crosshair className="size-3 shrink-0" />
          <span className="truncate">{isBfsCenter ? t("graph.inspectorBfsActive") : t("graph.inspectorSetBfsCenter")}</span>
        </button>
        <button
          type="button" data-inspector-pin-working-set="true" aria-pressed={isPinnedWorkingSet}
          onClick={() => onToggleWorkingSetPin(node.id)}
          className={cn(
            "inline-flex h-7 items-center justify-center gap-1 rounded-lg border px-2 text-[11px] font-medium transition-colors cursor-pointer",
            isPinnedWorkingSet ? "border-info-border bg-info-bg/75 text-info-fg" : "border-border bg-surface-subtle/60 text-foreground-secondary hover:border-border-strong hover:text-foreground",
          )}
        >
          <Focus className="size-3 shrink-0" />
          <span className="truncate">{isPinnedWorkingSet ? t("graph.inspectorUnpinWorkingSet") : t("graph.inspectorPinWorkingSet")}</span>
        </button>
        <button
          type="button" data-inspector-route-from="true" onClick={() => onStartRouteFrom(node.id)}
          className="col-span-2 inline-flex h-7 items-center justify-center gap-1.5 rounded-lg border border-border bg-surface-subtle/60 px-2 text-[11px] font-medium text-foreground-secondary transition-colors hover:border-border-strong hover:text-foreground cursor-pointer"
        >
          <Route className="size-3 shrink-0" />
          <span>{t("graph.inspectorFindRouteFrom")}</span>
        </button>
      </div>
      {isBfsCenter && (
        <div data-bfs-reach="true" className="flex flex-wrap items-center justify-between gap-1.5 rounded-xl border border-c4-border/70 bg-c4-bg/25 px-2.5 py-1.5">
          <span className="font-mono text-[10px] text-muted-foreground tabular-nums">
            ↑{upstreamCount} / ↓{downstreamCount}
          </span>
          <div className="inline-flex items-center rounded-md border border-border/70 bg-surface-subtle/80 p-0.5">
            {reachOptions.map((opt) => (
              <button
                key={opt.id} type="button" data-reach-mode={opt.id} aria-pressed={reachMode === opt.id}
                onClick={() => onReachModeChange(opt.id)}
                className={cn(
                  "inline-flex h-5 items-center rounded px-1.5 font-mono text-[10px] transition-colors cursor-pointer",
                  reachMode === opt.id ? "bg-surface text-foreground font-semibold shadow-2xs" : "text-muted-foreground hover:text-foreground",
                )}
              >
                {opt.label}
              </button>
            ))}
          </div>
        </div>
      )}
    </>
  );
}

function NodeMetadataSummary({ node }: { node: GraphNode }) {
  const c4 = node.meta?.c4Node;
  const doc = node.meta?.doc;
  const entity = node.meta?.entity;
  const claim = node.meta?.claim;
  const summary = doc?.summary || entity?.summary || claim?.statement || null;
  const metaPills = [c4?.tech, c4?.container, c4?.layer, entity?.branch, doc?.updated].filter(
    (v): v is string => Boolean(v && v.trim()),
  );
  if (!summary && metaPills.length === 0) return null;
  return (
    <div className="space-y-1.5 rounded-xl border border-border-subtle/80 bg-surface-subtle/40 px-2.5 py-2">
      {summary && <p className="text-[11.5px] leading-relaxed text-foreground-secondary line-clamp-3">{summary}</p>}
      {metaPills.length > 0 && (
        <div className="flex flex-wrap gap-1">
          {metaPills.map((pill) => (
            <span key={pill} className="rounded-md border border-border-subtle bg-surface px-1.5 py-0.5 font-mono text-[10px] text-muted-foreground">
              {pill}
            </span>
          ))}
        </div>
      )}
    </div>
  );
}

function InspectorNeighborSection({
  title, direction, items, onSelectNeighbor,
}: {
  title: string; direction: "in" | "out"; items: NeighborEntry[]; onSelectNeighbor: (nodeId: string) => void;
}) {
  if (items.length === 0) return null;
  const DirIcon = direction === "in" ? ArrowDownLeft : ArrowUpRight;
  return (
    <div className="space-y-1.5">
      <div className="flex items-center justify-between text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">
        <span className="inline-flex items-center gap-1"><DirIcon className="size-3 shrink-0" />{title}</span>
        <span className="font-mono tabular-nums">{items.length}</span>
      </div>
      <div className="space-y-1">
        {items.map((entry) => (
          <button
            key={entry.key} type="button" data-inspector-neighbor={entry.peer.id}
            onClick={() => onSelectNeighbor(entry.peer.id)}
            className="flex w-full items-start justify-between gap-2 rounded-lg border border-border-subtle/80 bg-surface px-2.5 py-1.5 text-left transition-colors hover:border-border-strong hover:bg-surface-subtle/60 cursor-pointer"
          >
            <div className="min-w-0 flex-1">
              <div className="flex items-center gap-1.5">
                <span aria-hidden="true" style={{ backgroundColor: nodeToneColor(entry.peer) }} className="size-1.5 shrink-0 rounded-full" />
                <span className="truncate font-mono text-[10.5px] font-semibold text-foreground">{entry.peer.badge}</span>
              </div>
              <div className="truncate text-[11px] text-foreground-secondary">{entry.peer.title}</div>
            </div>
            <span className="max-w-[110px] shrink-0 truncate rounded bg-surface-subtle px-1.5 py-0.5 font-mono text-[9.5px] text-muted-foreground">
              {entry.label}
            </span>
          </button>
        ))}
      </div>
    </div>
  );
}

function InspectorFilesSection({
  fileRefs, pinnedPath, onTogglePin,
}: {
  fileRefs: ContractFileRef[]; pinnedPath: string | null; onTogglePin: (path: string) => void;
}) {
  const t = useT();
  if (fileRefs.length === 0) return null;
  return (
    <section data-inspector-files="true" className="space-y-1.5">
      <div className="flex items-center gap-1.5 text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">
        <FileCode2 className="size-3 shrink-0" />
        <span>{t("graph.inspectorFilesHeading")}</span>
      </div>
      <div className="space-y-1.5">
        {fileRefs.map((ref) => {
          const isPinned = pinnedPath === ref.path;
          return (
            <div key={ref.path} className="rounded-lg border border-border-subtle/80 bg-surface px-2 py-1.5">
              <div className="flex items-center justify-between gap-1.5">
                <span className="truncate font-mono text-[10px] text-foreground-secondary" title={ref.path}>
                  {ref.path}{ref.line ? `:${ref.line}` : ""}
                </span>
                <button
                  type="button" data-inspector-pin-code={ref.path} aria-pressed={isPinned}
                  onClick={() => onTogglePin(ref.path)}
                  className={cn(
                    "inline-flex shrink-0 items-center gap-1 rounded-md border px-1.5 py-0.5 font-mono text-[9.5px] font-medium transition-colors cursor-pointer",
                    isPinned ? "border-info-border bg-info-bg/70 text-info-fg" : "border-border-subtle bg-surface-subtle/70 text-muted-foreground hover:border-border-strong hover:text-foreground",
                  )}
                >
                  {isPinned ? <PinOff className="size-2.5" /> : <Pin className="size-2.5" />}
                  <span>{isPinned ? t("graph.inspectorUnpinCode") : t("graph.inspectorPinCode")}</span>
                </button>
              </div>
              {isPinned && <PinnedCodeExcerpt fileRef={ref} onUnpin={() => onTogglePin(ref.path)} />}
            </div>
          );
        })}
      </div>
    </section>
  );
}

export function GraphNodeInspector(props: GraphNodeInspectorProps) {
  const { node, graph, onClose, onSelectNeighbor } = props;
  const t = useT();
  const [pinnedFilePath, setPinnedFilePath] = React.useState<string | null>(null);

  React.useEffect(() => { setPinnedFilePath(null); }, [node.id]);

  const { incoming, outgoing } = React.useMemo(() => collectNodeNeighbors(graph, node.id), [graph, node.id]);
  const fileRefs = React.useMemo(() => extractNodeFileRefs(node, graph), [node, graph]);
  const toggleFilePin = (path: string) => setPinnedFilePath((cur) => (cur === path ? null : path));

  return (
    <aside
      aria-label={t("graph.inspectorAria")}
      data-graph-node-inspector="true"
      data-inspected-node={node.id}
      onClick={(e) => e.stopPropagation()}
      className="flex w-[340px] max-w-[42vw] shrink-0 flex-col overflow-hidden rounded-2xl border border-border bg-surface/95 coss-panel shadow-sm"
    >
      <InspectorHeader node={node} onClose={onClose} />
      <div className="min-h-0 flex-1 overflow-y-auto px-3.5 py-3 space-y-3.5">
        <InspectorActions {...props} />
        <NodeMetadataSummary node={node} />
        {incoming.length === 0 && outgoing.length === 0 ? (
          <p className="text-[11px] text-muted-foreground">{t("graph.inspectorNoConnections")}</p>
        ) : (
          <div className="space-y-3">
            <InspectorNeighborSection title={t("graph.inspectorIncoming")} direction="in" items={incoming} onSelectNeighbor={onSelectNeighbor} />
            <InspectorNeighborSection title={t("graph.inspectorOutgoing")} direction="out" items={outgoing} onSelectNeighbor={onSelectNeighbor} />
          </div>
        )}
        <InspectorFilesSection fileRefs={fileRefs} pinnedPath={pinnedFilePath} onTogglePin={toggleFilePin} />
      </div>
    </aside>
  );
}
