import type { DeskSheet } from "@/features/desk/sliding-desk";
import { type FlowTone } from "@/features/desk/flow-geometry";

export function sheetKindToTone(kind: DeskSheet["kind"]): FlowTone {
  if (kind === "c4") return "c4";
  if (kind === "diff") return "l1";
  if (kind === "spec" || kind === "doc") return "l2";
  if (kind === "today") return "l4";
  return "neutral";
}

export function sheetClusterCode(sheet: DeskSheet): string | null {
  if (sheet.kind === "entity" || sheet.kind === "diff" || sheet.kind === "spec") {
    return sheet.code;
  }
  return null;
}
