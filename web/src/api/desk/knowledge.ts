import type { KnowledgeResponse } from "@/api/generated/model";
import type { C4Node, KnowledgeDoc } from "@/data/mock-desk-types";
import { getLocale, plural, t, type Locale, type PluralForms } from "@/lib/i18n";

interface C4SummaryCopy {
  prefix: string;
  components: PluralForms;
  relations: PluralForms;
  traces: PluralForms;
  period: string;
  adrHeading: string;
  defaultTitle: string;
}

const C4_SUMMARY_COPY: Record<Locale, C4SummaryCopy> = {
  en: {
    prefix: "Knowledge base document",
    components: { one: "{count} C4 component", other: "{count} C4 components" },
    relations: { one: "{count} contract", other: "{count} contracts" },
    traces: { one: "{count} code trace", other: "{count} code traces" },
    period: ".",
    adrHeading: "ADR Text",
    defaultTitle: "System Architecture",
  },
  ru: {
    prefix: "Документ из базы знаний",
    components: {
      one: "{count} компонент C4",
      few: "{count} компонента C4",
      many: "{count} компонентов C4",
      other: "{count} компонентов C4",
    },
    relations: {
      one: "{count} контракт",
      few: "{count} контракта",
      many: "{count} контрактов",
      other: "{count} контрактов",
    },
    traces: {
      one: "{count} трасса кода",
      few: "{count} трассы кода",
      many: "{count} трасс кода",
      other: "{count} трасс кода",
    },
    period: ".",
    adrHeading: "Текст ADR",
    defaultTitle: "Архитектура системы",
  },
  de: {
    prefix: "Wissensdatenbank-Dokument",
    components: { one: "{count} C4-Komponente", other: "{count} C4-Komponenten" },
    relations: { one: "{count} Vertrag", other: "{count} Verträge" },
    traces: { one: "{count} Code-Spur", other: "{count} Code-Spuren" },
    period: ".",
    adrHeading: "ADR-Text",
    defaultTitle: "Systemarchitektur",
  },
  es: {
    prefix: "Documento de la base de conocimiento",
    components: { one: "{count} componente C4", other: "{count} componentes C4" },
    relations: { one: "{count} contrato", other: "{count} contratos" },
    traces: { one: "{count} traza de código", other: "{count} trazas de código" },
    period: ".",
    adrHeading: "Texto ADR",
    defaultTitle: "Arquitectura del sistema",
  },
  fr: {
    prefix: "Document de la base de connaissances",
    components: { one: "{count} composant C4", other: "{count} composants C4" },
    relations: { one: "{count} contrat", other: "{count} contrats" },
    traces: { one: "{count} trace de code", other: "{count} traces de code" },
    period: ".",
    adrHeading: "Texte ADR",
    defaultTitle: "Architecture du système",
  },
  "pt-BR": {
    prefix: "Documento da base de conhecimento",
    components: { one: "{count} componente C4", other: "{count} componentes C4" },
    relations: { one: "{count} contrato", other: "{count} contratos" },
    traces: { one: "{count} trilha de código", other: "{count} trilhas de código" },
    period: ".",
    adrHeading: "Texto ADR",
    defaultTitle: "Arquitetura do sistema",
  },
  ja: {
    prefix: "ナレッジベース文書",
    components: { one: "C4 コンポーネント {count}", other: "C4 コンポーネント {count}" },
    relations: { one: "コントラクト {count}", other: "コントラクト {count}" },
    traces: { one: "コードトレース {count}", other: "コードトレース {count}" },
    period: "。",
    adrHeading: "ADR 本文",
    defaultTitle: "システムアーキテクチャ",
  },
  ko: {
    prefix: "지식 베이스 문서",
    components: { one: "C4 컴포넌트 {count}개", other: "C4 컴포넌트 {count}개" },
    relations: { one: "계약 {count}개", other: "계약 {count}개" },
    traces: { one: "코드 추적 {count}개", other: "코드 추적 {count}개" },
    period: ".",
    adrHeading: "ADR 본문",
    defaultTitle: "시스템 아키텍처",
  },
  "zh-CN": {
    prefix: "知识库文档",
    components: { one: "{count} 个 C4 组件", other: "{count} 个 C4 组件" },
    relations: { one: "{count} 个契约", other: "{count} 个契约" },
    traces: { one: "{count} 条代码追踪", other: "{count} 条代码追踪" },
    period: "。",
    adrHeading: "ADR 正文",
    defaultTitle: "系统架构",
  },
};

export function formatC4KnowledgeSummary(
  componentCount: number,
  relationCount: number,
  traceCount: number,
  locale: Locale = getLocale(),
): string {
  const copy = C4_SUMMARY_COPY[locale] ?? C4_SUMMARY_COPY.en;
  const componentsPart = plural(componentCount, copy.components, locale);
  const relationsPart = plural(relationCount, copy.relations, locale);
  const tracesPart = plural(traceCount, copy.traces, locale);
  return `${copy.prefix} · ${componentsPart} · ${relationsPart} · ${tracesPart}${copy.period}`;
}

function splitGraphemes(text: string): string[] {
  if (!text) return [];
  if (typeof Intl !== "undefined" && typeof Intl.Segmenter === "function") {
    const segmenter = new Intl.Segmenter(undefined, { granularity: "grapheme" });
    return Array.from(segmenter.segment(text), (part) => part.segment);
  }
  return Array.from(text);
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
  const graphemes = splitGraphemes(joined);
  if (graphemes.length <= maxLen) return joined;
  if (maxLen <= 0) return "";
  return graphemes.slice(0, maxLen).join("").replace(/\s+\S*$/, "") + "…";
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

export function mapKnowledgeToDocs(
  k: KnowledgeResponse,
  locale: Locale = getLocale(),
): KnowledgeDoc[] {
  const docs: KnowledgeDoc[] = [];
  const copy = C4_SUMMARY_COPY[locale] ?? C4_SUMMARY_COPY.en;
  const specHeading = t("overlay.specFallback", undefined, locale);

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
        ? [{ heading: specHeading, body: spec.body }]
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
      sections: [{ heading: copy.adrHeading, body: adr.body }],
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
      title: k.architecture?.system?.name || copy.defaultTitle,
      status: "Live · " + k.branch,
      updated: k.sha.slice(0, 7),
      summary: formatC4KnowledgeSummary(c4Nodes.length, relations.length, traces.length, locale),
      c4Nodes,
      relations: relations.map((r) => ({ from: r.from, to: r.to, label: r.label })),
    });
  }

  return docs;
}
