import { useEffect, useState } from "react";
import type { API, Doc, Page } from "./api";
import { short } from "./api";
import { useI18n } from "./i18n";
import {
  Badge,
  Button,
  Empty,
  Field,
  Form,
  Input,
  Json,
  Message,
  Modal,
  text,
} from "./ui";

export function WebhookDeliveriesModal({
  api,
  projectID,
  hook,
  close,
  onReplayed,
}: {
  api: API;
  projectID: string;
  hook: Doc;
  close: () => void;
  onReplayed: () => Promise<void>;
}) {
  const { translate, label, stamp } = useI18n();
  const [items, setItems] = useState<Doc[]>([]);
  const [nextCursor, setNextCursor] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [status, setStatus] = useState("");
  const [error, setError] = useState<unknown>();

  async function loadPage(cursor = "", append = false) {
    setLoading(true);
    setError(undefined);
    try {
      const qs = new URLSearchParams({ limit: "25" });
      if (cursor) qs.set("cursor", cursor);
      const page = await api.call<Page>(
        `/projects/${projectID}/webhooks/${hook.id}/deliveries?${qs}`,
      );
      setItems((prev) => (append ? [...prev, ...page.items] : page.items));
      setNextCursor(page.next_cursor ?? null);
    } catch (err) {
      setError(err);
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    loadPage();
  }, [api, projectID, hook.id]);

  return (
    <Modal title={translate("Webhook 投递记录")} close={close}>
      <p className="mb-3 break-all text-xs font-mono text-slate-600">
        {String(hook.url)}
      </p>
      <p className="mb-4 text-sm text-slate-600">
        {translate(
          "仅显示已脱敏的投递载荷与状态；对未送达或已放弃的记录可手动触发重新投递。",
        )}
      </p>
      {error !== undefined && <Message error={error} />}
      {status && (
        <p role="status" className="mb-3 text-sm text-emerald-700">
          {status}
        </p>
      )}
      {loading && items.length === 0 ? (
        <p className="text-sm text-slate-600">{translate("正在加载…")}</p>
      ) : items.length === 0 ? (
        <Empty title={translate("尚无投递记录")}>
          {translate("该端点暂无投递记录。")}
        </Empty>
      ) : (
        <div className="space-y-3">
          {items.map((d) => (
            <article
              key={d.id}
              className="rounded-lg border border-slate-200 bg-slate-50 p-3 text-sm"
            >
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex flex-wrap items-center gap-2">
                  <Badge value={String(d.status)} />
                  <strong>{label(String(d.event_type))}</strong>
                  <code className="text-xs text-slate-500">
                    {short(String(d.id))}
                  </code>
                </div>
                <span className="text-xs text-slate-500">
                  {stamp(String(d.created_at))}
                </span>
              </div>
              <p className="mt-1 text-xs text-slate-600">
                {translate("已尝试 {count} 次", { count: Number(d.attempts) })}
                {d.last_status ? ` · HTTP ${d.last_status}` : ""}
                {d.last_error_code ? ` · ${d.last_error_code}` : ""}
              </p>
              <details className="mt-2">
                <summary className="cursor-pointer text-xs text-slate-700">
                  {translate("查看脱敏载荷")}
                </summary>
                <Json data={d.payload} />
              </details>
              {d.status !== "DELIVERED" && (
                <details className="mt-2">
                  <summary className="cursor-pointer text-xs font-medium text-indigo-700">
                    {translate("重新投递")}
                  </summary>
                  <Form
                    submit={translate("确认重新投递")}
                    action={async (data) => {
                      await api.call(
                        `/projects/${projectID}/webhooks/${hook.id}/deliveries/${d.id}/replay`,
                        { reason: text(data, "reason") },
                      );
                      setStatus(translate("已将该投递重新加入队列。"));
                      await loadPage();
                      await onReplayed();
                    }}
                  >
                    <Field label={translate("重投原因")}>
                      <Input name="reason" required />
                    </Field>
                  </Form>
                </details>
              )}
            </article>
          ))}
          {nextCursor && (
            <div className="pt-2 text-center">
              <Button
                variant="secondary"
                size="sm"
                isDisabled={loading}
                onPress={() => loadPage(nextCursor, true)}
              >
                {translate("加载更多")}
              </Button>
            </div>
          )}
        </div>
      )}
    </Modal>
  );
}
