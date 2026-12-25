import type { PlanPreflightWarning } from "@/api/generated/model";
import type { Checklist, ClaimView, Integration, OptimizationMetricsResponse, ReflexionReport } from "@/api/generated/model";
import type { DeskOobCommit, DeskSessionMode, MockInboxItem, RiskLevel } from "@/data/mock-desk-types";
import type { DecisionLevel } from "@/lib/color-coding";
import type { DeskThreadLetter } from "@/lib/thread-tree";

export type DataMode = "live" | "demo";

export interface DeskOptimizationMetricsResponse extends OptimizationMetricsResponse {
  wave_economics?: WaveEconomicsReport | null;
}

interface WaveEconomicsMetrics {
  agent_compute_time: number;
  active_wall_time: number;
  accepted_agent_time: number;
  useful_parallelism_gain: number | null;
  rework_time: number;
  waste_ratio: number | null;
  pending_agent_time: number;
  unknown_outcome_agent_time: number;
  verification_time: {
    recorded_seconds: number | null;
    elapsed_seconds: number | null;
    passed: number;
    failed: number;
  };
  pipeline_waiting_time: {
    union_seconds: number | null;
    by_reason: Readonly<Record<string, number>>;
  };
  human_touchpoints: Readonly<Record<string, Readonly<Record<string, number>>>>;
  autonomy_leverage: readonly {
    gate_kind: string;
    risk_class: string;
    policy: string;
    automated: number;
    eligible_resolved: number;
    mandatory_human: number;
    unresolved: number;
    unknown_eligibility: number;
    share: number | null;
  }[];
  coverage: {
    state: string;
    attempts: number;
    attempts_with_runner_bounds: number;
    attempts_without_wave: number;
    attempts_with_outcome: number;
    checks_without_artifact: number;
    checks_without_bounds: number;
    gates_without_policy: number;
    source_gaps: readonly string[];
  };
}

export interface WaveEconomicsReport extends WaveEconomicsMetrics {
  cutoff: string;
  by_wave?: readonly (WaveEconomicsMetrics & { project: string; wave_id: string })[];
}

export interface DeskScenarioEvidence {
  report?: string;
  tree_sha?: string;
  capability?: string;
  requirement?: string;
  scenario: string;
  required: boolean;
  test?: string;
  status: "passed" | "failed" | "skipped" | "missing";
  sha?: string;
}

export interface DeskOpenSpecFile {
  path: string;
  body: string;
}

export interface DeskOptionImpact {
  option: string;
  count: number;
  tasks: { task: string; title: string; reason?: string }[];
}

export interface DeskCriticalDetail {
  part: string;
  plan?: number;
  page_sha256?: string;
  before: string;
  change: string;
  verdict: string | null;
}

export interface DeskItemRef {
  taskId?: string;
  letterId?: number;
  requestId?: number;
  partKey?: string;
  options?: string[];
  optionImpacts?: DeskOptionImpact[];
  answer?: string | null;
  critical?: DeskCriticalDetail | null;
  merge?: Integration;
  openspec?: { change: string; files: DeskOpenSpecFile[] } | null;
  evidence?: DeskScenarioEvidence[];
  markdownBody?: string;
}

export interface DeskTaskPartInput {
  task: string;
  part: string;
}

export interface DeskDiffComment {
  id: number;
  filePath: string;
  lineNumber: number;
  lineKey?: string;
  commitSha?: string;
  body: string;
  author: string;
  createdAt?: string;
}

export interface RawDiffComment {
  id: number;
  file_path: string;
  line_number: number;
  line_key?: string | null;
  commit_sha?: string | null;
  body: string;
  author?: string | null;
  actor_id?: string | null;
  actor_name?: string | null;
  created_at?: string | null;
}

export interface DeskTaskPart {
  key: string;
  text: string;
  body?: string | null;
  state: string;
  paths: string[];
  requiredChecks: string[];
  requestId?: number | null;
  testGuardPassed?: boolean | null;
  inputs?: DeskTaskPartInput[];
  diffComments?: DeskDiffComment[];
}

export interface DeskTaskRun {
  id: number;
  part: string;
  branch: string;
  base: string;
  root: string;
  session_mode?: DeskSessionMode | string | null;
  wave_id?: string | null;
  parent_run_id?: number | null;
}

export interface DeskInputCheck {
  id: number;
  part: string;
  status: string;
  evidence?: string | null;
}

export interface DeskResultRisk {
  tier?: string;
  label?: string;
  sourceLines?: number;
  generatedLines?: number;
  unknownLines?: number;
  reason?: string;
}

export interface DeskCheckOutcome {
  source: string;
  check_key: string;
  passed: boolean;
  exit_code: number;
  duration_ms: number;
}

export interface DeskTaskItem {
  mergeCheckWarnings?: PlanPreflightWarning[];
  id: string;
  code: string;
  number: number;
  title: string;
  kind: string;
  parent: string | null;
  supersededBy?: string | null;
  lastActivityAt?: string;
  state: string;
  closedStatus?: string | null;
  closedReason?: string | null;
  verdict?: string | null;
  branch: string;
  risk: RiskLevel;
  resultRisk?: DeskResultRisk;
  oobCommit?: DeskOobCommit;
  sessionMode?: DeskSessionMode;
  unblocks?: string[];
  parts: DeskTaskPart[];
  runs: DeskTaskRun[];
  inputChecks: DeskInputCheck[];
  openspecChange?: string | null;
  openspecFiles?: DeskOpenSpecFile[];
  letters: DeskThreadLetter[];
  history: {
    id: number;
    key: string | null;
    decision: string;
    at: string;
    rawAt?: string;
    reason: string;
    ref?: string;
    repo?: string;
    baseSha?: string;
    commitSha?: string;
    gitSnapshot?: DeskGitSnapshot;
    hasProof?: boolean;
    checkOutcomes?: DeskCheckOutcome[];
    guardPassed?: boolean;
    evidence?: DeskScenarioEvidence[];
    resultRisk?: DeskResultRisk;
    diffComments?: DeskDiffComment[];
    actorId?: string;
    actorName?: string;
  }[];
}

export interface DeskGraphInputs {
  reflexion: ReflexionReport | null;
  checklists: Record<string, Checklist>;
  claims: ClaimView[];
}

export interface DeskInboxItem extends MockInboxItem {
  level: DecisionLevel;
  threadLetters?: DeskThreadLetter[];
  liveRef?: DeskItemRef;
}

export interface DeskReviewItem {
  id: string;
  code: string;
  taskId?: string;
  requestId?: number;
  title: string;
  branch: string;
  sha?: string;
  rev: number;
  level: DecisionLevel;
  risk: RiskLevel;
  resultRisk?: DeskResultRisk;
  state: string;
  paths: string[];
  body: string;
  openspec?: { change: string; files: DeskOpenSpecFile[] } | null;
  evidence: DeskScenarioEvidence[];
  isLive: boolean;
}

export interface RawResultRisk {
  tier?: string | null;
  route?: string | null;
  source?: string | null;
  label?: string | null;
  changed_lines?: number | null;
  file_count?: number | null;
  measured_files?: number | null;
  added?: number | null;
  removed?: number | null;
  source_lines?: number | null;
  generated_lines?: number | null;
  unknown_lines?: number | null;
  built_paths?: string[] | null;
  unmeasured_paths?: string[] | null;
  reasons?: string[] | null;
  reason?: string | null;
}

export interface RawProvenance {
  channel?: string | null;
  sender_kind?: string | null;
  integrity?: string | null;
  confidentiality?: string | null;
  audit_findings?:
    | (
        | string
        | {
            rule_id?: string | null;
            description?: string | null;
            message?: string | null;
            start_line?: number | null;
          }
      )[]
    | null;
  suggested_task_id?: string | null;
  received_at?: string | null;
  status?: string | null;
  ingress_principal_id?: string | null;
  author_principal_id?: string | null;
}

export interface RawReview {
  id: number;
  plan: number;
  key: string | null;
  body: string;
  ref: string;
  at: string;
  decision: string;
  reason: string;
  spec?: string | null;
  openspec?: { change: string; files: { path: string; body: string }[] } | null;
  evidence?: DeskScenarioEvidence[] | null;
  commits?: Record<string, string> | null;
  proof?: unknown;
  checkout?: { branch: string; base: string; run: number } | null;
  result_risk?: RawResultRisk | null;
  git_snapshot?: RawGitSnapshot | null;
  diff_comments?: RawDiffComment[] | null;
  actor_id?: string | null;
  actor_name?: string | null;
}

export interface RawPart {
  key: string;
  text: string;
  state?: string | null;
  request?: number | null;
  commits?: Record<string, string> | null;
  paths?: string[] | null;
  required_checks?: string[] | null;
  body?: string | null;
  test_guard?: { passed?: boolean; request?: number; code_sha?: string } | null;
  check_outcomes?: (DeskCheckOutcome & { run: number; code_sha: string })[] | null;
  inputs?: { task?: string; part?: string }[] | null;
  git_snapshot?: RawGitSnapshot | null;
  diff_comments?: RawDiffComment[] | null;
}

export interface RawGitSnapshot {
  repo?: string | null;
  base_sha?: string | null;
  base_tree_sha?: string | null;
  head_sha?: string | null;
  tree_sha?: string | null;
  file_blobs?: Record<string, string> | null;
}

export interface DeskGitSnapshot {
  repo: string;
  baseSha?: string;
  baseTreeSha?: string;
  headSha: string;
  treeSha: string;
  fileBlobs: Record<string, string>;
}

export interface RawIntentDriftAdvisory {
  code: string;
  task_id: string;
  part: string;
  plan_rev: number;
  score: number;
  affected_tasks: number;
  sample_tasks: number;
  message: string;
  suggestion?: string;
}

export interface RawTask {
  intent_drift_advisories?: RawIntentDriftAdvisory[] | null;
  merge_check_warnings?: PlanPreflightWarning[];
  id: string;
  number: number;
  title: string;
  kind: string;
  parent?: string | null;
  superseded_by?: string | null;
  closed_at?: string | null;
  state: string;
  closed_status?: string | null;
  closed_reason?: string | null;
  verdict?: string | null;
  plan?: number | null;
  request?: number | null;
  branch?: string;
  repo?: string;
  parts?: RawPart[] | null;
  runs?: DeskTaskRun[] | null;
  input_checks?: DeskInputCheck[] | null;
  history?: RawReview[] | null;
}

export interface RawLetter {
  id: number;
  parent?: number | null;
  title: string;
  body: string;
  sender: string;
  status: string;
  task: string | null;
  private?: boolean;
  imported?: boolean;
  obsolete?: boolean;
  provenance?: RawProvenance | null;
  created_at: string;
  thread?: string;
  options?: string[] | null;
  answer?: string | null;
  criterion?: {
    part: string;
    version: number;
    status: "current" | "changed";
  } | null;
  critical?: {
    part: string;
    plan?: number;
    page_sha256?: string;
    verdict: string | null;
    before: string;
    change: string;
  } | null;
}

export interface RawOobOverlap {
  task_key?: string | null;
  task_id?: string | null;
  overlapping_paths?: string[] | null;
}

export interface RawOobCommit {
  id: number;
  repo?: string | null;
  branch?: string | null;
  commit_sha?: string | null;
  parent_sha?: string | null;
  author?: string | null;
  committed_at?: string | null;
  subject?: string | null;
  files?: string[] | null;
  affected_c4?: string[] | null;
  affected_specs?: string[] | null;
  affected_adrs?: string[] | null;
  active_task_overlaps?: RawOobOverlap[] | null;
  reflexion_ok?: boolean | null;
  letter_id?: number | null;
  status?: string | null;
  linked_task_id?: string | null;
  detected_at?: string | null;
}

export interface RawTopLevelRun {
  id?: number;
  task?: string | null;
  task_id?: string | null;
  part?: string | null;
  branch?: string | null;
  session_mode?: string | null;
  wave_id?: string | null;
  parent_run_id?: number | null;
}

export interface RawDeskData {
  rev?: number;
  tasks?: RawTask[];
  letters?: RawLetter[];
  runs?: RawTopLevelRun[];
  oob_commits?: RawOobCommit[];
}
