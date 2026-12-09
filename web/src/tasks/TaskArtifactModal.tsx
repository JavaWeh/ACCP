import { useEffect, useState } from "react";
import type { Doc } from "../api";
import { short } from "../api";
import { useI18n } from "../i18n";
import type { Workspace } from "../main";
import { reviewer } from "../workspace/reviewer";
import {
  Action,
  Badge,
  Button,
  Field,
  Form,
  Json,
  Message,
  Modal,
  Select,
  TextArea,
  text,
} from "../ui";

export function TaskArtifactModal({
  w,
  artifactID,
  close,
  onChanged,
  onOpenSnapshot,
}: {
  w: Workspace;
  artifactID: string;
  close: () => void;
  onChanged: () => Promise<void>;
  onOpenSnapshot?: (snapshotID: string) => void;
}) {
  const { translate, label, stamp } = useI18n();
  const [artifact, setArtifact] = useState<Doc>();
  const [content, setContent] = useState("");
  const [history, setHistory] = useState<Doc[]>([]);
  const [error, setError] = useState<unknown>();

  async function load(id: string) {
    const current = await w.api.call<Doc>(`/artifacts/${id}`);
    setArtifact(current);
    setContent("");
    const [reviews, checks] = await Promise.all([
      w.api.all(`/artifacts/${id}/reviews`),
      w.api.all(`/artifacts/${id}/verifications`),
    ]);
    setHistory([...reviews, ...checks]);
    if (String(current.uri || "").startsWith("urn:accp:artifact-content:")) {
      const body = await w.api.call<Doc>(
        `/artifact-contents/${String(current.uri).split(":").at(-1)}`,
      );
      setContent(String(body.content || ""));
    }
  }

  useEffect(() => {
    load(artifactID).catch(setError);
  }, [artifactID, w.api]);

  return (
    <Modal
      title={
        artifact
          ? translate("{kind} · 成果详情", { kind: label(artifact.kind) })
          : translate("交付成果")
      }
      close={close}
    >
      {error !== undefined && <Message error={error} />}
      {!artifact ? (
        error === undefined && (
          <p className="text-sm text-slate-600">{translate("正在加载…")}</p>
        )
      ) : (
        <>
          <div className="mb-4 flex flex-wrap items-center gap-3 text-sm text-slate-600">
            <Badge value={artifact.verification_status} />
            <Badge value={artifact.acceptance_status} />
            <span>
              {translate("版本 {version}", { version: artifact.version })}
            </span>
          </div>
          <dl className="facts">
            <dt>{translate("内容摘要")}</dt>
            <dd className="font-mono text-xs break-all">
              {artifact.content_digest}
            </dd>
            <dt>{translate("不可变版本")}</dt>
            <dd className="font-mono text-xs break-all">
              {artifact.immutable_revision || translate("已存储的正文摘要")}
            </dd>
            <dt>{translate("成果引用")}</dt>
            <dd className="break-all">
              {/^https:\/\//.test(String(artifact.uri || "")) ? (
                <a href={artifact.uri} target="_blank" rel="noreferrer">
                  {artifact.uri} ↗
                </a>
              ) : (
                artifact.uri
              )}
            </dd>
            {artifact.provenance?.context_snapshot_id && (
              <>
                <dt>{translate("执行快照")}</dt>
                <dd className="flex items-center gap-2 font-mono text-xs">
                  <span>{short(artifact.provenance.context_snapshot_id)}</span>
                  {onOpenSnapshot && (
                    <Button
                      variant="ghost"
                      size="sm"
                      onPress={() =>
                        onOpenSnapshot(
                          String(artifact.provenance.context_snapshot_id),
                        )
                      }
                    >
                      {translate("查看冻结快照")}
                    </Button>
                  )}
                </dd>
              </>
            )}
            {Array.isArray(artifact.parent_artifact_ids) &&
              artifact.parent_artifact_ids.length > 0 && (
                <>
                  <dt>{translate("父成果链")}</dt>
                  <dd className="font-mono text-xs break-all">
                    {artifact.parent_artifact_ids.join(", ")}
                  </dd>
                </>
              )}
          </dl>
          {content && (
            <pre className="my-4 max-h-80 overflow-auto rounded-lg border border-slate-200 bg-slate-50 p-4 text-xs leading-6 whitespace-pre-wrap break-words">
              {content}
            </pre>
          )}
          {reviewer(w) && artifact.acceptance_status === "PENDING" && (
            <div className="mt-5 rounded-xl border border-slate-200 bg-slate-50 p-4">
              {["COMMIT", "PULL_REQUEST", "CODE_DIFF"].includes(
                artifact.kind,
              ) && (
                <Action
                  run={async () => {
                    await w.api.call(
                      `/artifacts/${artifact.id}/verifications`,
                      { reason: "Human requested Git provider verification" },
                      artifact.version,
                    );
                    await onChanged();
                    await load(artifact.id);
                  }}
                >
                  {translate("从 Git 服务核验当前版本")}
                </Action>
              )}
              <Form
                submit={translate("提交成果审核")}
                action={async (data) => {
                  await w.api.call(
                    `/artifacts/${artifact.id}/reviews`,
                    {
                      decision: text(data, "decision"),
                      content_digest: artifact.content_digest,
                      reason: text(data, "reason"),
                    },
                    artifact.version,
                  );
                  await onChanged();
                  await load(artifact.id);
                }}
              >
                <Field label={translate("决定")}>
                  <Select name="decision">
                    <option value="ACCEPT">{translate("接受成果")}</option>
                    <option value="REJECT">{translate("拒绝成果")}</option>
                  </Select>
                </Field>
                <Field label={translate("审核依据")}>
                  <TextArea
                    name="reason"
                    required
                    placeholder={translate("说明已核对的内容与证据")}
                  />
                </Field>
              </Form>
            </div>
          )}
          <h3>{translate("来源追踪")}</h3>
          <Json data={artifact.provenance} />
          <h3>{translate("核验与人工审核记录")}</h3>
          {history.length ? (
            history.map((r) => (
              <div className="timeline-item" key={r.id}>
                <strong>
                  {r.decision || r.status} ·{" "}
                  {r.reviewed_by_user_id || r.verified_by_user_id}
                </strong>
                <small>{stamp(r.created_at)}</small>
                <p>
                  {r.reason || r.error_code || translate("Git 服务核验通过")}
                </p>
              </div>
            ))
          ) : (
            <p className="text-sm leading-6 text-slate-600">
              {translate("暂无外部核验或人工审核记录。")}
            </p>
          )}
        </>
      )}
    </Modal>
  );
}
