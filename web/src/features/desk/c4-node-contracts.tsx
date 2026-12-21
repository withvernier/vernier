import * as React from "react";
import { ArrowUpRight, ChevronDown, ChevronUp, Pin, PinOff } from "lucide-react";
import { loadRepositoryFile } from "@/api/desk/repository-file";
import { cn } from "@/lib/cn";
import { t as translate, useT } from "@/lib/i18n";
import {
  normalizeSpecSlug, type C4ContractStatus, type GraphEdge, type GraphNode, type RealityGraph,
} from "@/lib/reality-graph";

export interface C4ContractEntry {
  node: GraphNode;
  direction: "in" | "out" | "both";
  label: string;
  status: C4ContractStatus;
  signals?: string[];
  imports?: Partial<Record<"in" | "out", GraphEdge["typescript"]>>;
  divergenceNote?: string;
  locator?: string;
  hasDeclared: boolean;
}

export interface C4NodeRelations {
  contracts: C4ContractEntry[];
  declaredInCount: number;
  declaredOutCount: number;
  adrs: Array<{ node: GraphNode; label: string }>;
  specs: Array<{ node: GraphNode; label: string }>;
  activeTasks: Array<{ node: GraphNode; label: string; isDiff: boolean }>;
  archivedTasks: Array<{ node: GraphNode; label: string }>;
  conflicts: Array<{ node: GraphNode; label: string; locator?: string }>;
  missingContracts: Array<{ node: GraphNode; label: string; direction: "in" | "out" }>;
}

const C4_STATUS_RANK: Record<C4ContractStatus, number> = {
  declared: 0, runtime: 1, verified: 2, missing: 3, divergence: 4,
};
const FILE_REF_RE = /^([A-Za-z0-9_./-]+\.[A-Za-z0-9_-]+)(?::(\d+))?/;
const EXCERPT_MAX_LINES = 35;
const GIT_SHA_RE = /^[0-9a-f]{7,40}$/i;

export interface ContractFileRef { path: string; line?: number }
interface WorkItemEntry { node: GraphNode; label: string; isDiff: boolean; hasConflict: boolean }

export function parseRepoFileRef(raw?: string): ContractFileRef | null {
  if (!raw) return null;
  const trimmed = raw.trim().split(/\s+/)[0] ?? "";
  if (!trimmed || trimmed.includes("..")) return null;
  const match = trimmed.match(FILE_REF_RE);
  if (!match?.[1]) return null;
  const line = match[2] ? Number.parseInt(match[2], 10) : undefined;
  return { path: match[1], line: Number.isFinite(line) && (line ?? 0) > 0 ? line : undefined };
}

function extractContractFileRef(item: C4ContractEntry): ContractFileRef | null {
  const candidates: Array<string | undefined> = [
    item.locator,
    item.imports?.out?.samples?.[0],
    item.imports?.in?.samples?.[0],
    item.node.meta?.c4Node?.traces?.[0]?.file,
    ...(item.node.meta?.c4Node?.codePaths ?? []),
  ];
  for (const cand of candidates) {
    const parsed = parseRepoFileRef(cand);
    if (parsed) return parsed;
  }
  return null;
}

function c4StatusChip(status: C4ContractStatus, t: ReturnType<typeof useT>, signals?: string[]) {
  if (status === "verified") {
    const hasHttpSse = Boolean(signals?.some((s) => /\b(http|sse)\b/i.test(s) || s === "http" || s === "sse"));
    const hasEmbed = Boolean(signals?.some((s) => s === "go_embed" || /embed/i.test(s)));
    const text = hasHttpSse ? "HTTP+SSE" : hasEmbed ? "embed" : t("c4.statusCode");
    return { icon: "✓", text, label: `✓ ${text}`, className: "border-border-subtle bg-surface-subtle/80 text-muted-foreground", iconClassName: "text-success-fg" };
  }
  if (status === "runtime") {
    return { icon: "◇", text: "HTTP/SQL", label: "◇ HTTP/SQL", className: "border-border-subtle bg-surface-subtle/60 text-muted-foreground", iconClassName: "text-muted-foreground" };
  }
  if (status === "missing") {
    const text = t("c4.statusMissing");
    return { icon: "?", text, label: `? ${text}`, className: "border-warning-border/80 bg-warning-bg text-warning-fg", iconClassName: "text-warning-fg" };
  }
  if (status === "divergence") {
    const text = t("c4.statusDivergence");
    return { icon: "≠", text, label: `≠ ${text}`, className: "border-danger-border/80 bg-danger-bg text-danger-fg", iconClassName: "text-danger-fg" };
  }
  return { icon: "◇", text: "C4", label: "◇ C4", className: "border-border-subtle bg-surface-subtle/60 text-muted-foreground", iconClassName: "text-muted-foreground" };
}

const cleanContractDescription = (raw: string) => raw.replace(/^(?:зависит|используется)\s*·\s*/i, "").trim();
const cleanC4PeerName = (badge: string) => badge.replace(/^C4\s*·\s*/i, "").trim();
const isGitSha = (value?: string | null) => typeof value === "string" && GIT_SHA_RE.test(value.trim());

function mergeC4ContractEdge(
  contractsByPeer: Map<string, C4ContractEntry>, other: GraphNode, isFwd: boolean, label: string, edge: GraphEdge,
): void {
  const dir: "in" | "out" = isFwd ? "out" : "in";
  const edgeStatus: C4ContractStatus =
    edge.c4Status ?? (edge.kind === "c4_divergence" ? "divergence" : edge.tier === "verified" ? "verified" : "declared");
  const existing = contractsByPeer.get(other.id);
  if (!existing) {
    contractsByPeer.set(other.id, {
      node: other, direction: dir, imports: edge.typescript ? { [dir]: edge.typescript } : undefined,
      label, status: edgeStatus, signals: edge.signals ? [...edge.signals] : undefined,
      divergenceNote: edge.kind === "c4_divergence" ? label : undefined,
      locator: edge.provenance.locator, hasDeclared: edge.kind === "c4_depends_on",
    });
    return;
  }
  if (edge.typescript) existing.imports = { ...existing.imports, [dir]: edge.typescript };
  if (existing.direction !== dir) existing.direction = "both";
  if (C4_STATUS_RANK[edgeStatus] > C4_STATUS_RANK[existing.status]) existing.status = edgeStatus;
  if (edge.signals?.length) {
    const merged = new Set(existing.signals ?? []);
    for (const s of edge.signals) merged.add(s);
    existing.signals = Array.from(merged);
  }
  if (edge.kind === "c4_depends_on" && !existing.hasDeclared) { existing.label = label; existing.hasDeclared = true; }
  if (edge.kind === "c4_divergence") {
    existing.divergenceNote = label;
    if (edge.provenance.locator) existing.locator = edge.provenance.locator;
  } else if (!existing.locator && edge.provenance.locator) {
    existing.locator = edge.provenance.locator;
  }
}

function workItemKey(node: GraphNode): string {
  const entityCode = node.meta?.entity?.code?.trim();
  if (entityCode) return entityCode.toUpperCase();
  if (node.sheetTarget && "code" in node.sheetTarget && node.sheetTarget.code.trim()) return node.sheetTarget.code.trim().toUpperCase();
  const prefixed = node.id.match(/^(?:task|diff|signal):(.+)$/i);
  return prefixed?.[1]?.trim() ? prefixed[1].trim().toUpperCase() : node.id;
}

function hasActualDiffPatch(node: GraphNode): boolean {
  const ent = node.meta?.entity;
  if (!ent) return false;
  return (
    isGitSha(ent.liveRef?.merge?.sha) || isGitSha(ent.oobCommit?.commitSha) ||
    ent.history.some((h) => isGitSha(h.commitSha) || Boolean(h.hasProof)) ||
    isGitSha(ent.sha) || isGitSha(ent.reviewItem?.sha) || isGitSha(ent.inboxItem?.commitSha)
  );
}

function recordWorkItem(workItemsByKey: Map<string, WorkItemEntry>, node: GraphNode, label: string, edge: GraphEdge): void {
  const isDiff = node.kind === "diff";
  const key = workItemKey(node);
  const hasConflict = edge.tier === "conflict";
  const existing = workItemsByKey.get(key);
  if (isDiff) {
    if (existing) { if (hasConflict) existing.hasConflict = true; return; }
    if (!hasActualDiffPatch(node)) return;
    workItemsByKey.set(key, { node, label, isDiff: true, hasConflict });
    return;
  }
  if (!existing) { workItemsByKey.set(key, { node, label, isDiff: false, hasConflict }); return; }
  if (existing.isDiff) { workItemsByKey.set(key, { node, label, isDiff: false, hasConflict: existing.hasConflict || hasConflict }); return; }
  if (hasConflict) existing.hasConflict = true;
}

function collectAdrMediatedSpecs(
  graph: RealityGraph, nodeId: string, adrs: ReadonlyArray<{ node: GraphNode; label: string }>,
  seenSpec: Set<string>, specs: Array<{ node: GraphNode; label: string }>,
): void {
  const c4Node = graph.nodesById.get(`c4:${nodeId}`)?.meta?.c4Node ?? graph.c4Nodes.find((c) => c.id === nodeId);
  const declaredCaps = new Set((c4Node?.capabilities ?? []).map(normalizeSpecSlug).filter(Boolean));
  for (const { node: adrNode } of adrs) {
    for (const edge of graph.adjByNodeId.get(adrNode.id) ?? []) {
      if (edge.kind !== "governs_capability") continue;
      const specId = edge.from === adrNode.id ? edge.to : edge.from;
      if (seenSpec.has(specId)) continue;
      const specNode = graph.nodesById.get(specId);
      if (!specNode || specNode.kind !== "openspec") continue;
      const slug = specNode.id.replace(/^spec:/, "");
      if (declaredCaps.size > 0 && !declaredCaps.has(slug)) continue;
      seenSpec.add(specNode.id);
      specs.push({ node: specNode, label: translate("c4.viaAdr", { badge: adrNode.badge }) });
    }
  }
}

export function computeC4NodeRelations(graph: RealityGraph, nodeId: string): C4NodeRelations {
  const gid = `c4:${nodeId}`;
  const contractsByPeer = new Map<string, C4ContractEntry>();
  let declaredInCount = 0;
  let declaredOutCount = 0;
  const adrs: Array<{ node: GraphNode; label: string }> = [];
  const specs: Array<{ node: GraphNode; label: string }> = [];
  const activeTasks: Array<{ node: GraphNode; label: string; isDiff: boolean }> = [];
  const archivedTasks: Array<{ node: GraphNode; label: string }> = [];
  const conflicts: Array<{ node: GraphNode; label: string; locator?: string }> = [];
  const missingContracts: Array<{ node: GraphNode; label: string; direction: "in" | "out" }> = [];
  const seenAdr = new Set<string>();
  const seenSpec = new Set<string>();
  const seenMissing = new Set<string>();
  const workItemsByKey = new Map<string, WorkItemEntry>();

  for (const e of graph.adjByNodeId.get(gid) ?? []) {
    const isFwd = e.from === gid;
    const other = graph.nodesById.get(isFwd ? e.to : e.from);
    if (!other) continue;
    const label = isFwd ? e.forwardLabel : e.reverseLabel;
    if (e.tier === "conflict") conflicts.push({ node: other, label, locator: e.provenance.locator });
    if (e.c4Status === "missing") {
      const missKey = `${other.id}:${isFwd ? "out" : "in"}`;
      if (!seenMissing.has(missKey)) { seenMissing.add(missKey); missingContracts.push({ node: other, label, direction: isFwd ? "out" : "in" }); }
    }
    if (other.kind === "c4_component") {
      if (e.kind === "c4_depends_on") { if (isFwd) declaredOutCount += 1; else declaredInCount += 1; }
      mergeC4ContractEdge(contractsByPeer, other, isFwd, label, e);
    } else if (other.kind === "adr" && !seenAdr.has(other.id)) {
      seenAdr.add(other.id); adrs.push({ node: other, label });
    } else if (other.kind === "openspec" && !seenSpec.has(other.id)) {
      seenSpec.add(other.id); specs.push({ node: other, label });
    } else if (other.kind === "task" || other.kind === "diff" || other.kind === "signal") {
      recordWorkItem(workItemsByKey, other, label, e);
    }
  }

  collectAdrMediatedSpecs(graph, nodeId, adrs, seenSpec, specs);
  for (const entry of workItemsByKey.values()) {
    if (entry.node.isArchived && !entry.hasConflict) archivedTasks.push({ node: entry.node, label: entry.label });
    else activeTasks.push({ node: entry.node, label: entry.label, isDiff: entry.isDiff });
  }

  const dirOrder: Record<"in" | "both" | "out", number> = { in: 0, both: 1, out: 2 };
  const contracts = Array.from(contractsByPeer.values()).sort((a, b) => {
    if (a.status === "divergence" && b.status !== "divergence") return -1;
    if (b.status === "divergence" && a.status !== "divergence") return 1;
    if (dirOrder[a.direction] !== dirOrder[b.direction]) return dirOrder[a.direction] - dirOrder[b.direction];
    return C4_STATUS_RANK[b.status] - C4_STATUS_RANK[a.status];
  });
  return { contracts, declaredInCount, declaredOutCount, adrs, specs, activeTasks, archivedTasks, conflicts, missingContracts };
}

export function PinnedCodeExcerpt({ fileRef, onUnpin }: { fileRef: ContractFileRef; onUnpin: () => void }) {
  const t = useT();
  const [collapsed, setCollapsed] = React.useState(false);
  const [state, setState] = React.useState<
    | { status: "loading" }
    | { status: "ready"; lines: string[]; startLine: number }
    | { status: "error"; message: string }
  >({ status: "loading" });

  React.useEffect(() => {
    const controller = new AbortController();
    setState({ status: "loading" });
    loadRepositoryFile({ kind: "repository", path: fileRef.path }, controller.signal)
      .then((res) => {
        if (controller.signal.aborted) return;
        const allLines = res.text.replace(/\r\n/g, "\n").split("\n");
        const startIdx = fileRef.line ? Math.max(0, fileRef.line - 6) : 0;
        setState({ status: "ready", lines: allLines.slice(startIdx, startIdx + EXCERPT_MAX_LINES), startLine: startIdx + 1 });
      })
      .catch((err) => {
        if (!controller.signal.aborted) setState({ status: "error", message: err instanceof Error ? err.message : String(err) });
      });
    return () => controller.abort();
  }, [fileRef.path, fileRef.line]);

  return (
    <div data-c4-pinned-code={fileRef.path} className="mt-1.5 overflow-hidden rounded-lg border border-border-subtle bg-surface-subtle/50">
      <div className="flex items-center justify-between gap-2 border-b border-border-subtle/70 px-2.5 py-1 font-mono text-[10px]">
        <span className="truncate text-foreground-secondary">{fileRef.path}{fileRef.line ? `:${fileRef.line}` : ""}</span>
        <div className="flex items-center gap-1 shrink-0">
          <button
            type="button" aria-label={collapsed ? t("c4.codeExpand") : t("c4.codeCollapse")}
            onClick={() => setCollapsed((v) => !v)}
            className="inline-flex items-center gap-0.5 rounded px-1 py-0.5 text-muted-foreground hover:bg-surface hover:text-foreground cursor-pointer"
          >
            {collapsed ? <ChevronDown className="size-3" /> : <ChevronUp className="size-3" />}
            <span>{collapsed ? t("c4.codeShow") : t("c4.codeHide")}</span>
          </button>
          <button
            type="button" aria-label={t("c4.codeUnpin")} onClick={onUnpin}
            className="inline-flex items-center gap-0.5 rounded px-1 py-0.5 text-muted-foreground hover:bg-surface hover:text-foreground cursor-pointer"
          >
            <PinOff className="size-3" />
          </button>
        </div>
      </div>
      {!collapsed && (
        <div className="max-h-[240px] overflow-auto px-2 py-1.5 font-mono text-[10.5px] leading-[1.45]">
          {state.status === "loading" ? (
            <div className="px-1 py-1 text-muted-foreground">{t("c4.codeLoading")}</div>
          ) : state.status === "error" ? (
            <div className="px-1 py-1 text-warning-fg">{t("c4.codeUnavailable")}: {state.message}</div>
          ) : state.lines.length === 0 || (state.lines.length === 1 && state.lines[0] === "") ? (
            <div className="px-1 py-1 text-muted-foreground">{t("c4.codeEmpty")}</div>
          ) : (
            <pre className="m-0">
              {state.lines.map((lineText, idx) => {
                const lineNum = state.startLine + idx;
                return (
                  <div key={lineNum} className={cn("flex gap-2.5 px-1 rounded-xs", fileRef.line === lineNum && "bg-info-bg/45 text-foreground")}>
                    <span className="w-7 shrink-0 select-none text-right text-muted-foreground/65 tabular-nums">{lineNum}</span>
                    <span className="whitespace-pre text-foreground-secondary">{lineText || " "}</span>
                  </div>
                );
              })}
            </pre>
          )}
        </div>
      )}
    </div>
  );
}

function C4ContractImportsList({ item }: { item: C4ContractEntry }) {
  const t = useT();
  return (
    <>
      {(["out", "in"] as const).map((dir) => {
        const ev = item.imports?.[dir];
        if (!ev) return null;
        const dirLabel = dir === "out" ? t("c4.importsOutgoing") : t("c4.importsIncoming");
        return (
          <span key={dir} className="flex flex-col gap-0.5 text-[11px] leading-relaxed text-foreground-secondary [overflow-wrap:anywhere]">
            <span>
              {dirLabel} · {t("c4.importsValues")} {ev.values} · {t("c4.importsTypes")} {ev.types}
              {ev.partial && ` · ${t("c4.importsPartial")}`}
              {!ev.checked && item.direction === "both" && ` · ${t("c4.importsCycleUnchecked")}`}
            </span>
            {ev.cycle?.length ? (
              <span className="font-mono text-warning-fg">{t("c4.importsCycleFound")} · {ev.cycle.join(" → ")}</span>
            ) : ev.checked && !ev.partial ? (
              <span>{t("c4.importsNoCycle")}</span>
            ) : null}
            {ev.samples?.length ? (
              <span className="font-mono text-[10px] text-muted-foreground" title={ev.samples.join("\n")}>{ev.samples[0]}</span>
            ) : null}
          </span>
        );
      })}
      {!item.imports && item.status === "divergence" && item.locator && (
        <span className="font-mono text-[10px] text-muted-foreground truncate">{item.locator}</span>
      )}
    </>
  );
}

function C4ContractCard({
  item, pinned, onTogglePin, onOpenNode,
}: {
  item: C4ContractEntry; pinned: boolean; onTogglePin: () => void; onOpenNode: (node: GraphNode) => void;
}) {
  const t = useT();
  const chip = c4StatusChip(item.status, t, item.signals);
  const peerName = cleanC4PeerName(item.node.badge);
  const dirSymbol = item.direction === "in" ? "←" : item.direction === "out" ? "→" : "⇄";
  const desc = cleanContractDescription(item.label);
  const peerMeta = item.node.meta?.c4Node;
  const roleHint = peerMeta?.container && peerMeta.container !== peerName ? peerMeta.container : null;
  const fileRef = React.useMemo(() => extractContractFileRef(item), [item]);

  return (
    <div
      data-flow-link={item.node.sheetId}
      data-c4-contract-peer={item.node.id}
      data-c4-contract-status={item.status}
      className={cn(
        "group relative flex flex-col gap-1.5 overflow-hidden rounded-xl border px-3.5 py-2.5 pl-4 text-left transition-all duration-150",
        item.status === "divergence"
          ? "border-danger-border/80 bg-danger-bg/25 hover:border-danger-fg/75"
          : item.status === "missing"
            ? "border-warning-border/80 bg-warning-bg/20 hover:border-warning-fg/75"
            : "border-border/80 bg-surface coss-panel hover:border-c4-bar/65",
      )}
    >
      <span
        aria-hidden="true"
        className={cn(
          "absolute inset-y-2 left-0 w-[2.5px] rounded-r-full transition-colors duration-150",
          item.status === "divergence" ? "bg-danger-fg/85" : item.status === "missing" ? "bg-warning-fg/80" : "bg-c4-bar/40 group-hover:bg-c4-bar",
        )}
      />
      <div className="flex items-center justify-between gap-2 min-w-0">
        <button type="button" onClick={() => onOpenNode(item.node)} className="flex items-center gap-1.5 min-w-0 text-left cursor-pointer">
          <span className="font-mono text-[11px] text-muted-foreground/75 shrink-0">{dirSymbol}</span>
          <span className="truncate font-mono text-[12px] font-semibold text-foreground group-hover:text-c4-fg transition-colors">{peerName}</span>
          {roleHint && <span className="hidden xl:inline truncate font-mono text-[10px] text-muted-foreground/65">{roleHint}</span>}
          <ArrowUpRight className="size-3 shrink-0 text-muted-foreground/0 transition-all duration-150 group-hover:text-c4-fg group-hover:translate-x-0.5 group-hover:-translate-y-0.5" />
        </button>
        <span className="inline-flex items-center gap-1 shrink-0">
          {fileRef && (
            <button
              type="button" data-c4-pin-code={fileRef.path} aria-pressed={pinned}
              title={pinned ? t("c4.codeUnpin") : t("c4.codePin")}
              onClick={onTogglePin}
              className={cn(
                "inline-flex items-center gap-1 rounded-md border px-1.5 py-0.5 font-mono text-[9.5px] font-medium leading-none transition-colors cursor-pointer",
                pinned ? "border-info-border bg-info-bg/70 text-info-fg" : "border-border-subtle bg-surface-subtle/70 text-muted-foreground hover:border-border-strong hover:text-foreground",
              )}
            >
              {pinned ? <PinOff className="size-2.5" /> : <Pin className="size-2.5" />}
              <span>{pinned ? t("c4.codeUnpinShort") : t("c4.codePin")}</span>
            </button>
          )}
          <span className={cn("inline-flex items-center gap-1 rounded-md border px-1.5 py-0.5 font-mono text-[9.5px] font-medium leading-none", chip.className)}>
            <span className={chip.iconClassName}>{chip.icon}</span>
            <span>{chip.text}</span>
          </span>
        </span>
      </div>
      <button type="button" onClick={() => onOpenNode(item.node)} className="flex flex-col gap-1 text-left cursor-pointer">
        <span className="text-[11.5px] leading-[1.42] text-muted-foreground line-clamp-2 group-hover:text-foreground-secondary transition-colors">{desc}</span>
        {item.divergenceNote && cleanContractDescription(item.divergenceNote) !== desc && (
          <span className="font-mono text-[10px] text-danger-fg line-clamp-1">{item.divergenceNote}</span>
        )}
        <C4ContractImportsList item={item} />
      </button>
      {pinned && fileRef && <PinnedCodeExcerpt fileRef={fileRef} onUnpin={onTogglePin} />}
    </div>
  );
}

export function C4ContractsSection({
  contracts, declaredInCount, declaredOutCount, onOpenNode,
}: {
  contracts: C4ContractEntry[]; declaredInCount: number; declaredOutCount: number; onOpenNode: (node: GraphNode) => void;
}) {
  const t = useT();
  const [pinnedPeers, setPinnedPeers] = React.useState<Set<string>>(() => new Set());
  if (contracts.length === 0) return null;
  const groups = [
    { key: "both", title: t("c4.dirBidirectional"), items: contracts.filter((c) => c.direction === "both") },
    { key: "in", title: t("c4.dirIncoming"), items: contracts.filter((c) => c.direction === "in") },
    { key: "out", title: t("c4.dirOutgoing"), items: contracts.filter((c) => c.direction === "out") },
  ].filter((g) => g.items.length > 0);
  const togglePin = (peerId: string) => {
    setPinnedPeers((prev) => {
      const next = new Set(prev);
      if (next.has(peerId)) next.delete(peerId);
      else next.add(peerId);
      return next;
    });
  };

  return (
    <section data-c4-contracts="true" className="space-y-3">
      <div className="flex items-center justify-between gap-2 px-0.5">
        <span className="text-[10.5px] font-semibold uppercase tracking-[0.06em] text-muted-foreground/85 tabular-nums">
          {t("c4.contractsHeading")} ({t("c4.contractsMeta", { inCount: declaredInCount, outCount: declaredOutCount })})
        </span>
      </div>
      <div className="space-y-3.5">
        {groups.map((grp) => (
          <div key={grp.key} className="space-y-2">
            {groups.length > 1 && (
              <div className="flex items-center justify-between px-0.5 text-[10px] font-semibold uppercase tracking-wider text-muted-foreground/80">
                <span>{grp.title}</span>
                <span className="font-mono tabular-nums">{grp.items.length}</span>
              </div>
            )}
            <div className="grid gap-2 @[480px]:grid-cols-2">
              {grp.items.map((item) => (
                <C4ContractCard
                  key={item.node.id} item={item} pinned={pinnedPeers.has(item.node.id)}
                  onTogglePin={() => togglePin(item.node.id)} onOpenNode={onOpenNode}
                />
              ))}
            </div>
          </div>
        ))}
      </div>
    </section>
  );
}
