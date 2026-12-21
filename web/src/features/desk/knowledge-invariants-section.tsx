import { QueryClient, QueryClientContext } from "@tanstack/react-query";
import { ArrowUpRight, FileCode2, Layers, ShieldCheck } from "lucide-react";
import * as React from "react";
import { useGetKnowledge } from "@/api/generated/desk";
import type { KnowledgeSpecDocument, SpecInvariant } from "@/api/generated/model";
import { DisclosureSection } from "@/components/ui/disclosure-section";
import type { C4Node } from "@/data/mock-desk-types";
import { cn } from "@/lib/cn";
import { type Locale, useLocale } from "@/lib/i18n";
import { normalizeSpecSlug, useDeskNav } from "@/lib/nav-graph";

export interface InvariantsCopy {
  sectionTitle: string;
  c4SectionTitle: string;
  propertyLabel: string;
  testsLabel: string;
  openSpecAria: string;
  openTestAria: string;
  emptyCatalog: string;
  emptyC4: string;
}

export const INVARIANTS_LABELS: Record<Locale, InvariantsCopy> = {
  en: {
    sectionTitle: "System invariants", c4SectionTitle: "Invariants", propertyLabel: "Property", testsLabel: "Checks",
    openSpecAria: "Open specification", openTestAria: "Open test file",
    emptyCatalog: "No system invariants declared.", emptyC4: "No invariants linked to this component.",
  },
  ru: {
    sectionTitle: "Системные инварианты", c4SectionTitle: "Инварианты", propertyLabel: "Свойство", testsLabel: "Проверки",
    openSpecAria: "Открыть спецификацию", openTestAria: "Открыть файл проверки",
    emptyCatalog: "Системные инварианты не объявлены.", emptyC4: "Для этого компонента инварианты не привязаны.",
  },
  de: {
    sectionTitle: "Systeminvarianten", c4SectionTitle: "Invarianten", propertyLabel: "Eigenschaft", testsLabel: "Prüfungen",
    openSpecAria: "Spezifikation öffnen", openTestAria: "Testdatei öffnen",
    emptyCatalog: "Keine Systeminvarianten deklariert.", emptyC4: "Keine Invarianten mit dieser Komponente verknüpft.",
  },
  es: {
    sectionTitle: "Invariantes del sistema", c4SectionTitle: "Invariantes", propertyLabel: "Propiedad", testsLabel: "Verificaciones",
    openSpecAria: "Abrir especificación", openTestAria: "Abrir archivo de prueba",
    emptyCatalog: "No hay invariantes del sistema declaradas.", emptyC4: "No hay invariantes vinculadas a este componente.",
  },
  fr: {
    sectionTitle: "Invariants système", c4SectionTitle: "Invariants", propertyLabel: "Propriété", testsLabel: "Vérifications",
    openSpecAria: "Ouvrir la spécification", openTestAria: "Ouvrir le fichier de test",
    emptyCatalog: "Aucun invariant système déclaré.", emptyC4: "Aucun invariant lié à ce composant.",
  },
  ja: {
    sectionTitle: "システム不変条件", c4SectionTitle: "不変条件", propertyLabel: "特性", testsLabel: "検証",
    openSpecAria: "仕様書を開く", openTestAria: "テストファイルを開く",
    emptyCatalog: "システム不変条件は宣言されていません。", emptyC4: "このコンポーネントに関連付けられた不変条件はありません。",
  },
  ko: {
    sectionTitle: "시스템 불변식", c4SectionTitle: "불변식", propertyLabel: "속성", testsLabel: "검증",
    openSpecAria: "명세서 열기", openTestAria: "테스트 파일 열기",
    emptyCatalog: "선언된 시스템 불변식이 없습니다.", emptyC4: "이 컴포넌트에 연결된 불변식이 없습니다.",
  },
  "pt-BR": {
    sectionTitle: "Invariantes do sistema", c4SectionTitle: "Invariantes", propertyLabel: "Propriedade", testsLabel: "Verificações",
    openSpecAria: "Abrir especificação", openTestAria: "Abrir arquivo de teste",
    emptyCatalog: "Nenhuma invariante do sistema declarada.", emptyC4: "Nenhuma invariante vinculada a este componente.",
  },
  "zh-CN": {
    sectionTitle: "系统不变量", c4SectionTitle: "不变量", propertyLabel: "属性", testsLabel: "校验",
    openSpecAria: "打开规范文档", openTestAria: "打开测试文件",
    emptyCatalog: "尚未声明系统不变量。", emptyC4: "此组件未关联任何不变量。",
  },
};

export function useInvariantsCopy(): InvariantsCopy {
  const [locale] = useLocale();
  return INVARIANTS_LABELS[locale] ?? INVARIANTS_LABELS.en;
}

export interface InvariantTestLink {
  raw: string;
  filePath: string;
  symbol?: string;
}

export interface CatalogInvariantItem {
  id: string;
  title: string;
  capability: string;
  specName: string;
  specPath: string;
  line: number;
  properties: string[];
  tests: InvariantTestLink[];
  verifications: string[];
}

export type C4InvariantTarget =
  | (Pick<C4Node, "id"> & { capabilities?: readonly string[] | null; specs?: readonly string[] | null })
  | null
  | undefined;

const DIRECT_TEST_REF_RE = /^([A-Za-z0-9_./-]+\.[A-Za-z0-9_-]+)(?:#([^`\s]+))?(?::\d+)?$/;
const EMBEDDED_FILE_REF_RE = /((?:[A-Za-z0-9_.-]+\/)+[A-Za-z0-9_.-]+\.[A-Za-z0-9_-]+)(?:#([A-Za-z0-9_./-]+))?/g;
const INVARIANT_NUM_RE = /^INV-(\d+)$/i;

export function parseInvariantTestLink(raw: string): InvariantTestLink | null {
  const cleaned = raw.trim().replace(/^`+|`+$/g, "").trim();
  if (!cleaned) return null;
  const match = DIRECT_TEST_REF_RE.exec(cleaned);
  if (!match?.[1] || match[1].includes("..")) return null;
  return { raw: cleaned, filePath: match[1], symbol: match[2] || undefined };
}

function extractEmbeddedTestLinks(raw: string): InvariantTestLink[] {
  const out: InvariantTestLink[] = [];
  for (const match of raw.matchAll(EMBEDDED_FILE_REF_RE)) {
    const filePath = match[1];
    if (!filePath || filePath.includes("..")) continue;
    const symbol = match[2] || undefined;
    out.push({ raw: symbol ? `${filePath}#${symbol}` : filePath, filePath, symbol });
  }
  return out;
}

function normalizeInvariantTests(inv: SpecInvariant) {
  const tests: InvariantTestLink[] = [];
  const verifications: string[] = [];
  const seen = new Set<string>();
  const pushLink = (link: InvariantTestLink) => {
    const key = `${link.filePath}#${link.symbol ?? ""}`;
    if (seen.has(key)) return;
    seen.add(key);
    tests.push(link);
  };
  for (const rawTest of inv.tests ?? []) {
    const parsed = parseInvariantTestLink(rawTest);
    if (parsed) pushLink(parsed);
    else if (rawTest.trim()) verifications.push(rawTest.trim());
  }
  for (const rawVer of inv.verifications ?? []) {
    const embedded = extractEmbeddedTestLinks(rawVer);
    if (embedded.length > 0) for (const link of embedded) pushLink(link);
    else if (rawVer.trim()) verifications.push(rawVer.trim());
  }
  return { tests, verifications };
}

function compareInvariantIds(a: string, b: string): number {
  const ma = INVARIANT_NUM_RE.exec(a);
  const mb = INVARIANT_NUM_RE.exec(b);
  if (ma && mb) {
    const diff = Number.parseInt(ma[1], 10) - Number.parseInt(mb[1], 10);
    if (diff !== 0) return diff;
  }
  return a.localeCompare(b);
}

function matchesInvariantQuery(item: CatalogInvariantItem, q: string): boolean {
  const parts = [
    item.id, item.title, item.capability, item.specName, item.specPath,
    ...item.properties, ...item.verifications,
    ...item.tests.flatMap((t) => [t.raw, t.filePath, t.symbol ?? ""]),
  ];
  return parts.some((part) => part.toLowerCase().includes(q));
}

export function collectCatalogInvariants(
  specs?: readonly KnowledgeSpecDocument[] | null,
  query?: string,
): CatalogInvariantItem[] {
  if (!specs || specs.length === 0) return [];
  const items: CatalogInvariantItem[] = [];
  const seenIds = new Set<string>();
  for (const spec of specs) {
    for (const inv of spec.invariants ?? []) {
      const id = inv.id.trim();
      const key = id.toUpperCase();
      if (!id || seenIds.has(key)) continue;
      seenIds.add(key);
      const capability = normalizeSpecSlug(inv.spec || spec.name || spec.path);
      const specPath = spec.path || (capability ? `openspec/specs/${capability}/spec.md` : "");
      const { tests, verifications } = normalizeInvariantTests(inv);
      items.push({
        id,
        title: inv.title.trim(),
        capability,
        specName: spec.name || inv.spec || capability,
        specPath,
        line: inv.line,
        properties: (inv.properties ?? []).map((p) => p.trim()).filter(Boolean),
        tests,
        verifications,
      });
    }
  }
  items.sort((a, b) => compareInvariantIds(a.id, b.id));
  const trimmed = query?.trim().toLowerCase() ?? "";
  return trimmed ? items.filter((item) => matchesInvariantQuery(item, trimmed)) : items;
}

export function collectC4Invariants(
  c4: C4InvariantTarget,
  specs?: readonly KnowledgeSpecDocument[] | null,
  extraCapabilities?: readonly string[] | null,
): CatalogInvariantItem[] {
  if (!c4 || !specs || specs.length === 0) return [];
  const slugs = new Set<string>();
  for (const raw of [...(c4.capabilities ?? []), ...(c4.specs ?? []), ...(extraCapabilities ?? [])]) {
    const slug = normalizeSpecSlug(raw);
    if (slug) slugs.add(slug);
  }
  if (slugs.size === 0) return [];
  return collectCatalogInvariants(specs).filter(
    (item) =>
      slugs.has(item.capability) ||
      slugs.has(normalizeSpecSlug(item.specName)) ||
      slugs.has(normalizeSpecSlug(item.specPath)),
  );
}

export function useKnowledgeSpecs(
  explicitSpecs?: readonly KnowledgeSpecDocument[] | null,
  fetchWhenLive = false,
): readonly KnowledgeSpecDocument[] {
  const contextClient = React.useContext(QueryClientContext);
  const fallbackClientRef = React.useRef<QueryClient | null>(null);
  if (!contextClient && !fallbackClientRef.current) fallbackClientRef.current = new QueryClient();
  const activeClient = contextClient ?? fallbackClientRef.current!;
  const shouldFetch = Boolean(contextClient && fetchWhenLive && explicitSpecs === undefined);
  const query = useGetKnowledge(
    { query: { enabled: shouldFetch, retry: false, staleTime: 30_000 } },
    activeClient,
  );
  return React.useMemo(
    () => (explicitSpecs !== undefined ? (explicitSpecs ?? []) : (query.data?.specs ?? [])),
    [explicitSpecs, query.data?.specs],
  );
}

function useInvariantOpenTest(opts: {
  onOpenFile?: (filePath: string) => void;
  onOpenDoc?: (docQuery: string) => void;
  isOverlay?: boolean;
  onCloseOverlay?: () => void;
}): (filePath: string) => void {
  const { onOpenFile, onOpenDoc, isOverlay, onCloseOverlay } = opts;
  const deskNav = useDeskNav();
  return React.useCallback(
    (filePath: string) => {
      if (onOpenFile) {
        onOpenFile(filePath);
        return;
      }
      if (deskNav?.openFile) {
        deskNav.openFile({ kind: "repository", path: filePath });
        if (isOverlay) onCloseOverlay?.();
        return;
      }
      onOpenDoc?.(filePath);
    },
    [deskNav, isOverlay, onCloseOverlay, onOpenDoc, onOpenFile],
  );
}

function InvariantTestPill({
  link, openTestAria, compact, onOpenTest,
}: {
  link: InvariantTestLink; openTestAria: string; compact?: boolean; onOpenTest: (filePath: string) => void;
}) {
  const shortLabel = link.symbol ? `${link.filePath}#${link.symbol}` : link.filePath;
  return (
    <button
      type="button" data-invariant-test={link.filePath} title={link.raw} aria-label={`${openTestAria}: ${link.raw}`}
      onClick={() => onOpenTest(link.filePath)}
      className={cn(
        "inline-flex max-w-full items-center gap-1 rounded-md border border-success-border/75 bg-success-bg/45 px-1.5 py-0.5 font-mono text-success-fg transition-colors hover:border-success-border hover:bg-success-bg cursor-pointer",
        compact ? "text-[10px]" : "text-[10.5px]",
      )}
    >
      <FileCode2 className="size-3 shrink-0 opacity-85" />
      <span className="truncate">{shortLabel}</span>
    </button>
  );
}

function InvariantCard({
  item, copy, compact = false, onOpenDoc, onOpenTest,
}: {
  item: CatalogInvariantItem; copy: InvariantsCopy; compact?: boolean;
  onOpenDoc?: (docQuery: string) => void; onOpenTest: (filePath: string) => void;
}) {
  const specBadgeClass = compact
    ? "border-c4-border/75 bg-c4-bg/45 text-c4-fg hover:border-c4-border hover:bg-c4-bg"
    : "border-border-subtle bg-surface-subtle text-muted-foreground hover:border-border-strong hover:text-foreground";
  return (
    <article
      data-invariant-card={item.id}
      className={cn(
        compact
          ? "space-y-1.5 px-3.5 py-2.5 transition-colors hover:bg-surface-subtle/35"
          : "flex flex-col gap-2 rounded-xl border border-border bg-surface px-3.5 py-3 coss-panel",
      )}
    >
      <div className="flex flex-wrap items-center gap-1.5 min-w-0">
        <span className="inline-flex shrink-0 items-center rounded-md border border-info-border bg-info-bg px-1.5 py-0.5 font-mono text-[10.5px] font-semibold leading-none text-info-fg">
          {item.id}
        </span>
        {item.capability && (
          <button
            type="button" data-invariant-spec={item.capability} aria-label={`${copy.openSpecAria}: ${item.capability}`}
            onClick={() => onOpenDoc?.(item.specPath || item.capability)}
            className={cn("inline-flex min-w-0 items-center gap-1 rounded-md border px-1.5 py-0.5 font-mono text-[10.5px] leading-none transition-colors cursor-pointer", specBadgeClass)}
          >
            <Layers className="size-2.5 shrink-0 opacity-80" />
            <span className="truncate">{item.capability}</span>
            <ArrowUpRight className="size-2.5 shrink-0 opacity-70" />
          </button>
        )}
      </div>
      <div className={cn("font-semibold leading-snug text-foreground", compact ? "text-[12px]" : "text-[13px]")}>
        {item.title}
      </div>
      {item.properties.length > 0 && (
        <ul className="space-y-1">
          {item.properties.map((prop, idx) => (
            <li key={`${item.id}-prop-${idx}`} className={cn("leading-relaxed text-foreground-secondary", compact ? "text-[11.5px]" : "text-[12px]")}>
              <span className="mr-1 font-medium text-muted-foreground">{copy.propertyLabel}:</span>
              <span>{prop}</span>
            </li>
          ))}
        </ul>
      )}
      {(item.tests.length > 0 || item.verifications.length > 0) && (
        <div className="flex flex-wrap items-center gap-1.5 pt-0.5">
          {item.tests.map((link) => (
            <InvariantTestPill
              key={`${item.id}-${link.filePath}-${link.symbol ?? ""}`}
              link={link} openTestAria={copy.openTestAria} compact={compact} onOpenTest={onOpenTest}
            />
          ))}
          {item.verifications.map((ver, idx) => (
            <span key={`${item.id}-ver-${idx}`} title={ver} className="inline-flex max-w-full truncate rounded-md border border-border-subtle bg-surface-subtle/70 px-1.5 py-0.5 font-mono text-[10px] text-muted-foreground">
              {ver}
            </span>
          ))}
        </div>
      )}
    </article>
  );
}

export interface KnowledgeInvariantsSectionProps {
  specs?: readonly KnowledgeSpecDocument[] | null;
  invariants?: readonly CatalogInvariantItem[];
  filter?: string;
  isOverlay?: boolean;
  showEmptyState?: boolean;
  onOpenDoc?: (docQuery: string) => void;
  onOpenFile?: (filePath: string) => void;
  onCloseOverlay?: () => void;
}

export function KnowledgeInvariantsSection({
  specs, invariants, filter, isOverlay = false, showEmptyState = false, onOpenDoc, onOpenFile, onCloseOverlay,
}: KnowledgeInvariantsSectionProps) {
  const copy = useInvariantsCopy();
  const items = React.useMemo(
    () => invariants ?? collectCatalogInvariants(specs, filter),
    [invariants, specs, filter],
  );
  const handleOpenTest = useInvariantOpenTest({ onOpenFile, onOpenDoc, isOverlay, onCloseOverlay });
  if (items.length === 0 && !showEmptyState) return null;

  return (
    <section
      data-knowledge-invariants="true"
      data-knowledge-invariants-empty={items.length === 0 ? "true" : undefined}
      className="space-y-2"
    >
      <div className="flex items-center justify-between px-0.5 text-[10.5px] font-semibold uppercase tracking-wider text-muted-foreground">
        <span className="inline-flex items-center gap-1.5">
          <ShieldCheck className="size-3 text-info-fg" />
          {copy.sectionTitle}
        </span>
        <span className="font-mono tabular-nums">{items.length}</span>
      </div>
      {items.length === 0 ? (
        <div className="rounded-xl border border-border-subtle bg-surface-subtle/40 px-3.5 py-3 text-[12px] text-muted-foreground">
          {copy.emptyCatalog}
        </div>
      ) : (
        <div className={cn(isOverlay ? "grid grid-cols-1 gap-2 md:grid-cols-2" : "space-y-1.5")}>
          {items.map((item) => (
            <InvariantCard key={item.id} item={item} copy={copy} onOpenDoc={onOpenDoc} onOpenTest={handleOpenTest} />
          ))}
        </div>
      )}
    </section>
  );
}

export interface C4InvariantsSectionProps {
  c4?: C4InvariantTarget;
  specs?: readonly KnowledgeSpecDocument[] | null;
  invariants?: readonly CatalogInvariantItem[];
  extraCapabilities?: readonly string[] | null;
  showEmptyState?: boolean;
  onOpenDoc?: (docQuery: string) => void;
  onOpenFile?: (filePath: string) => void;
}

export function C4InvariantsSection({
  c4, specs, invariants, extraCapabilities, showEmptyState = false, onOpenDoc, onOpenFile,
}: C4InvariantsSectionProps) {
  const copy = useInvariantsCopy();
  const items = React.useMemo(
    () => invariants ?? collectC4Invariants(c4, specs, extraCapabilities),
    [invariants, c4, specs, extraCapabilities],
  );
  const handleOpenTest = useInvariantOpenTest({ onOpenFile, onOpenDoc });
  if (items.length === 0 && !showEmptyState) return null;

  return (
    <DisclosureSection
      data-c4-invariants="true"
      data-c4-invariants-empty={items.length === 0 ? "true" : undefined}
      defaultOpen
      icon={<ShieldCheck className="size-3.5 text-c4-fg" />}
      title={copy.c4SectionTitle}
      count={items.length}
    >
      {items.length === 0 ? (
        <div className="px-3.5 py-3 text-[12px] text-muted-foreground">{copy.emptyC4}</div>
      ) : (
        items.map((item) => (
          <InvariantCard key={item.id} item={item} copy={copy} compact onOpenDoc={onOpenDoc} onOpenTest={handleOpenTest} />
        ))
      )}
    </DisclosureSection>
  );
}
