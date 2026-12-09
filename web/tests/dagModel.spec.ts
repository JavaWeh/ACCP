import { expect, test } from "@playwright/test";
import { buildDagLayers } from "../src/tasks/dagModel";

test("buildDagLayers returns empty layout when project has no edges", () => {
  const layout = buildDagLayers(
    [{ id: "task_1", title: "Solo", status: "READY" }],
    [],
  );
  expect(layout.layers).toEqual([]);
  expect(layout.edges).toEqual([]);
});

test("buildDagLayers computes topological layers for diamond DAG", () => {
  const tasks = [
    { id: "task_a", title: "Spec", status: "DONE" },
    { id: "task_b", title: "Backend", status: "RUNNING" },
    { id: "task_c", title: "Frontend", status: "READY" },
    { id: "task_d", title: "Integration", status: "BLOCKED" },
    { id: "task_isolated", title: "Unrelated", status: "DRAFT" },
  ];
  const edges = [
    {
      id: "dep_1",
      predecessor_task_id: "task_a",
      successor_task_id: "task_b",
      condition: { kind: "ARTIFACT_ACCEPTED", artifact_kind: "API_DOCUMENT" },
      resolved_artifact_id: "art_1",
    },
    {
      id: "dep_2",
      predecessor_task_id: "task_a",
      successor_task_id: "task_c",
      condition: { kind: "TASK_DONE" },
    },
    {
      id: "dep_3",
      predecessor_task_id: "task_b",
      successor_task_id: "task_d",
      condition: { kind: "TASK_DONE" },
    },
    {
      id: "dep_4",
      predecessor_task_id: "task_c",
      successor_task_id: "task_d",
      condition: { kind: "TASK_DONE" },
    },
  ];

  const layout = buildDagLayers(tasks, edges);
  expect(layout.layers).toHaveLength(3);
  expect(layout.layers[0].map((n) => n.id)).toEqual(["task_a"]);
  expect(layout.layers[1].map((n) => n.id)).toEqual(["task_b", "task_c"]);
  expect(layout.layers[2].map((n) => n.id)).toEqual(["task_d"]);
  expect(layout.layers[1][0].incoming[0].resolved_artifact_id).toBe("art_1");
  expect(layout.layers[2][0].incoming).toHaveLength(2);
});

test("buildDagLayers synthesizes placeholder nodes for unloaded tasks and handles defensive cycles", () => {
  const layout = buildDagLayers(
    [{ id: "task_a", title: "Known", status: "READY" }],
    [
      {
        id: "dep_1",
        predecessor_task_id: "task_a",
        successor_task_id: "task_missing",
        condition: { kind: "TASK_DONE" },
      },
      {
        id: "dep_2",
        predecessor_task_id: "task_missing",
        successor_task_id: "task_a",
        condition: { kind: "TASK_DONE" },
      },
    ],
  );
  expect(layout.layers).toHaveLength(1);
  expect(layout.layers[0].map((n) => n.id)).toEqual(["task_a", "task_missing"]);
  expect(layout.layers[0][1].status).toBe("UNKNOWN");
});
