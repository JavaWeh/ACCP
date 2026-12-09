import { useEffect, useState } from "react";
import type { Doc } from "../api";
import { short } from "../api";
import { useI18n } from "../i18n";
import type { Workspace } from "../main";
import { Action, Message, Modal } from "../ui";

export function TaskSnapshotModal({
  w,
  snapshotID,
  close,
}: {
  w: Workspace;
  snapshotID: string;
  close: () => void;
}) {
  const { translate, stamp } = useI18n();
  const [snapshot, setSnapshot] = useState<Doc>();
  const [preview, setPreview] = useState<{ label: string; content: string }>();
  const [error, setError] = useState<unknown>();

  useEffect(() => {
    let live = true;
    w.api
      .call<Doc>(`/context-snapshots/${snapshotID}`)
      .then((doc) => {
        if (live) setSnapshot(doc);
      })
      .catch((cause) => {
        if (live) setError(cause);
      });
    return () => {
      live = false;
    };
  }, [w.api, snapshotID]);

  return (
    <Modal title={translate("冻结上下文快照")} close={close}>
      <p className="mb-3 text-sm text-slate-600">
        {translate(
          "本次执行领取时绑定的不可变输入快照；后续 Context 发布不会改变此内容。",
        )}
      </p>
      {error !== undefined && <Message error={error} />}
      {!snapshot ? (
        error === undefined && (
          <p className="text-sm text-slate-600">{translate("正在加载…")}</p>
        )
      ) : (
        <>
          <dl className="facts">
            <dt>Snapshot ID</dt>
            <dd className="font-mono text-xs break-all">{snapshot.id}</dd>
            <dt>{translate("内容摘要")}</dt>
            <dd className="font-mono text-xs break-all">
              {snapshot.content_digest}
            </dd>
            <dt>{translate("创建时间")}</dt>
            <dd>{stamp(snapshot.created_at)}</dd>
          </dl>
          <h3>{translate("绑定的 Context 版本")}</h3>
          {(snapshot.entries || []).map((entry: Doc) => {
            const ctx = w.contexts.find((c) => c.id === entry.context_id);
            return (
              <div className="record-row" key={entry.context_version_id}>
                <span>
                  <strong>{ctx?.name || short(entry.context_id)}</strong>
                  <small>
                    {short(entry.context_version_id)} ·{" "}
                    {short(entry.content_digest)}
                  </small>
                </span>
                <Action
                  run={async () => {
                    const ver = await w.api.call<Doc>(
                      `/contexts/${entry.context_id}/versions/${entry.context_version_id}`,
                    );
                    const contentID = String(ver.content_uri || "")
                      .split(":")
                      .at(-1);
                    if (!contentID) return;
                    const body = await w.api.call<Doc>(
                      `/contents/${contentID}`,
                    );
                    setPreview({
                      label: `${ctx?.name || short(entry.context_id)} · ${ver.source_revision || short(entry.context_version_id)}`,
                      content: String(body.content || ""),
                    });
                  }}
                >
                  {translate("查看正文")}
                </Action>
              </div>
            );
          })}
          {preview && (
            <div className="my-4">
              <strong className="text-xs text-slate-600">
                {preview.label}
              </strong>
              <pre className="mt-1 max-h-72 overflow-auto rounded-lg border border-slate-200 bg-slate-50 p-4 text-xs leading-6 whitespace-pre-wrap break-words">
                {preview.content}
              </pre>
            </div>
          )}
          {Array.isArray(snapshot.artifact_refs) &&
            snapshot.artifact_refs.length > 0 && (
              <>
                <h3>{translate("冻结的前置依赖成果")}</h3>
                {snapshot.artifact_refs.map((ref: Doc) => (
                  <div className="record-row" key={ref.artifact_id}>
                    <span>
                      <strong>{short(ref.artifact_id)}</strong>
                      <small>
                        {translate("所属任务")} {short(ref.task_id)} · v
                        {ref.version} · {short(ref.content_digest)}
                      </small>
                    </span>
                  </div>
                ))}
              </>
            )}
        </>
      )}
    </Modal>
  );
}
