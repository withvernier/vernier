import type { KnowledgeResponse } from "@/api/generated/model";
import type { C4Node, KnowledgeDoc } from "@/data/mock-desk-types";

function pluralRu(n: number, one: string, few: string, many: string): string {
  const abs = Math.abs(n) % 100;
  const mod10 = abs % 10;
  if (abs >= 11 && abs <= 19) return many;
  if (mod10 === 1) return one;
  if (mod10 >= 2 && mod10 <= 4) return few;
  return many;
}

export function extractCleanMarkdownLead(md: string, maxLen = 220): string {
  const withoutFrontmatter = md.replace(/^---\r?\n[\s\S]*?\r?\n---\r?\n*/, "");
  const lines = withoutFrontmatter
    .split("\n")
    .map((l) => l.trim())
    .filter((l) => l && !l.startsWith("#") && !l.startsWith("---") && !l.startsWith("<!--"));
  const joined = lines
    .slice(0, 3)
    .join(" ")
    .replace(/\[([^\]]+)\]\([^)]+\)/g, "$1")
    .replace(/[`*_~]/g, "")
    .replace(/\s+/g, " ")
    .trim();
  if (joined.length <= maxLen) return joined;
  return joined.slice(0, maxLen).replace(/\s+\S*$/, "") + "…";
}

type OptionalKnowledgeMeta = {
  updated_at?: string;
  updated_sha?: string;
};

export function formatKnowledgeUpdated(
  item: OptionalKnowledgeMeta,
  fallbackSha: string,
): string {
  const rawAt = typeof item.updated_at === "string" ? item.updated_at.trim() : "";
  const rawSha = typeof item.updated_sha === "string" ? item.updated_sha.trim() : "";
  const formattedAt =
    rawAt && /^\d{4}-\d{2}-\d{2}T/.test(rawAt) ? rawAt.slice(0, 10) : rawAt;
  const shortSha = rawSha ? rawSha.slice(0, 7) : "";
  if (formattedAt && shortSha) return `${formattedAt} · ${shortSha}`;
  if (formattedAt) return formattedAt;
  if (shortSha) return shortSha;
  return fallbackSha.slice(0, 7);
}

export function mapKnowledgeToDocs(k: KnowledgeResponse): KnowledgeDoc[] {
  const docs: KnowledgeDoc[] = [];

  for (const spec of k.specs ?? []) {
    docs.push({
      id: `live-spec-${spec.path}`,
      category: "spec",
      code: spec.path,
      title: spec.name,
      status: "Live · " + k.branch,
      updated: formatKnowledgeUpdated(
        spec as typeof spec & OptionalKnowledgeMeta,
        k.sha,
      ),
      summary: extractCleanMarkdownLead(spec.body),
      sections: spec.body
        ? [{ heading: "Спецификация", body: spec.body }]
        : undefined,
      requirements: (spec.requirements ?? []).map((r, i) => ({
        id: `REQ-${i + 1}`,
        title: r.name,
        scenarios: (r.scenarios ?? []).map((s) => s.name),
      })),
    });
  }

  for (const adr of k.adrs ?? []) {
    docs.push({
      id: `live-adr-${adr.id}`,
      category: "adr",
      code: adr.id,
      title: adr.title,
      status: adr.status || "Live",
      updated: formatKnowledgeUpdated(
        adr as typeof adr & OptionalKnowledgeMeta,
        k.sha,
      ),
      affectsC4: adr.affects_c4 ?? [],
      capabilities: adr.capabilities ?? [],
      filePath: adr.path,
      summary: extractCleanMarkdownLead(adr.body),
      sections: [{ heading: "Текст ADR", body: adr.body }],
    });
  }

  const components = k.architecture?.components ?? [];
  const containers = k.architecture?.containers ?? [];
  const relations = k.architecture?.relations ?? [];
  const traces = k.architecture?.traces ?? [];
  if (components.length > 0 || containers.length > 0 || relations.length > 0) {
    const tracesByComp = new Map<string, { file: string; symbol: string; test: string }[]>();
    for (const tr of traces) {
      const list = tracesByComp.get(tr.component) ?? [];
      list.push({ file: tr.file, symbol: tr.symbol, test: tr.test });
      tracesByComp.set(tr.component, list);
    }
    const containerLayer = (containerId: string): "client" | "core" | "storage" => {
      const c = containerId.toLowerCase();
      if (c.includes("mail") || c.includes("ui") || c.includes("browser") || c.includes("cli")) {
        return "client";
      }
      if (c.includes("postgres") || c.includes("db") || c.includes("storage") || c.includes("git")) {
        return "storage";
      }
      return "core";
    };
    const c4Nodes: C4Node[] =
      components.length > 0
        ? components.map((c) => ({
            id: c.id,
            label: c.name || c.id,
            tech: (c.code ?? []).slice(0, 2).join(" · ") || c.container,
            layer: containerLayer(c.container || c.id),
            container: c.container,
            codePaths: c.code ?? [],
            capabilities: c.capabilities ?? [],
            traces: tracesByComp.get(c.id) ?? [],
          }))
        : containers.map((c, idx) => ({
            id: c.id,
            label: c.name,
            tech: c.id,
            layer: idx < 2 ? "client" : idx < 4 ? "core" : "storage",
          }));
    docs.push({
      id: "live-c4",
      category: "c4",
      code: "C4 · Live Architecture",
      title: k.architecture?.system?.name || "Архитектура системы",
      status: "Live · " + k.branch,
      updated: k.sha.slice(0, 7),
      summary: `Документ из базы знаний · ${c4Nodes.length} ${pluralRu(c4Nodes.length, "компонент", "компонента", "компонентов")} C4 · ${relations.length} ${pluralRu(relations.length, "контракт", "контракта", "контрактов")} · ${traces.length} ${pluralRu(traces.length, "трасса", "трассы", "трасс")} кода.`,
      c4Nodes,
      relations: relations.map((r) => ({ from: r.from, to: r.to, label: r.label })),
    });
  }

  return docs;
}
