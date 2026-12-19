import type { UniversalSearchBridge } from "./types";

const BRIDGE_BY_ACTIONS = new WeakMap<
  readonly object[],
  UniversalSearchBridge
>();

export function registerUniversalSearchBridge<T extends readonly object[]>(
  actions: T,
  bridge: UniversalSearchBridge,
): T {
  BRIDGE_BY_ACTIONS.set(actions, bridge);
  return actions;
}

export function getUniversalSearchBridge(
  actions: readonly object[],
): UniversalSearchBridge | undefined {
  return BRIDGE_BY_ACTIONS.get(actions);
}
