import type { GraphEdge, GraphNode, RealityGraphInputs } from "./types";

export type GraphBuildInputs = Required<RealityGraphInputs>;

export interface GraphWriter {
  nodesById: Map<string, GraphNode>;
  edgesById: Map<string, GraphEdge>;
  addNode: (node: GraphNode) => void;
  addEdge: (edge: Omit<GraphEdge, "id">) => void;
}
