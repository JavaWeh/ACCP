import { useEffect, useState } from "react";
import type { Doc } from "../api";
import { short } from "../api";
import { useI18n } from "../i18n";
import type { Workspace } from "../main";
import { Badge, Button, Empty, Message, Modal } from "../ui";
import { buildDagLayers, type DagEdge, type DagTask } from "./dagModel";

export function TaskDagModal({
  w,
  loadedTasks,
  close,
  onOpenTask,
}: {
  w: Workspace;
  loadedTasks: Doc[];
  close: () => void;
  onOpenTask: (id: string) => void;
}) {
  const { translate, label } = useI18n();
  const [edges, setEdges] = useState<DagEdge[]>([]);
  const [extraTasks, setExtraTasks] = useState<DagTask[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<unknown>();

  useEffect(() => {
    let live = true;
    w.api
      .all<DagEdge>(`/projects/${w.project.id}/dependencies`)
      .then(async (deps) => {
        if (!live) return;
        setEdges(deps);
        const known = new Set([
          ...w.tasks.map((t) => String(t.id)),
          ...loadedTasks.map((t) => String(t.id)),
        ]);
        const missing = new Set<string>();
        for (const d of deps) {
          if (!known.has(d.predecessor_task_id))
            missing.add(d.predecessor_task_id);
          if (!known.has(d.successor_task_id)) missing.add(d.successor_task_id);
        }
        const fetched = await Promise.all(
          [...missing].slice(0, 30).map((tid) =>
            w.api
              .call<Doc>(`/tasks/${tid}`)
              .then((t) => ({
                id: String(t.id),
                title: String(t.title),
                status: String(t.status),
              }))
              .catch(() => null),
          ),
        );
        if (live) {
          setExtraTasks(fetched.filter((t): t is DagTask => t !== null));
          setLoading(false);
        }
      })
      .catch((cause) => {
        if (live) {
          setError(cause);
          setLoading(false);
        }
      });
    return () => {
      live = false;
    };
  }, [w.api, w.project.id, w.tasks, loadedTasks]);

  const allTasks: DagTask[] = [...w.tasks, ...loadedTasks, ...extraTasks].map(
    (t) => ({
      id: String(t.id),
      title: String(t.title),
      status: String(t.status),
    }),
  );
  const byID = new Map(allTasks.map((t) => [t.id, t]));
  const layout = buildDagLayers(allTasks, edges);

  return (
    <Modal title={translate("项目依赖关系图（DAG）")} close={close}>
      <p className="mb-4 text-sm text-slate-600">
        {translate(
          "按前置依赖层级只读展示任务衔接关系；点击任务标题可直接打开详情。",
        )}
      </p>
      {error !== undefined && <Message error={error} />}
      {loading ? (
        <p className="text-sm text-slate-600">{translate("正在加载…")}</p>
      ) : layout.edges.length === 0 ? (
        <Empty title={translate("当前项目还没有任务依赖")}>
          {translate("在任务详情页配置前置依赖后，这里会展示完整 DAG 关系。")}
        </Empty>
      ) : (
        <div className="flex gap-4 overflow-x-auto pb-2">
          {layout.layers.map((nodes, layerIdx) => (
            <section
              key={layerIdx}
              aria-label={translate("第 {step} 阶段", { step: layerIdx + 1 })}
              className="min-w-60 shrink-0 space-y-3 rounded-lg border border-slate-200 bg-slate-50 p-3"
            >
              <h3 className="m-0 text-xs font-semibold uppercase tracking-wide text-slate-500">
                {translate("第 {step} 阶段", { step: layerIdx + 1 })}
              </h3>
              {nodes.map((node) => (
                <article
                  key={node.id}
                  className="rounded-lg border border-slate-200 bg-white p-3 shadow-xs"
                >
                  <div className="flex items-start justify-between gap-2">
                    <Button
                      variant="ghost"
                      size="sm"
                      className="h-auto p-0 text-left font-semibold text-indigo-700"
                      onPress={() => {
                        close();
                        onOpenTask(node.id);
                      }}
                    >
                      {node.title}
                    </Button>
                    <Badge value={node.status} />
                  </div>
                  {node.incoming.length > 0 && (
                    <ul className="mt-2 space-y-1 border-t border-slate-100 pt-2 text-xs text-slate-600">
                      {node.incoming.map((edge) => (
                        <li key={edge.id}>
                          ←{" "}
                          {byID.get(edge.predecessor_task_id)?.title ||
                            short(edge.predecessor_task_id)}{" "}
                          (
                          {edge.condition.kind === "TASK_DONE"
                            ? translate("等待前置任务完成")
                            : label(edge.condition.artifact_kind || "")}
                          {edge.resolved_artifact_id
                            ? ` · ✓ ${short(edge.resolved_artifact_id)}`
                            : ""}
                          )
                        </li>
                      ))}
                    </ul>
                  )}
                </article>
              ))}
            </section>
          ))}
        </div>
      )}
    </Modal>
  );
}
