// Managed-server e2e for the interaction paths the pure specs
// (comments/notifications/audit.spec.ts) leave as residual risk
// (v1.1.0 "Known follow-up 3", v1.2.0 "Known limits 2"): task comments
// (failed send keeps the draft, "@" opens the member picker, the thread
// auto-scrolls to a new comment), the notification centre (unread badge,
// deep links to a task and to `?approval=`, mark-read) and the audit page
// (REVIEWER has no export, ADMIN export triggers a real browser download).
// Synthetic data only: every /api/v1 call is answered by page.route.
import { expect, test } from "@playwright/test";
import type { Page } from "@playwright/test";
import { readFile } from "node:fs/promises";

type Post = { path: string; body: any };

const PROJECT = "project_demo";
const TASK_PATH = `/projects/${PROJECT}/tasks/task_demo`;
const APPROVAL_LINK = `/projects/${PROJECT}/approvals?approval=approval_demo`;

async function fixture(page: Page, roles = ["ADMIN", "MEMBER", "REVIEWER"]) {
  const posts: Post[] = [];
  const gets: string[] = [];
  const errors: string[] = [];
  page.on("pageerror", (error) => errors.push(error.message));
  const me = {
    id: "user_demo",
    organization_id: "org_demo",
    project_id: PROJECT,
    display_name: "演示用户",
    roles,
    membership_active: true,
    account_active: true,
    active: true,
    is_org_admin: false,
    version: 1,
  };
  const bob = {
    ...me,
    id: "user_bob",
    display_name: "Bob",
    roles: ["MEMBER"],
  };
  const task = {
    id: "task_demo",
    title: "验证协作界面",
    objective: "检查评论、通知与审计交互",
    owner_user_id: me.id,
    status: "IN_PROGRESS",
    version: 1,
    context_version_ids: [],
    acceptance_criteria: ["核对测试证据"],
    updated_at: "2026-01-01T00:00:00Z",
  };
  // Enough history that the page is taller than the viewport, so the
  // auto-scroll assertion is meaningful.
  const comments = Array.from({ length: 24 }, (_, i) => {
    const at = new Date(Date.UTC(2026, 0, 1, 0, i)).toISOString();
    return {
      id: `comment_${String(i).padStart(2, "0")}`,
      task_id: task.id,
      author_user_id: bob.id,
      author_name: bob.display_name,
      body: `历史评论 ${i + 1}`,
      mentions: [],
      edited: false,
      deleted: false,
      created_at: at,
      updated_at: at,
    };
  });
  const notifications = [
    {
      id: "notif_task",
      type: "TASK_ASSIGNED",
      project_id: PROJECT,
      project_name: "演示项目",
      title: "任务分配：验证协作界面",
      occurred_at: "2026-01-01T00:10:00Z",
      deep_link: TASK_PATH,
      read: false,
    },
    {
      id: "notif_approval",
      type: "APPROVAL_PENDING",
      project_id: PROJECT,
      project_name: "演示项目",
      title: "审批请求：部署演示工具",
      occurred_at: "2026-01-01T00:05:00Z",
      deep_link: APPROVAL_LINK,
      read: false,
    },
  ];
  const approval = {
    id: "approval_demo",
    status: "PENDING",
    requester_user_id: bob.id,
    invocation_id: "invocation_demo",
    binding_digest: "digest-demo",
    version: 1,
    binding: {
      tool_id: "tool_demo",
      resource_id: "resource_demo",
      resource_version: "1",
      policy_version: "1",
      tool_schema_version: "1",
      expires_at: "2026-01-02T00:00:00Z",
      artifact_ids: [],
    },
  };
  const auditRecord = {
    id: "audit_demo",
    occurred_at: "2026-01-01T00:00:00Z",
    action: "task.created",
    resource_id: "task_demo_resource_identifier",
    accountable_user_id: me.id,
    actor: { kind: "HUMAN", user_id: me.id },
    result: "SUCCEEDED",
    trace_id: "trace-demo",
  };
  const exports = {
    jsonl: {
      contentType: "application/x-ndjson",
      body: JSON.stringify(auditRecord) + "\n",
    },
    csv: {
      contentType: "text/csv; charset=utf-8",
      body: "id,action,result\naudit_demo,task.created,SUCCEEDED\n",
    },
  } as const;
  let commentFailures = 0;
  let commentGate: Promise<void> | undefined;

  await page.route("**/api/v1/**", async (route) => {
    const request = route.request();
    const url = new URL(request.url());
    const path = url.pathname.replace("/api/v1", "");
    const send = (body: unknown, status = 200) =>
      route.fulfill({ status, json: body });
    if (request.method() === "POST") {
      const body = request.postDataJSON();
      posts.push({ path, body });
      if (path === "/tasks/task_demo/comments") {
        if (commentFailures > 0) {
          commentFailures--;
          return send(
            {
              code: "INTERNAL_ERROR",
              detail: "评论服务暂时不可用",
              trace_id: "trace-comment",
            },
            500,
          );
        }
        if (commentGate) await commentGate;
        const at = new Date(Date.UTC(2026, 0, 2)).toISOString();
        const created = {
          id: "comment_new",
          task_id: task.id,
          author_user_id: me.id,
          author_name: me.display_name,
          body: body.body,
          mentions: body.mentions ?? [],
          edited: false,
          deleted: false,
          created_at: at,
          updated_at: at,
        };
        comments.push(created);
        return send(created);
      }
      const read = /^\/me\/notifications\/([^/]+)\/read$/.exec(path);
      if (read) {
        const item = notifications.find(
          (n) => n.id === decodeURIComponent(read[1]),
        );
        if (item) item.read = true;
        return send({
          unread_count: notifications.filter((n) => !n.read).length,
        });
      }
      return send({ id: "created_demo", version: 1 });
    }
    gets.push(path + url.search);
    if (path === "/auth/config") return send({ mode: "development" });
    if (path === "/me") return send(me);
    if (path === "/projects")
      return send({
        items: [
          {
            id: PROJECT,
            name: "演示项目",
            status: "ACTIVE",
            version: 1,
            roles,
          },
        ],
      });
    if (path === `/projects/${PROJECT}/members`)
      return send({ items: [me, bob] });
    if (path === `/projects/${PROJECT}/workbench`)
      return send({
        mine: 1,
        review: 0,
        attention: 0,
        approvals: 1,
        checked_at: new Date().toISOString(),
        action_tasks: [],
        recent_tasks: [task],
      });
    if (path === `/projects/${PROJECT}/tasks`) return send({ items: [task] });
    if (path === `/projects/${PROJECT}/approvals`)
      return send({ items: [approval] });
    if (path === "/approvals/approval_demo") return send(approval);
    if (path === "/tool-invocations/invocation_demo")
      return send({
        id: "invocation_demo",
        status: "WAITING_APPROVAL",
        parameters: { target: "resource_demo" },
      });
    if (path === "/tasks/task_demo") return send(task);
    if (path === "/tasks/task_demo/comments") return send({ items: comments });
    if (path === "/me/notifications/summary")
      return send({
        unread_count: notifications.filter((n) => !n.read).length,
      });
    if (path === "/me/notifications") {
      const unread = url.searchParams.get("unread") === "true";
      return send({
        items: notifications
          .filter((n) => !unread || !n.read)
          .map((n) => ({ ...n })),
      });
    }
    if (path === `/projects/${PROJECT}/audit-records`)
      return send({ items: [auditRecord] });
    if (path === `/projects/${PROJECT}/audit-records/export`) {
      const format = url.searchParams.get("format") === "csv" ? "csv" : "jsonl";
      return route.fulfill({
        status: 200,
        headers: {
          "Content-Type": exports[format].contentType,
          "Content-Disposition": `attachment; filename="audit-${PROJECT}.${format}"`,
        },
        body: exports[format].body,
      });
    }
    return send({ items: [] });
  });

  return {
    posts,
    gets,
    errors,
    exports,
    failNextComment() {
      commentFailures = 1;
    },
    /** Hold the next successful comment POST until the returned release(). */
    holdNextComment() {
      let release!: () => void;
      commentGate = new Promise<void>((resolve) => {
        release = () => {
          commentGate = undefined;
          resolve();
        };
      });
      return release;
    },
  };
}

async function login(page: Page) {
  await page.goto("/dev-login");
  await page.getByLabel("个人开发凭证").fill("synthetic-ui-test-value");
  await page.getByRole("button", { name: "登录工作空间", exact: true }).click();
  await expect(
    page.getByRole("heading", { name: "工作概览", exact: true }),
  ).toBeVisible();
}

async function go(page: Page, path: string) {
  await page.evaluate((next) => {
    history.pushState(null, "", next);
    dispatchEvent(new PopStateEvent("popstate"));
  }, path);
}

async function expectAccessible(page: Page) {
  await page.evaluate(async () => {
    await Promise.all(
      document.getAnimations().map((a) => a.finished.catch(() => {})),
    );
  });
  const { default: AxeBuilder } = await import("@axe-core/playwright");
  const result = await new AxeBuilder({ page })
    .withTags(["wcag2a", "wcag2aa", "wcag21aa"])
    .analyze();
  expect(
    result.violations.map((v) => ({
      id: v.id,
      nodes: v.nodes.map((n) => ({
        target: n.target,
        summary: n.failureSummary,
      })),
    })),
  ).toEqual([]);
}

test.describe("task comments", () => {
  test("@ opens the member picker, a failed send keeps the draft and a retry auto-scrolls to the new comment", async ({
    page,
  }) => {
    const api = await fixture(page);
    await login(page);
    await go(page, TASK_PATH);
    await expect(page.getByRole("region", { name: "任务评论" })).toBeVisible();
    await expectAccessible(page);
    const region = page.getByRole("region", { name: "任务评论" });
    const thread = region.getByRole("list", { name: "任务评论" });
    await expect(thread.getByRole("listitem")).toHaveCount(24);
    const input = region.getByRole("textbox", { name: "评论", exact: true });

    // Typing "@" opens the picker listing the active members.
    await input.fill("请看一下 @");
    const picker = region.getByRole("listbox", { name: "提及成员" });
    await expect(picker).toBeVisible();
    await expect(picker.getByRole("option")).toHaveCount(2);
    await expectAccessible(page);
    // The query narrows the candidates; choosing one inserts the mention.
    await input.pressSequentially("Bo");
    await expect(picker.getByRole("option")).toHaveCount(1);
    await picker.getByRole("option", { name: "提及成员：Bob" }).click();
    await expect(picker).toHaveCount(0);
    await expect(input).toHaveValue("请看一下 @Bob ");
    await expect(input).toBeFocused();
    await input.pressSequentially("谢谢");
    const draft = "请看一下 @Bob 谢谢";
    await expect(input).toHaveValue(draft);

    // A failed send shows the error and keeps the draft (incl. @mention).
    api.failNextComment();
    const sendButton = region.getByRole("button", { name: "发送评论" });
    await sendButton.click();
    // The composer's alert wraps the shared <Message> (itself an alert).
    const alert = region.getByRole("alert").first();
    await expect(alert).toContainText("无法发送评论");
    await expect(alert).toContainText("评论服务暂时不可用");
    await expect(input).toHaveValue(draft);
    await expect(sendButton).toBeEnabled();
    expect(api.posts.at(-1)).toEqual({
      path: "/tasks/task_demo/comments",
      body: { body: draft, mentions: ["user_bob"] },
    });
    await expect(thread.getByRole("listitem")).toHaveCount(24);
    await expectAccessible(page);

    // Retry succeeds. Scroll away while the request is in flight so the
    // assertion proves the thread scrolls itself to the newest comment.
    const release = api.holdNextComment();
    const posted = page.waitForRequest(
      (request) =>
        request.method() === "POST" &&
        request.url().endsWith("/api/v1/tasks/task_demo/comments"),
    );
    await sendButton.click();
    await posted;
    await page.evaluate(() => scrollTo(0, 0));
    await expect(input).not.toBeInViewport();
    release();
    const newest = thread.getByRole("listitem").last();
    await expect(newest).toContainText(draft);
    await expect(newest).toContainText("演示用户");
    await expect(thread.getByRole("listitem")).toHaveCount(25);
    await expect(newest).toBeInViewport();
    await expect(input).toHaveValue("");
    await expect(region.getByRole("alert")).toHaveCount(0);
    await expect(region.getByRole("status")).toHaveText("评论已发送");
    expect(
      api.posts.filter((p) => p.path === "/tasks/task_demo/comments"),
    ).toHaveLength(2);
    await expectAccessible(page);
    expect(api.errors).toEqual([]);
  });
});

test.describe("notification centre", () => {
  test("badge shows unread count; deep links open the task and focus the approval, marking each read", async ({
    page,
  }) => {
    const api = await fixture(page);
    await login(page);
    const bell = page.getByRole("button", { name: /^通知（\d+ 条未读）$/ });
    await expect(bell).toHaveAccessibleName("通知（2 条未读）");
    await expect(bell).toHaveText("2");
    await expect(bell).toHaveAttribute("aria-expanded", "false");

    await bell.click();
    const panel = page.getByRole("dialog", { name: "通知" });
    await expect(panel).toBeVisible();
    await expect(bell).toHaveAttribute("aria-expanded", "true");
    await expect(panel.getByText("2 条未读", { exact: true })).toBeVisible();
    const taskLink = panel.getByRole("link", {
      name: /任务分配：验证协作界面/,
    });
    await expect(taskLink).toHaveAttribute("href", TASK_PATH);
    await expect(taskLink).toContainText("任务已指派给你");
    await expect(
      panel.getByRole("link", { name: /审批请求：部署演示工具/ }),
    ).toHaveAttribute("href", APPROVAL_LINK);
    await expectAccessible(page);

    // Task deep link: navigates in-app, closes the panel, marks it read.
    await taskLink.click();
    await expect(page).toHaveURL(new RegExp(`${TASK_PATH}$`));
    await expect(panel).toHaveCount(0);
    await expect(
      page
        .getByRole("region", { name: "任务详情" })
        .getByRole("heading", { name: "验证协作界面" }),
    ).toBeVisible();
    await expect(bell).toHaveAccessibleName("通知（1 条未读）");
    await expect(bell).toHaveText("1");
    await expect
      .poll(() => api.posts.map((p) => p.path))
      .toContain("/me/notifications/notif_task/read");

    // Approval deep link: lands on the approvals page and opens the focused
    // approval; the one-shot `?approval=` query is consumed afterwards.
    await bell.click();
    await expect(panel.getByText("1 条未读", { exact: true })).toBeVisible();
    await panel.getByRole("link", { name: /审批请求：部署演示工具/ }).click();
    await expect(panel).toHaveCount(0);
    const review = page.getByRole("dialog", { name: "检查并审批操作" });
    await expect(review).toBeVisible();
    await expect(review).toContainText("resource_demo");
    await expect(page).toHaveURL(new RegExp(`/projects/${PROJECT}/approvals$`));
    expect(api.gets).toContain("/approvals/approval_demo");
    await expect
      .poll(() => api.posts.map((p) => p.path))
      .toContain("/me/notifications/notif_approval/read");
    await expect(bell).toHaveAccessibleName("通知（0 条未读）");
    await expect(bell).toHaveText("");
    await expectAccessible(page);
    expect(api.errors).toEqual([]);
  });
});

test.describe("audit export", () => {
  test("REVIEWER reads audit records but has no export control", async ({
    page,
  }) => {
    const api = await fixture(page, ["REVIEWER"]);
    await login(page);
    // The management area opens straight on the audit page for reviewers.
    await page.getByTestId("area-management").click();
    await expect(
      page.getByRole("heading", { name: "审计记录", exact: true }),
    ).toBeVisible();
    await expect(page.getByText("task.created")).toBeVisible();
    await expect(page.getByRole("button", { name: "应用筛选" })).toBeVisible();
    await expect(page.getByRole("button", { name: /^导出/ })).toHaveCount(0);
    await expect(page.getByRole("group", { name: "导出" })).toHaveCount(0);
    await expect(page.getByText("导出为 JSONL")).toHaveCount(0);
    await expect(page.getByText("导出为 CSV")).toHaveCount(0);
    expect(api.gets.some((g) => g.includes("/audit-records/export"))).toBe(
      false,
    );
    await expectAccessible(page);
    expect(api.errors).toEqual([]);
  });

  test("ADMIN exports filtered JSONL and CSV as browser downloads", async ({
    page,
  }) => {
    const api = await fixture(page);
    await login(page);
    await go(page, `/projects/${PROJECT}/audit`);
    await expect(
      page.getByRole("heading", { name: "审计记录", exact: true }),
    ).toBeVisible();
    await expect(page.getByText("task.created")).toBeVisible();

    const exportButton = page.getByRole("button", { name: "导出 ▾" });
    const exportMenu = page.getByRole("group", { name: "导出" });
    await exportButton.click();
    await expect(exportMenu).toBeVisible();
    await expect(exportButton).toHaveAttribute("aria-expanded", "true");
    await expectAccessible(page);

    for (const format of ["jsonl", "csv"] as const) {
      if (format === "csv") {
        // Exports carry the applied filters (not the cursor).
        await page.getByRole("textbox", { name: "执行人" }).fill("user_demo");
        await page.getByRole("button", { name: "应用筛选" }).click();
        await expect(page.getByText("task.created")).toBeVisible();
        await exportButton.click();
      }
      const responded = page.waitForResponse((response) =>
        response.url().includes("/audit-records/export"),
      );
      const downloaded = page.waitForEvent("download");
      await page
        .getByRole("button", { name: `导出为 ${format.toUpperCase()}` })
        .click();
      const [response, download] = await Promise.all([responded, downloaded]);
      const query = new URL(response.url()).searchParams;
      expect(query.get("format")).toBe(format);
      expect(query.get("cursor")).toBeNull();
      if (format === "csv") expect(query.get("actor")).toBe("user_demo");
      expect(response.headers()["content-type"]).toBe(
        api.exports[format].contentType,
      );
      expect(download.suggestedFilename()).toBe(`audit-${PROJECT}.${format}`);
      const file = await download.path();
      expect(await readFile(file, "utf8")).toBe(api.exports[format].body);
      await expect(
        page.getByText(`已开始下载脱敏审计（${format.toUpperCase()}）`),
      ).toBeVisible();
      await expect(exportMenu).toHaveCount(0);
    }
    await expectAccessible(page);
    expect(api.errors).toEqual([]);
  });
});
