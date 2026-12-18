import type { DiffLine } from "@/components/ui/code-diff";

export type TriageKind = "decision" | "review" | "merge" | "question";
export type RiskLevel = "low" | "medium" | "high";
export type DeskSessionMode = "standard" | "pair" | "wave_worker" | "quarantine_spoke";

export interface DeskOobOverlap {
  taskKey: string;
  taskId?: string;
  overlappingPaths: string[];
}

export interface DeskOobCommit {
  id: number;
  repo: string;
  branch: string;
  commitSha: string;
  parentSha?: string;
  author: string;
  committedAt: string;
  subject: string;
  files: string[];
  affectedC4: string[];
  affectedSpecs: string[];
  affectedAdrs: string[];
  activeTaskOverlaps: DeskOobOverlap[];
  reflexionOk?: boolean | null;
  letterId?: number;
  status: string;
  linkedTaskId?: string;
  detectedAt: string;
}

export interface ThreadMessage {
  id: string;
  author: string;
  role: "agent" | "human" | "system" | "external_ai";
  channelLabel?: string;
  fluffNote?: string;
  discrepancy?: {
    summary: string;
    codeRef?: string;
    targetKind: "diff" | "doc" | "entity" | "spec";
    targetId: string;
    targetLabel: string;
  };
  time: string;
  text: string;
  tag?: string;
  obsolete?: boolean;
}

export interface TypedEvidenceCard {
  relation: "contradicts" | "supports" | "requires";
  badge: string;
  title: string;
  subtitle: string;
  targetKind: "diff" | "doc" | "entity" | "spec";
  targetId: string;
}

export interface MockInboxItem {
  id: string;
  task: string;
  part?: string;
  title: string;
  kind: TriageKind;
  level: "L1" | "L2" | "L3" | "L4";
  risk: RiskLevel;
  riskReason: string;
  origin?: "internal" | "external_human" | "external_ai";
  channelLabel?: string;
  senderKind?: string;
  suggestedTaskId?: string;
  auditFindings?: string[];
  quarantined?: boolean;
  supersededBy?: string | null;
  obsolete?: boolean;
  resultRisk?: {
    tier?: string;
    label?: string;
    sourceLines?: number;
    generatedLines?: number;
    unknownLines?: number;
    reason?: string;
  };
  systemArea?: string;
  authorityTag?: string;
  discrepancy?: {
    summary: string;
    codeRef?: string;
    targetKind: "diff" | "doc" | "entity" | "spec";
    targetId: string;
    targetLabel: string;
  };
  typedEvidenceCards?: TypedEvidenceCard[];
  oobCommit?: DeskOobCommit;
  sessionMode?: DeskSessionMode;
  branch?: string;
  commitSha?: string;
  unread: boolean;
  status: "pending" | "approved" | "returned" | "dismissed";
  author: string;
  time: string;
  summary: string;
  body: string[];
  messages: ThreadMessage[];
  unblocks: string[];
  paths: string[];
  timeline: { label: string; time: string; state: "done" | "current" | "next" }[];
}

export interface ScenarioCheck {
  id: string;
  req: string;
  scenario: string;
  test: string;
  status: "passed" | "running" | "failed";
  duration: string;
}

export interface MockDiffFile {
  filePath: string;
  additions: number;
  deletions: number;
  tag: string;
  lines: DiffLine[];
}

export interface C4Node {
  id: string;
  label: string;
  tech: string;
  layer: "client" | "core" | "storage";
  container?: string;
  codePaths?: string[];
  capabilities?: string[];
  traces?: { file: string; symbol: string; test: string }[];
}

export interface KnowledgeDoc {
  id: string;
  category: "spec" | "adr" | "c4";
  code: string;
  title: string;
  status: string;
  updated: string;
  summary: string;
  affectsC4?: string[];
  capabilities?: string[];
  filePath?: string;
  requirements?: { id: string; title: string; scenarios: string[] }[];
  sections?: { heading: string; body: string }[];
  c4Nodes?: C4Node[];
  relations?: { from: string; to: string; label: string }[];
}
