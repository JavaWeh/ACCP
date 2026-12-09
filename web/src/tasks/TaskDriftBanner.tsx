import { Alert } from "@heroui/react";
import type { Doc } from "../api";
import { short } from "../api";
import { useI18n } from "../i18n";
import type { Workspace } from "../main";
import { Field, Form, Input, text } from "../ui";

export type ContextDriftItem = {
  context_id: string;
  context_name: string;
  pinned_version_id: string;
  pinned_source_revision: string;
  latest_published_version_id: string | null;
  latest_source_revision: string | null;
  drifted: boolean;
};

export type TaskContextDrift = {
  task_id: string;
  has_active_run: boolean;
  drifted_count: number;
  items: ContextDriftItem[];
};

/** Build the upgraded context_version_ids array by replacing only drifted
 * versions with their latest published version IDs. */
export function upgradedContextVersionIDs(drift: TaskContextDrift): string[] {
  return drift.items.map((item) =>
    item.drifted && item.latest_published_version_id
      ? item.latest_published_version_id
      : item.pinned_version_id,
  );
}

export function TaskDriftBanner({
  w,
  task,
  drift,
  canChange,
  refreshed,
}: {
  w: Workspace;
  task: Doc;
  drift: TaskContextDrift | undefined;
  canChange: boolean;
  refreshed: () => Promise<void>;
}) {
  const { translate } = useI18n();
  if (!drift || drift.drifted_count === 0) return null;
  const driftedItems = drift.items.filter((item) => item.drifted);
  const canUpgrade =
    canChange &&
    !task.archived &&
    !drift.has_active_run &&
    ["DRAFT", "READY", "BLOCKED"].includes(task.status);

  return (
    <Alert status="warning" className="mb-5">
      <Alert.Indicator />
      <Alert.Content className="space-y-2">
        <Alert.Title>
          {translate("执行依据有 {count} 项已发布新版本", {
            count: drift.drifted_count,
          })}
        </Alert.Title>
        <p className="text-sm">
          {drift.has_active_run
            ? translate(
                "当前存在执行中的 Run，已冻结快照保持不变；请在本次执行结束后再决定是否升级输入。",
              )
            : translate(
                "任务当前仍绑定旧版本；历史快照不会改变，更新输入后任务将回到草稿并需重新提交。",
              )}
        </p>
        <ul className="space-y-1 text-xs">
          {driftedItems.map((item) => (
            <li key={item.context_id}>
              <strong>{item.context_name || short(item.context_id)}</strong>:{" "}
              <code>
                {item.pinned_source_revision || short(item.pinned_version_id)}
              </code>{" "}
              →{" "}
              <code>
                {item.latest_source_revision ||
                  short(item.latest_published_version_id || "")}
              </code>
            </li>
          ))}
        </ul>
        {canUpgrade && (
          <details className="pt-1">
            <summary className="cursor-pointer text-sm font-medium">
              {translate("更新到最新已发布版本（保存为草稿）")}
            </summary>
            <Form
              submit={translate("确认升级执行依据")}
              action={async (data) => {
                const current = await w.api.call(`/tasks/${task.id}`);
                await w.api.call(
                  `/tasks/${task.id}/edit`,
                  {
                    title: current.title,
                    objective: current.objective,
                    repository_id: current.repository_id,
                    acceptance_criteria: current.acceptance_criteria,
                    context_version_ids: upgradedContextVersionIDs(drift),
                    reason: text(data, "reason"),
                  },
                  current.version,
                );
                await refreshed();
              }}
            >
              <Field label={translate("升级原因")}>
                <Input
                  name="reason"
                  required
                  placeholder={translate("说明切换到最新发布版本的原因")}
                />
              </Field>
            </Form>
          </details>
        )}
      </Alert.Content>
    </Alert>
  );
}
