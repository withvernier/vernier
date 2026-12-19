import { ArrowUpRight } from "lucide-react";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import {
  normalizeSpecSlug,
  type C4ContractStatus,
  type GraphEdge,
  type GraphNode,
  type RealityGraph,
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
  declared: 0,
  runtime: 1,
  verified: 2,
  missing: 3,
  divergence: 4,
};

function c4StatusChip(
  status: C4ContractStatus,
  signals?: string[],
): {
  icon: string;
  text: string;
  label: string;
  className: string;
  iconClassName: string;
} {
  switch (status) {
    case "verified": {
      const hasHttpSse = Boolean(
        signals?.some((s) => /\b(http|sse)\b/i.test(s) || s === "http" || s === "sse"),
      );
      const hasEmbed = Boolean(
        signals?.some((s) => s === "go_embed" || /embed/i.test(s)),
      );
      const text = hasHttpSse ? "HTTP+SSE" : hasEmbed ? "embed" : "код";
      return {
        icon: "✓",
        text,
        label: `✓ ${text}`,
        className: "border-border-subtle bg-surface-subtle/80 text-muted-foreground",
        iconClassName: "text-success-fg",
      };
    }
    case "runtime":
      return {
        icon: "◇",
        text: "HTTP/SQL",
        label: "◇ HTTP/SQL",
        className: "border-border-subtle bg-surface-subtle/60 text-muted-foreground",
        iconClassName: "text-muted-foreground",
      };
    case "missing":
      return {
        icon: "?",
        text: "не найдено",
        label: "? не найдено",
        className: "border-warning-border/80 bg-warning-bg text-warning-fg",
        iconClassName: "text-warning-fg",
      };
    case "divergence":
      return {
        icon: "≠",
        text: "расхождение",
        label: "≠ расхождение",
        className: "border-danger-border/80 bg-danger-bg text-danger-fg",
        iconClassName: "text-danger-fg",
      };
    default:
      return {
        icon: "◇",
        text: "C4",
        label: "◇ C4",
        className: "border-border-subtle bg-surface-subtle/60 text-muted-foreground",
        iconClassName: "text-muted-foreground",
      };
  }
}

function cleanContractDescription(raw: string): string {
  return raw.replace(/^(?:зависит|используется)\s*·\s*/i, "").trim();
}

function cleanC4PeerName(badge: string): string {
  return badge.replace(/^C4\s*·\s*/i, "").trim();
}

function mergeC4ContractEdge(
  contractsByPeer: Map<string, C4ContractEntry>,
  other: GraphNode,
  isFwd: boolean,
  label: string,
  edge: GraphEdge,
): void {
  const dir: "in" | "out" = isFwd ? "out" : "in";
  const edgeStatus: C4ContractStatus =
    edge.c4Status ??
    (edge.kind === "c4_divergence"
      ? "divergence"
      : edge.tier === "verified"
        ? "verified"
        : "declared");
  const existing = contractsByPeer.get(other.id);
  if (!existing) {
    contractsByPeer.set(other.id, {
      node: other,
      direction: dir,
      imports: edge.typescript ? { [dir]: edge.typescript } : undefined,
      label,
      status: edgeStatus,
      signals: edge.signals ? [...edge.signals] : undefined,
      divergenceNote: edge.kind === "c4_divergence" ? label : undefined,
      locator: edge.provenance.locator,
      hasDeclared: edge.kind === "c4_depends_on",
    });
    return;
  }
  if (edge.typescript) existing.imports = { ...existing.imports, [dir]: edge.typescript };
  if (existing.direction !== dir) {
    existing.direction = "both";
  }
  if (C4_STATUS_RANK[edgeStatus] > C4_STATUS_RANK[existing.status]) {
    existing.status = edgeStatus;
  }
  if (edge.signals && edge.signals.length > 0) {
    const merged = new Set(existing.signals ?? []);
    for (const s of edge.signals) merged.add(s);
    existing.signals = Array.from(merged);
  }
  if (edge.kind === "c4_depends_on" && !existing.hasDeclared) {
    existing.label = label;
    existing.hasDeclared = true;
  }
  if (edge.kind === "c4_divergence") {
    existing.divergenceNote = label;
    if (edge.provenance.locator) existing.locator = edge.provenance.locator;
  } else if (!existing.locator && edge.provenance.locator) {
    existing.locator = edge.provenance.locator;
  }
}

const GIT_SHA_RE = /^[0-9a-f]{7,40}$/i;

interface WorkItemEntry {
  node: GraphNode;
  label: string;
  isDiff: boolean;
  hasConflict: boolean;
}

function isGitSha(value?: string | null): boolean {
  return typeof value === "string" && GIT_SHA_RE.test(value.trim());
}

function workItemKey(node: GraphNode): string {
  const entityCode = node.meta?.entity?.code?.trim();
  if (entityCode) return entityCode.toUpperCase();
  if (node.sheetTarget && "code" in node.sheetTarget && node.sheetTarget.code.trim()) {
    return node.sheetTarget.code.trim().toUpperCase();
  }
  const prefixed = node.id.match(/^(?:task|diff|signal):(.+)$/i);
  if (prefixed?.[1]?.trim()) return prefixed[1].trim().toUpperCase();
  return node.id;
}

function hasActualDiffPatch(node: GraphNode): boolean {
  const ent = node.meta?.entity;
  if (!ent) return false;
  if (isGitSha(ent.liveRef?.merge?.sha)) return true;
  if (isGitSha(ent.oobCommit?.commitSha)) return true;
  if (ent.history.some((h) => isGitSha(h.commitSha) || Boolean(h.hasProof))) return true;
  if (isGitSha(ent.sha)) return true;
  if (isGitSha(ent.reviewItem?.sha)) return true;
  if (isGitSha(ent.inboxItem?.commitSha)) return true;
  return false;
}

function recordWorkItem(
  workItemsByKey: Map<string, WorkItemEntry>,
  node: GraphNode,
  label: string,
  edge: GraphEdge,
): void {
  const isDiff = node.kind === "diff";
  const key = workItemKey(node);
  const hasConflict = edge.tier === "conflict";
  const existing = workItemsByKey.get(key);

  if (isDiff) {
    if (existing) {
      if (hasConflict) existing.hasConflict = true;
      return;
    }
    if (!hasActualDiffPatch(node)) {
      return;
    }
    workItemsByKey.set(key, { node, label, isDiff: true, hasConflict });
    return;
  }

  if (!existing) {
    workItemsByKey.set(key, { node, label, isDiff: false, hasConflict });
    return;
  }

  if (existing.isDiff) {
    workItemsByKey.set(key, {
      node,
      label,
      isDiff: false,
      hasConflict: existing.hasConflict || hasConflict,
    });
    return;
  }

  if (hasConflict) {
    existing.hasConflict = true;
  }
}

function collectAdrMediatedSpecs(
  graph: RealityGraph,
  nodeId: string,
  adrs: ReadonlyArray<{ node: GraphNode; label: string }>,
  seenSpec: Set<string>,
  specs: Array<{ node: GraphNode; label: string }>,
): void {
  const c4Node =
    graph.nodesById.get(`c4:${nodeId}`)?.meta?.c4Node ??
    graph.c4Nodes.find((c) => c.id === nodeId);
  const declaredCaps = new Set(
    (c4Node?.capabilities ?? []).map(normalizeSpecSlug).filter(Boolean),
  );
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
      specs.push({ node: specNode, label: `через ${adrNode.badge}` });
    }
  }
}

export function computeC4NodeRelations(
  graph: RealityGraph,
  nodeId: string,
): C4NodeRelations {
  const gid = `c4:${nodeId}`;
  const edges = graph.adjByNodeId.get(gid) ?? [];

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
  const workItemsByKey = new Map<string, WorkItemEntry>();
  const seenMissing = new Set<string>();

  for (const e of edges) {
    const isFwd = e.from === gid;
    const otherId = isFwd ? e.to : e.from;
    const other = graph.nodesById.get(otherId);
    if (!other) continue;
    const label = isFwd ? e.forwardLabel : e.reverseLabel;

    if (e.tier === "conflict") {
      conflicts.push({ node: other, label, locator: e.provenance.locator });
    }
    if (e.c4Status === "missing") {
      const missKey = `${other.id}:${isFwd ? "out" : "in"}`;
      if (!seenMissing.has(missKey)) {
        seenMissing.add(missKey);
        missingContracts.push({ node: other, label, direction: isFwd ? "out" : "in" });
      }
    }

    if (other.kind === "c4_component") {
      if (e.kind === "c4_depends_on") {
        if (isFwd) declaredOutCount += 1;
        else declaredInCount += 1;
      }
      mergeC4ContractEdge(contractsByPeer, other, isFwd, label, e);
    } else if (other.kind === "adr" && !seenAdr.has(other.id)) {
      seenAdr.add(other.id);
      adrs.push({ node: other, label });
    } else if (other.kind === "openspec" && !seenSpec.has(other.id)) {
      seenSpec.add(other.id);
      specs.push({ node: other, label });
    } else if (other.kind === "task" || other.kind === "diff" || other.kind === "signal") {
      recordWorkItem(workItemsByKey, other, label, e);
    }
  }

  collectAdrMediatedSpecs(graph, nodeId, adrs, seenSpec, specs);

  for (const entry of workItemsByKey.values()) {
    if (entry.node.isArchived && !entry.hasConflict) {
      archivedTasks.push({ node: entry.node, label: entry.label });
    } else {
      activeTasks.push({ node: entry.node, label: entry.label, isDiff: entry.isDiff });
    }
  }

  const dirOrder: Record<"in" | "both" | "out", number> = { in: 0, both: 1, out: 2 };
  const contracts = Array.from(contractsByPeer.values()).sort((a, b) => {
    if (a.status === "divergence" && b.status !== "divergence") return -1;
    if (b.status === "divergence" && a.status !== "divergence") return 1;
    if (dirOrder[a.direction] !== dirOrder[b.direction]) {
      return dirOrder[a.direction] - dirOrder[b.direction];
    }
    return C4_STATUS_RANK[b.status] - C4_STATUS_RANK[a.status];
  });

  return {
    contracts,
    declaredInCount,
    declaredOutCount,
    adrs,
    specs,
    activeTasks,
    archivedTasks,
    conflicts,
    missingContracts,
  };
}

function C4ContractCard({
  item,
  onOpenNode,
}: {
  item: C4ContractEntry;
  onOpenNode: (node: GraphNode) => void;
}) {
  const chip = c4StatusChip(item.status, item.signals);
  const peerName = cleanC4PeerName(item.node.badge);
  const dirSymbol = item.direction === "in" ? "←" : item.direction === "out" ? "→" : "⇄";
  const desc = cleanContractDescription(item.label);
  const peerMeta = item.node.meta?.c4Node;
  const roleHint =
    peerMeta?.container && peerMeta.container !== peerName ? peerMeta.container : null;

  return (
    <button
      type="button"
      data-flow-link={item.node.sheetId}
      data-c4-contract-peer={item.node.id}
      data-c4-contract-status={item.status}
      onClick={() => onOpenNode(item.node)}
      className={cn(
        "group relative flex flex-col gap-1.5 overflow-hidden rounded-xl border px-3.5 py-2.5 pl-4 text-left transition-all duration-150 cursor-pointer",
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
          item.status === "divergence"
            ? "bg-danger-fg/85"
            : item.status === "missing"
              ? "bg-warning-fg/80"
              : "bg-c4-bar/40 group-hover:bg-c4-bar",
        )}
      />
      <div className="flex items-center justify-between gap-2 min-w-0">
        <span className="flex items-center gap-1.5 min-w-0">
          <span className="font-mono text-[11px] text-muted-foreground/75 shrink-0">
            {dirSymbol}
          </span>
          <span className="truncate font-mono text-[12px] font-semibold text-foreground group-hover:text-c4-fg transition-colors">
            {peerName}
          </span>
          {roleHint && (
            <span className="hidden xl:inline truncate font-mono text-[10px] text-muted-foreground/65">
              {roleHint}
            </span>
          )}
        </span>
        <span className="inline-flex items-center gap-1 shrink-0">
          <span
            className={cn(
              "inline-flex items-center gap-1 rounded-md border px-1.5 py-0.5 font-mono text-[9.5px] font-medium leading-none",
              chip.className,
            )}
          >
            <span className={chip.iconClassName}>{chip.icon}</span>
            <span>{chip.text}</span>
          </span>
          <ArrowUpRight className="size-3 text-muted-foreground/0 transition-all duration-150 group-hover:text-c4-fg group-hover:translate-x-0.5 group-hover:-translate-y-0.5" />
        </span>
      </div>
      <span className="text-[11.5px] leading-[1.42] text-muted-foreground line-clamp-2 group-hover:text-foreground-secondary transition-colors">
        {desc}
      </span>
      {item.divergenceNote && cleanContractDescription(item.divergenceNote) !== desc && (
        <span className="font-mono text-[10px] text-danger-fg line-clamp-1">
          {item.divergenceNote}
        </span>
      )}
      {(["out", "in"] as const).map((dir) => {
        const ev = item.imports?.[dir];
        if (!ev) return null;
        return (
          <span key={dir} className="flex flex-col gap-0.5 text-[11px] leading-relaxed text-foreground-secondary [overflow-wrap:anywhere]">
            <span>
              {dir === "out" ? "Исходящие" : "Входящие"} · обычные {ev.values} · только типы {ev.types}
              {ev.partial && " · неполное покрытие"}
              {!ev.checked && item.direction === "both" && " · цикл не проверялся"}
            </span>
            {ev.cycle?.length ? (
              <span className="font-mono text-warning-fg">Цикл файлов · {ev.cycle.join(" → ")}</span>
            ) : ev.checked && !ev.partial ? (
              <span>Цикл статических импортов не найден</span>
            ) : null}
            {ev.samples?.length ? (
              <span className="font-mono text-[10px] text-muted-foreground" title={ev.samples.join("\n")}>{ev.samples[0]}</span>
            ) : null}
          </span>
        );
      })}
      {!item.imports && item.status === "divergence" && item.locator && (
        <span className="font-mono text-[10px] text-muted-foreground truncate">
          {item.locator}
        </span>
      )}
    </button>
  );
}

export function C4ContractsSection({
  contracts,
  declaredInCount,
  declaredOutCount,
  onOpenNode,
}: {
  contracts: C4ContractEntry[];
  declaredInCount: number;
  declaredOutCount: number;
  onOpenNode: (node: GraphNode) => void;
}) {
  const t = useT();
  if (contracts.length === 0) return null;
  const groups = [
    {
      key: "both",
      title: "⇄ Двунаправленные",
      items: contracts.filter((c) => c.direction === "both"),
    },
    {
      key: "in",
      title: "← Входящие",
      items: contracts.filter((c) => c.direction === "in"),
    },
    {
      key: "out",
      title: "→ Исходящие",
      items: contracts.filter((c) => c.direction === "out"),
    },
  ].filter((g) => g.items.length > 0);
  const showGroupHeaders = groups.length > 1;

  return (
    <section data-c4-contracts="true" className="space-y-3">
      <div className="flex items-center justify-between gap-2 px-0.5">
        <span className="text-[10.5px] font-semibold uppercase tracking-[0.06em] text-muted-foreground/85 tabular-nums">
          {t("c4.contractsHeading")} (
          {t("c4.contractsMeta", {
            inCount: declaredInCount,
            outCount: declaredOutCount,
          })}
          )
        </span>
      </div>

      <div className="space-y-3.5">
        {groups.map((grp) => (
          <div key={grp.key} className="space-y-2">
            {showGroupHeaders && (
              <div className="flex items-center justify-between px-0.5 text-[10px] font-semibold uppercase tracking-wider text-muted-foreground/80">
                <span>{grp.title}</span>
                <span className="font-mono tabular-nums">{grp.items.length}</span>
              </div>
            )}
            <div className="grid gap-2 @[480px]:grid-cols-2">
              {grp.items.map((item) => (
                <C4ContractCard key={item.node.id} item={item} onOpenNode={onOpenNode} />
              ))}
            </div>
          </div>
        ))}
      </div>
    </section>
  );
}
