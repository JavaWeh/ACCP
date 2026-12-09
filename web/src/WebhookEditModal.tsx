import { useState } from "react";
import { ApiError, type API, type Doc } from "./api";
import { useI18n } from "./i18n";
import { Button, Field, Form, Input, Modal, TextArea, text } from "./ui";

export const WEBHOOK_EVENT_TYPES = [
  "REVIEW_REQUIRED",
  "APPROVAL_REQUESTED",
  "APPROVAL_DECIDED",
  "TASK_BLOCKED",
  "TASK_COMPLETED",
  "CONTEXT_PUBLISHED",
] as const;

export function WebhookEditModal({
  api,
  projectID,
  hook,
  close,
  onSaved,
}: {
  api: API;
  projectID: string;
  hook: Doc;
  close: () => void;
  onSaved: () => Promise<void>;
}) {
  const { translate, label } = useI18n();
  const [urlError, setUrlError] = useState("");
  const [eventError, setEventError] = useState("");
  const currentEvents = new Set<string>(
    Array.isArray(hook.event_types) ? hook.event_types.map(String) : [],
  );

  return (
    <Modal title={translate("编辑 webhook")} close={close}>
      <Form
        submit={translate("保存 webhook 设置")}
        onDone={() => undefined}
        action={async (data) => {
          setUrlError("");
          setEventError("");
          const url = text(data, "url").trim();
          const eventTypes = data.getAll("event_types").map(String);
          if (eventTypes.length === 0) {
            setEventError(translate("请至少选择一个事件类型"));
            return { keepOpen: true };
          }
          try {
            await api.call<Doc>(
              `/projects/${projectID}/webhooks/${hook.id}/changes`,
              {
                url,
                event_types: eventTypes,
                reason: text(data, "reason"),
              },
              hook.version as number,
            );
            await onSaved();
            close();
          } catch (err) {
            if (
              err instanceof ApiError &&
              err.code === "WEBHOOK_URL_REJECTED"
            ) {
              setUrlError(
                translate("地址被拒绝：仅允许 HTTPS、允许列表内且非内网地址"),
              );
              return { keepOpen: true };
            }
            throw err;
          }
        }}
      >
        <Field
          label={translate("推送地址（HTTPS）")}
          hint={translate("主机需在运维配置的允许列表内")}
          error={urlError || undefined}
        >
          <Input
            name="url"
            required
            autoFocus
            defaultValue={String(hook.url)}
            isInvalid={!!urlError}
            onChange={() => setUrlError("")}
          />
        </Field>
        <fieldset>
          <legend>{translate("订阅事件")}</legend>
          {eventError && (
            <p role="alert" className="text-sm text-rose-700">
              {eventError}
            </p>
          )}
          <div className="flex flex-wrap gap-3">
            {WEBHOOK_EVENT_TYPES.map((type) => (
              <label key={type} className="inline-flex items-center gap-1.5">
                <input
                  type="checkbox"
                  name="event_types"
                  value={type}
                  defaultChecked={currentEvents.has(type)}
                />
                {label(type)}
              </label>
            ))}
          </div>
        </fieldset>
        <Field label={translate("操作原因")}>
          <TextArea name="reason" required />
        </Field>
        <div className="mb-2">
          <Button type="button" variant="tertiary" onPress={close}>
            {translate("取消")}
          </Button>
        </div>
      </Form>
    </Modal>
  );
}
