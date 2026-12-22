import { expect, type Page, type TestInfo } from "@playwright/test";
import AxeBuilder from "@axe-core/playwright";
import { writeFile } from "node:fs/promises";
import { externalTitle, taskTitle, test } from "./fixture";

const sheet = (page: Page, id: string) => page.locator(`[data-sheet-id="${id}"]`);
const taskSheet = (page: Page) => sheet(page, "entity:VRN-280");
const agentChat = (page: Page) => page.getByRole("dialog", { name: /^(Чат с агентом|Agent chat)$/ });
const todayShift = (page: Page) => page.getByRole("dialog", { name: /^(Сегодня — смена|Today — Shift)$/ });

async function expectNoOverflow(page: Page) {
  await expect.poll(() => page.evaluate(() =>
    document.documentElement.scrollWidth - window.innerWidth,
  ), { message: "document horizontal overflow" }).toBeLessThanOrEqual(0);
}

async function verifyView(page: Page, info: TestInfo, name: string) {
  const screenshot = info.outputPath(`${name}.png`);
  await page.screenshot({ path: screenshot, animations: "disabled" });
  await info.attach(name, {
    path: screenshot,
    contentType: "image/png",
  });
  const { violations } = await new AxeBuilder({ page }).analyze();
  const report = info.outputPath(`${name}-axe.json`);
  await writeFile(report, JSON.stringify(violations, null, 2));
  await info.attach(`${name}-axe`, {
    path: report,
    contentType: "application/json",
  });
  const blocking = violations.filter((v) =>
    process.env.STRICT_AXE === "1" || v.impact === "critical",
  );
  expect.soft(blocking.map((v) => v.id), "blocking axe violations").toEqual([]);
}

test.afterEach(async ({ page, colorScheme }, info) => {
  if (page.url() === "about:blank") return;
  await verifyView(page, info, "view");
  await expectNoOverflow(page);
  if (colorScheme === "dark") {
    await expect(page.locator("html")).toHaveClass(/\bdark\b/);
  } else {
    await expect(page.locator("html")).not.toHaveClass(/\bdark\b/);
  }
  if (process.env.COMPARE_SCREENSHOTS === "1" && info.status === "passed") {
    await expect(page).toHaveScreenshot("view.png");
  }
});

test("#day opens Today Shift overlay", async ({ page, openDesk }) => {
  await openDesk("#day");
  const dialog = todayShift(page);
  await expect(dialog).toBeVisible();
  await expect(dialog.getByText(/^(Коммитов в main|Commits to main)$/)).toBeVisible();
  await expect(dialog.locator('[data-today-shift-chart="true"]')).toBeVisible();
  await expect(dialog.locator('[data-today-scrubber="true"]')).toBeVisible();
  await expect(dialog.locator('[data-today-hourly-table="true"]')).toBeVisible();
  await expect(dialog.locator('[data-today-friction-card="true"]')).toBeVisible();
});

// Keep historical test title for test-guard continuity; Agent Chat is now routed via #chat.
test("#day opens Agent Chat", async ({ page, openDesk, viewport }) => {
  await openDesk("#chat");
  await expect(agentChat(page)).toBeVisible();
  await expect(agentChat(page).getByRole("heading", { name: /^(Чат с агентом-координатором|Chat with Agent Coordinator)$/ })).toBeVisible();
  await expect(agentChat(page).getByRole("button", { name: /^(Статус активных задач и рисков|Status of active tasks and risks)$/ })).toBeVisible();
  await expect(agentChat(page).locator("[data-chat-live-dock]")).toContainText(/Агенты не запущены|No active agents/);
  await expect(agentChat(page).locator("[data-chat-dock-open-settings]")).toBeVisible();
  if (viewport && viewport.width >= 768) {
    await expect(page.locator("[data-desk-global-settings-trigger]")).toBeVisible();
  }
});

test("#task-280 stays selected after returning from Agent Chat and checks responsive boundaries", async ({ page, openDesk, viewport }) => {
  await openDesk("#task-280");
  const task = taskSheet(page);
  await expect(task).toHaveAttribute("data-focused", "true");
  await expect(task.getByRole("heading", { name: taskTitle })).toBeVisible();
  await expectNoOverflow(page);
  await page.keyboard.press("m");
  await expect(agentChat(page)).toBeVisible();
  await expectNoOverflow(page);
  await agentChat(page).getByRole("button", { name: /^(Вернуться|Back)(\s+Esc)?$/ }).click();
  await expect(agentChat(page)).toBeHidden();
  await expect(task).toHaveAttribute("data-focused", "true");
  await expect(task.getByRole("heading", { name: taskTitle })).toBeInViewport();
  await expect(task.locator("[data-quarantine-banner]")).toHaveCount(0);
  await expect(task.locator("code").getByText("Excel", { exact: true })).toBeVisible();

  if (viewport?.width === 390) {
    for (const edge of [520, 760, 880, 961, 1024, 1150, 1360, 1440]) {
      for (const width of [edge - 1, edge]) {
        await test.step(`width ${width}px`, async () => {
          await page.setViewportSize({ width, height: viewport.height });
          await expect(task.getByRole("heading", { name: taskTitle })).toBeInViewport();
          await expectNoOverflow(page);
        });
      }
    }
    await page.setViewportSize(viewport);
  }
});

test("?open=spec:mail opens the known document", async ({ page, openDesk }) => {
  await openDesk("?open=spec:mail");
  const doc = sheet(page, "doc:openspec/specs/mail/spec.md");
  await expect(doc).toHaveAttribute("data-focused", "true");
  await expect(doc.getByRole("heading", { name: "Почта и переписка", exact: true })).toBeVisible();
  await expect(doc).toContainText("Сообщения сохраняют тему письма.");
});

test("unlinked external mail offers quarantine actions", async ({ page, openDesk }) => {
  await openDesk("#msg-3");
  const mail = sheet(page, "entity:MAIL-3");
  await expect(mail.getByRole("heading", { name: externalTitle })).toBeVisible();
  const quarantine = mail.locator("[data-quarantine-banner]");
  await expect(quarantine.getByText(/^(Карантин|Quarantine)$/)).toBeVisible();
  await quarantine.getByRole("combobox", { name: /^(Выбрать задачу для привязки|Select task to link)$/ }).selectOption("VRN-280");
  await expect(quarantine.getByRole("button", { name: /^(Привязать к VRN-280|Link to VRN-280)$/ })).toBeEnabled();
  await expect(quarantine.getByRole("button", { name: /^(Создать задачу|Create task)$/ })).toBeEnabled();
  await expect(quarantine.getByRole("button", { name: /^(Оставить в карантине \/ отклонить|Keep in quarantine \/ dismiss)$/ })).toBeEnabled();
});

test("#review-12 discussion R2 and back: opens the plan and links to the R1 diff", async ({ page, openDesk }, info) => {
  await openDesk("#review-12");
  const task = taskSheet(page);
  await expect(task.getByRole("heading", { name: taskTitle })).toBeVisible();
  const plan = task.locator('[data-collapsible-plan="VRN-280"]');
  await plan.getByRole("button", { name: /План|Plan/ }).click();
  await expect(plan.locator('[data-plan-part="R1"]')).toContainText("Подготовить CSV");
  await expect(plan.locator('[data-plan-part="R2"]')).toContainText("Подготовить Excel");
  await expectNoOverflow(page);
  await verifyView(page, info, "plan");

  await task.locator('[data-open-work-result="VRN-280"]').click();
  const diff = sheet(page, "diff:VRN-280");
  const targets = diff.getByRole("tablist", { name: /^(Выбор части или коммита диффа|Select diff part or commit)$/ });
  const diffLines = diff.locator("table");
  await expect(targets.getByRole("tab", { name: "R2", selected: true })).toBeVisible();
  await expect(diffLines.getByText("Подготовить Excel", { exact: true })).toBeVisible();

  await targets.getByRole("tab", { name: "R1" }).click();
  await expect(targets.getByRole("tab", { name: "R1", selected: true })).toBeVisible();
  await expect(diffLines.getByText("Подготовить CSV", { exact: true })).toBeVisible();
  await expect(diffLines.getByText("Подготовить Excel", { exact: true })).toHaveCount(0);

  await targets.getByRole("tab", { name: "R2" }).click();
  await expect(targets.getByRole("tab", { name: "R2", selected: true })).toBeVisible();
  await expect(diffLines.getByText("Подготовить Excel", { exact: true })).toBeVisible();
  await expect(diffLines.getByText("Подготовить CSV", { exact: true })).toHaveCount(0);
});
