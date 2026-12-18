import type { C4Node, MockDiffFile } from "@/data/mock-desk-types";
import type { StreamEntity } from "@/lib/stream-items";

export interface StreamCollision {
  id: string;
  aCode: string;
  bCode: string;
  sharedPaths: string[];
  kind: "oob_overlap" | "active_run" | "planned_overlap";
}

export interface CalibrationAxis {
  id: "scope" | "evidence" | "test_guard" | "reflexion" | "trust" | "risk";
  label: string;
  intent: string;
  reality: string;
  status: "aligned" | "drift" | "pending" | "neutral";
  target?: "diff" | "spec" | "c4";
}

export interface EntityCalibration {
  status: "calibrated" | "drift" | "pending";
  axes: CalibrationAxis[];
  driftCount: number;
  pendingCount: number;
  vernierOffset: number;
  activeCollisions: StreamCollision[];
  plannedOverlaps: StreamCollision[];
}

export interface EntityBlastRadius {
  c4Nodes: C4Node[];
  boundaries: string[];
}

export interface AnnotatedDiffFile {
  file: MockDiffFile;
  bucket: 0 | 1 | 2 | 3 | 4;
  bucketLabel: string;
  isOutsidePlan: boolean;
  isGenerated: boolean;
  c4Node?: C4Node;
}

export interface CausalWaveEdge {
  id: string;
  fromCode: string;
  toCode: string;
  kind: "unblocks" | "active_collision" | "planned_overlap";
  label: string;
  sharedPaths: string[];
}

export interface CausalWaveNode {
  code: string;
  entity: StreamEntity;
  lane: "drivers" | "blocked" | "independent";
  x: number;
  y: number;
  w: number;
  h: number;
  c4Ids: string[];
  outCount: number;
  inCount: number;
}

export interface CausalWaveLayout {
  nodes: CausalWaveNode[];
  edges: CausalWaveEdge[];
  width: number;
  height: number;
  laneX: { drivers: number; blocked: number; independent: number };
}

export interface ShiftEvent {
  id: string;
  at: string;
  kind: "merge" | "decision" | "oob";
  code: string;
  title: string;
  detail: string;
  tone: "good" | "danger" | "focus";
}

export type EntityGate =
  | "proposal"
  | "plan"
  | "part_review"
  | "merge_airlock"
  | "active_work"
  | "closed";

export interface PreFlightBlocker {
  peerCode: string;
  peerTitle: string;
  peerGate: EntityGate;
  sharedPaths: string[];
  reason: string;
}

export interface GreenBatchSummary {
  /** Mutually non-overlapping, calibrated (Δ = 0) pending tasks safe for fast-track review/merge */
  compatible: StreamEntity[];
  /** Pending tasks held back due to active collisions, L3 critical, or uncalibrated drift */
  heldBack: Array<{ entity: StreamEntity; reason: string }>;
  /** Highest-leverage pending task to open next */
  nextInQueue: StreamEntity | null;
}
