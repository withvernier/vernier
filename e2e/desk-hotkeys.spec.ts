import { expect, type Page, type TestInfo } from "@playwright/test";
import { taskTitle, test } from "./fixture";

async function capture(page: Page, info: TestInfo, name: string) {
  await expect.poll(() => page.evaluate(() =>
    document.documentElement.scrollWidth - window.innerWidth,
  )).toBeLessThanOrEqual(0);
  // Sliding Desk animates the track with requestAnimationFrame, outside CSS.
  await page.waitForTimeout(1000);
  const path = info.outputPath(name + ".png");
  await page.screenshot({ path, animations: "disabled" });
  await info.attach(name, {
    path,
    contentType: "image/png",
  });
}

test("Desk routes keyboard commands to the active layer once", async ({ page, openDesk }, info) => {
  await page.route("https://desk.test/api/search/universal", (route) =>
    route.fulfill({ json: { query: route.request().postDataJSON().query, status: "ok", hits: [], total: 0 } }),
  );
  await openDesk("#task-280");
  const task = page.locator('[data-sheet-id="entity:VRN-280"]');
  const graph = page.locator('[data-desk-overlay="graph"]');
  const search = page.locator('[data-desk-overlay="search"]');
  const expose = page.locator('[data-desk-overlay="expose"]');
  const dialog = page.locator('[data-slot="dialog-content"]');
  await expect(task).toHaveAttribute("data-focused", "true");
  await expect(task.getByRole("heading", { name: taskTitle })).toBeInViewport();
  await capture(page, info, "desk");

  await page.keyboard.press("Shift+Slash");
  await expect(dialog).toBeVisible();
  await page.keyboard.press("g");
  await page.keyboard.press("Control+k");
  await expect(graph).toHaveCount(0);
  await expect(search).toHaveCount(0);
  await page.keyboard.press("Escape");
  await expect(dialog).toHaveCount(0);

  await page.keyboard.press("Meta+k");
  const input = search.locator("input").first();
  await expect(input).toBeFocused();
  await page.keyboard.type("gocj");
  await expect(input).toHaveValue("gocj");
  await expect(graph).toHaveCount(0);
  await page.keyboard.press("Escape");
  await expect(search).toHaveCount(0);
  await page.keyboard.press("Control+k");
  await expect(input).toBeFocused();
  await page.keyboard.press("Control+k");
  await expect(search).toHaveCount(0);

  // The physical KeyG produces п on a Russian keyboard.
  await page.locator("body").dispatchEvent("keydown", { key: "п", code: "KeyG" });
  const waves = graph.locator('[data-graph-mode-tab="waves"]');
  await expect(waves).toHaveAttribute("aria-selected", "false");
  await page.keyboard.press("v");
  await expect(waves).toHaveAttribute("aria-selected", "true");
  await capture(page, info, "graph");
  await page.keyboard.press("c");
  await expect(dialog).toHaveCount(0);
  await page.keyboard.press("g");
  await expect(graph).toHaveCount(0);
  await page.keyboard.press("g");
  await expect(waves).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(graph).toHaveCount(0);

  await page.keyboard.press("o");
  await expect(expose).toBeVisible();
  await page.keyboard.press("j");
  await expect(expose).toBeVisible();
  await page.keyboard.press("1");
  await expect(expose).toHaveCount(0);
});

test("Desk search shows starter options and moves without losing the selected filter", async ({ page, openDesk }, info) => {
  await openDesk("#task-280");
  await page.keyboard.press("Control+k");
  const palette = page.locator('[data-slot="command-palette"]');
  const input = palette.getByRole("combobox");
  const list = palette.getByRole("listbox");
  const filter = (name: string) => palette.locator(`[data-search-filter="${name}"]`);
  await expect(input).toHaveValue("");
  await expect(list.locator('[data-search-kind="task"]').first()).toBeVisible();
  await expect(list.locator('[data-search-kind="command"]').first()).toBeVisible();
  await expect(filter("all")).toHaveAttribute("aria-pressed", "true");
  await capture(page, info, "initial-options");

  const handle = (await palette.locator("[data-search-drag-handle]").boundingBox())!;
  const before = (await palette.boundingBox())!;
  const x = handle.x + handle.width / 2;
  const y = handle.y + handle.height / 2;
  await page.mouse.move(x, y);
  await page.mouse.down();
  await page.mouse.move(x + 40, y + 64, { steps: 6 });
  await page.mouse.up();
  const after = (await palette.boundingBox())!;
  expect(after.y - before.y).toBeGreaterThan(50);
  expect(after.x).toBeGreaterThanOrEqual(7);
  expect(after.x + after.width).toBeLessThanOrEqual(page.viewportSize()!.width - 7);
  await filter("tasks").click();
  await expect(filter("tasks")).toHaveAttribute("aria-pressed", "true");
  await expect(input).toBeFocused();
  await expect(list.locator('[data-search-kind="command"]')).toHaveCount(0);
  await expect(list.locator('[data-search-kind="task"]').first()).toBeVisible();
  expect(Math.abs((await palette.boundingBox())!.y - after.y)).toBeLessThan(2);

  await input.fill(">");
  await expect(filter("commands")).toHaveAttribute("aria-pressed", "true");
  await expect(list.locator('[data-search-kind="command"]').first()).toBeVisible();
  await filter("all").click();
  await expect(input).toHaveValue("");
  await expect(list.locator('[data-search-kind="task"]').first()).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(palette).toHaveCount(0);
});

test("Desk search supports keyboard filters, previews and an unsent coordinator draft", async ({ page, openDesk }, info) => {
  await page.route("https://desk.test/api/search/universal", route =>
    route.fulfill({ json: { query: route.request().postDataJSON().query, status: "ok", hits: [], total: 0 } }),
  );
  await openDesk("#task-280");
  await page.keyboard.press("Meta+k");
  const palette = page.locator('[data-slot="command-palette"]');
  const input = palette.getByRole("combobox");
  const selected = palette.locator('[role="option"][aria-selected="true"]');
  const preview = palette.locator("[data-search-preview]");
  await expect(input).toBeFocused();
  await input.press("Tab");
  await expect(palette.locator('[data-search-filter="tasks"]')).toHaveAttribute("aria-pressed", "true");
  await expect(input).toBeFocused();
  await expect(selected).toHaveAttribute("data-search-kind", "task");
  if (page.viewportSize()!.width >= 900) {
    await expect(preview).toBeVisible();
    await expect(preview).toHaveAttribute("data-preview-kind", "task");
  }
  await input.press("Shift+Tab");
  await expect(input).toBeFocused();
  await input.fill("граф");
  await expect(selected).toHaveAttribute("data-search-kind", "command");
  await input.press("End");
  await expect(selected).toHaveAttribute("data-search-ask-coordinator", "true");
  await input.press("Home");
  await expect(selected).toHaveAttribute("data-search-kind", "command");
  await input.fill("#Экспорт");
  await expect(selected).toHaveAttribute("data-search-kind", "task");
  await capture(page, info, "preview-task");
  await input.press("ArrowUp");
  await expect(selected).toHaveAttribute("data-search-ask-coordinator", "true");
  await input.press("Enter");
  await expect(palette).toHaveCount(0);
  await expect(page.locator("textarea[data-agent-chat-input]")).toHaveValue("Экспорт");
});

test("Desk search preserves keyboard selection when higher-ranked server hits arrive", async ({ page, openDesk }) => {
  let release!: () => void;
  const ready = new Promise<void>(resolve => { release = resolve; });
  await page.route("https://desk.test/api/search/universal", async route => {
    await ready;
    const hit = { id: "doc:report", kind: "doc", title: "Отчёты", target_kind: "doc", target_id: "report", score: 10000 };
    await route.fulfill({ json: { query: "отчёт", status: "ok", hits: [hit], total: 1 } });
  });
  await openDesk("#task-280");
  await page.keyboard.press("Control+k");
  const input = page.getByRole("combobox").first();
  const list = page.locator('[data-slot="command-palette"] [role="listbox"]');
  const selected = list.locator('[aria-selected="true"]');
  await input.fill("отчёт");
  await expect(list.locator('[data-search-kind="task"]').nth(1)).toBeAttached();
  await input.press("ArrowDown");
  const active = await selected.getAttribute("data-search-item-id");
  expect(active).toBeTruthy();
  release();
  await expect(list.getByRole("option").first()).toHaveAttribute("data-search-kind", "doc");
  await expect(selected).toHaveAttribute("data-search-item-id", active!);
  await input.press("Enter");
  await expect(list).toHaveCount(0);
  await expect(page.locator('[data-sheet-id="entity:VRN-281"]')).toHaveAttribute("data-focused", "true");
});
