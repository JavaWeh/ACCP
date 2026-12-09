export type DagTask = {
  id: string;
  title: string;
  status: string;
};

export type DagEdge = {
  id: string;
  predecessor_task_id: string;
  successor_task_id: string;
  condition: { kind: string; artifact_kind?: string };
  resolved_artifact_id?: string;
};

export type DagNode = DagTask & {
  layer: number;
  incoming: DagEdge[];
  outgoing: DagEdge[];
};

export type DagLayout = {
  layers: DagNode[][];
  edges: DagEdge[];
};

/**
 * Pure Kahn topological layering for a project's task dependency DAG (F14).
 * Tasks referenced by an edge but missing from the loaded task slice get a
 * placeholder node so the graph never drops an edge silently.
 */
export function buildDagLayers(tasks: DagTask[], edges: DagEdge[]): DagLayout {
  const byID = new Map<string, DagTask>();
  for (const t of tasks) byID.set(t.id, t);
  const participantIDs = new Set<string>();
  for (const e of edges) {
    participantIDs.add(e.predecessor_task_id);
    participantIDs.add(e.successor_task_id);
    if (!byID.has(e.predecessor_task_id)) {
      byID.set(e.predecessor_task_id, {
        id: e.predecessor_task_id,
        title: e.predecessor_task_id,
        status: "UNKNOWN",
      });
    }
    if (!byID.has(e.successor_task_id)) {
      byID.set(e.successor_task_id, {
        id: e.successor_task_id,
        title: e.successor_task_id,
        status: "UNKNOWN",
      });
    }
  }
  const incoming = new Map<string, DagEdge[]>();
  const outgoing = new Map<string, DagEdge[]>();
  const indegree = new Map<string, number>();
  for (const id of participantIDs) {
    incoming.set(id, []);
    outgoing.set(id, []);
    indegree.set(id, 0);
  }
  for (const e of edges) {
    incoming.get(e.successor_task_id)!.push(e);
    outgoing.get(e.predecessor_task_id)!.push(e);
    indegree.set(
      e.successor_task_id,
      (indegree.get(e.successor_task_id) ?? 0) + 1,
    );
  }

  const layerOf = new Map<string, number>();
  const queue: string[] = [...participantIDs]
    .filter((id) => (indegree.get(id) ?? 0) === 0)
    .sort();
  for (const id of queue) layerOf.set(id, 0);

  let idx = 0;
  while (idx < queue.length) {
    const u = queue[idx++];
    const uLayer = layerOf.get(u) ?? 0;
    for (const edge of outgoing.get(u) ?? []) {
      const v = edge.successor_task_id;
      const nextLayer = Math.max(layerOf.get(v) ?? 0, uLayer + 1);
      layerOf.set(v, nextLayer);
      const rem = (indegree.get(v) ?? 1) - 1;
      indegree.set(v, rem);
      if (rem === 0) queue.push(v);
    }
  }

  // Fallback for any unvisited nodes (defensive; server prevents cycles).
  for (const id of [...participantIDs].sort()) {
    if (!layerOf.has(id)) layerOf.set(id, 0);
  }

  const maxLayer = [...layerOf.values()].reduce((a, b) => Math.max(a, b), -1);
  const layers: DagNode[][] = Array.from({ length: maxLayer + 1 }, () => []);
  for (const id of [...participantIDs].sort()) {
    const task = byID.get(id)!;
    const layer = layerOf.get(id) ?? 0;
    layers[layer].push({
      ...task,
      layer,
      incoming: incoming.get(id) ?? [],
      outgoing: outgoing.get(id) ?? [],
    });
  }
  return { layers, edges };
}
