import type { PlanCheck } from "@/api/generated/model";
import type { C4Node, KnowledgeDoc, MockDiffFile } from "@/data/mock-desk-types";
import type { StreamEntity } from "@/lib/stream-items";
import type { AnnotatedDiffFile, EntityBlastRadius } from "./types";

const GENERATED_RE = /(dbgen\/|\/generated\/|openapi\.json$|package-lock\.json$|bun\.lock$|internal\/desk\/ui\/)/i;
const CRITICAL_RE = /(security|hook|sql\/|migrations|writecheck|taint|principal|eval|merge|architecture\.yaml)/i;
const TEST_RE = /(_test\.go$|\.test\.tsx?$|\.spec\.tsx?$|^e2e\/)/i;

export function extractC4Nodes(docs: KnowledgeDoc[]): C4Node[] {
  const out: C4Node[] = [];
  const seen = new Set<string>();
  for (const d of docs) {
    for (const n of d.c4Nodes ?? []) {
      if (!seen.has(n.id)) {
        seen.add(n.id);
        out.push(n);
      }
    }
  }
  return out;
}

export function pathsOverlap(p1: string, p2: string): boolean {
  const a = p1.replace(/^\.\//, "").trim();
  const b = p2.replace(/^\.\//, "").trim();
  if (!a || !b) return false;
  if (a === b) return true;
  if (a.endsWith("/") && b.startsWith(a)) return true;
  if (b.endsWith("/") && a.startsWith(b)) return true;
  return false;
}

export function collectEntityPaths(e: StreamEntity): string[] {
  const set = new Set<string>();
  for (const p of e.paths) set.add(p);
  for (const part of e.parts) {
    for (const p of part.paths ?? []) set.add(p);
  }
  for (const f of e.oobCommit?.files ?? []) set.add(f);
  return [...set];
}

export function matchC4ForPath(filePath: string, c4Nodes: C4Node[]): C4Node | undefined {
  const clean = filePath.replace(/^\.\//, "");
  for (const node of c4Nodes) {
    for (const prefix of node.codePaths ?? []) {
      const p = prefix.replace(/\/$/, "");
      if (clean === p || clean.startsWith(`${p}/`) || p.startsWith(`${clean.replace(/\/$/, "")}/`)) {
        return node;
      }
    }
  }
  return undefined;
}

export function computeEntityBlastRadius(entity: StreamEntity, docs: KnowledgeDoc[]): EntityBlastRadius {
  const c4Nodes = extractC4Nodes(docs);
  const paths = collectEntityPaths(entity);
  const matched = new Map<string, C4Node>();
  const boundaries = new Set<string>();

  for (const p of paths) {
    const node = matchC4ForPath(p, c4Nodes);
    if (node) matched.set(node.id, node);
    if (/(\.sql$|migrations|dbgen\/|tables\.sql)/i.test(p)) boundaries.add("SQL");
    if (/(internal\/security|internal\/hook|principal\.go|taint\.go)/i.test(p)) boundaries.add("Security");
    if (/^(openspec\/|docs\/adr\/)/i.test(p)) boundaries.add("Spec/ADR");
    if (/(openapi\.json|\/api\/generated|internal\/desk\/ui\/)/i.test(p)) boundaries.add("OpenAPI/UI");
  }

  for (const c4Id of entity.oobCommit?.affectedC4 ?? []) {
    const node = c4Nodes.find((n) => n.id === c4Id);
    if (node) matched.set(node.id, node);
  }

  return { c4Nodes: [...matched.values()], boundaries: [...boundaries] };
}

export function classifyAndSortDiffFiles(
  files: MockDiffFile[],
  planCheck: PlanCheck | null | undefined,
  docs: KnowledgeDoc[],
): AnnotatedDiffFile[] {
  const outsideSet = new Set(planCheck?.outside ?? []);
  const c4Nodes = extractC4Nodes(docs);

  const annotated: AnnotatedDiffFile[] = files.map((file) => {
    const isOutsidePlan = outsideSet.has(file.filePath);
    const isGenerated = GENERATED_RE.test(file.filePath);
    const isTest = TEST_RE.test(file.filePath);
    const isCritical = CRITICAL_RE.test(file.filePath);
    const c4Node = matchC4ForPath(file.filePath, c4Nodes);

    let bucket: AnnotatedDiffFile["bucket"] = 2;
    let bucketLabel = "Код";
    if (isOutsidePlan) {
      bucket = 0;
      bucketLabel = "≠ Вне плана";
    } else if (isGenerated) {
      bucket = 4;
      bucketLabel = "Сгенерировано";
    } else if (isCritical && !isTest) {
      bucket = 1;
      bucketLabel = "Критичный контур";
    } else if (isTest) {
      bucket = 3;
      bucketLabel = "Тесты";
    }

    return { file, bucket, bucketLabel, isOutsidePlan, isGenerated, c4Node };
  });

  annotated.sort((a, b) => {
    if (a.bucket !== b.bucket) return a.bucket - b.bucket;
    return b.file.additions + b.file.deletions - (a.file.additions + a.file.deletions);
  });
  return annotated;
}

export function isOpenEntity(e: StreamEntity): boolean {
  return (
    !e.closedStatus &&
    e.kind !== "group" &&
    e.state !== "evidence_complete" &&
    e.state !== "done" &&
    e.state !== "approved"
  );
}

export function entityPriorityScore(e: StreamEntity): number {
  let s = 0;
  if (e.isPending) s += 100;
  if (e.level === "L4") s += 40;
  if (e.level === "L1") s += 35;
  if (e.level === "L3") s += 30;
  if (e.level === "L2") s += 25;
  if (e.oobCommit) s += 50;
  if (e.runs.length > 0) s += 20;
  return s;
}

export function pluralRu(n: number, one: string, few: string, many: string): string {
  const abs = Math.abs(n) % 100;
  const last = abs % 10;
  if (abs >= 11 && abs <= 14) return `${n} ${many}`;
  if (last === 1) return `${n} ${one}`;
  if (last >= 2 && last <= 4) return `${n} ${few}`;
  return `${n} ${many}`;
}
