import type { API, Doc } from "./api";
import { useI18n } from "./i18n";
import { Button, Field, Form, Input, Modal, TextArea, text } from "./ui";

export function RepositoryEditModal({
  api,
  project,
  repo,
  close,
  onSaved,
}: {
  api: API;
  project: Doc;
  repo: Doc;
  close: () => void;
  onSaved: (message: string) => Promise<void>;
}) {
  const { translate } = useI18n();
  const isGitLab = repo.provider_id === "gitlab";
  return (
    <Modal title={translate("编辑仓库与凭证")} close={close}>
      <p className="mb-3 break-all text-sm text-slate-600">
        {String(repo.url)}
      </p>
      <Form
        submit={translate("保存仓库设置")}
        onDone={() => undefined}
        action={async (data) => {
          const body: Record<string, unknown> = {
            default_branch: text(data, "default_branch").trim(),
            display_name: text(data, "display_name").trim(),
            reason: text(data, "reason"),
          };
          if (isGitLab) {
            const token = text(data, "access_token").trim();
            if (token) body.access_token = token;
          }
          await api.call(
            `/projects/${project.id}/repositories/${repo.id}/changes`,
            body,
            Number(repo.version || 1),
          );
          close();
          await onSaved(
            translate("已更新仓库 {url}", { url: String(repo.url) }),
          );
        }}
      >
        <Field label={translate("显示名称（可选）")}>
          <Input
            name="display_name"
            defaultValue={String(repo.display_name || "")}
          />
        </Field>
        <Field label={translate("默认分支")}>
          <Input
            name="default_branch"
            required
            defaultValue={String(repo.default_branch || "main")}
          />
        </Field>
        {isGitLab && (
          <Field
            label={translate("轮换访问令牌（只读，可选）")}
            hint={translate("留空则保留当前已保存的令牌；新令牌不会回显")}
          >
            <Input
              name="access_token"
              type="password"
              autoComplete="off"
              placeholder="glpat-…"
            />
          </Field>
        )}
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
