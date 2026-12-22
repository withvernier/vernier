import { expect } from "@playwright/test";
import { createHash } from "node:crypto";
import { cloneFixtureState, routeFixtureState, test } from "./fixture";

const origin = "https://desk.test";

test("task links open a pinned file and a private attachment in the deck", async ({ page, openDesk }, info) => {
  const state = cloneFixtureState();
  const task = state.data.tasks[0];
  const body = "Line 1\nSelected source line\nLine 3";
  const blobs = new Map<string, Buffer>();
  const blob = (value: string) => {
    const bytes = Buffer.from(value);
    const digest = createHash("sha256").update(bytes).digest("hex");
    blobs.set(digest, bytes);
    return digest;
  };
  const attached = "Actual attachment body";
  const attachmentId = blob(JSON.stringify({
    kind: "vrn-file-v1", name: "notes.txt", type: "text/plain", size: attached.length, chunks: [blob(attached)],
  }));
  const links = `[Строка исходника](reports/excel.txt#L2)\n\n[Вложение](#vrn-file-${attachmentId})`;
  task.history.find(entry => entry.id === 12)!.body = links;
  task.parts.find(part => part.request === 12)!.body = links;
  state.data.letters[0].body = links;
  await routeFixtureState(page, state);
  const fetched: string[] = [];
  await page.route(origin + "/api/git/file?**", route => {
    const params = new URL(route.request().url()).searchParams;
    expect(params.get("path")).toBe("reports/excel.txt");
    expect(params.get("repo")).toBe("fixture");
    const head = params.get("head")!;
    expect(head).toBe("c".repeat(40));
    fetched.push(head);
    return route.fulfill({ json: { path: "reports/excel.txt", head, text: body } });
  });
  await page.route(origin + "/api/blobs/**", route => {
    const id = new URL(route.request().url()).pathname.split("/").at(-1)!;
    const bytes = blobs.get(id);
    expect(bytes).toBeDefined();
    return route.fulfill({ json: { sha256: id, data_base64: bytes!.toString("base64"), size_bytes: bytes!.length } });
  });

  await openDesk("#review-12");
  const card = page.locator('[data-sheet-id="entity:VRN-280"]');
  const file = page.locator('[data-sheet-id^="file:git:"][data-focused="true"] [data-desk-file-sheet]');
  const attachment = page.locator('[data-sheet-id^="file:attachment:"][data-focused="true"] [data-desk-file-sheet]');
  await card.getByRole("button", { name: "Строка исходника" }).first().click();
  await expect(file.getByRole("heading", { name: "reports/excel.txt" })).toBeVisible();
  await expect(file.locator('[data-file-line="2"]')).toHaveText("Selected source line");
  await expect(page.locator('[data-sheet-id^="file:git:"]')).toHaveAttribute("data-focused", "true");
  expect(fetched).toHaveLength(1);
  await expect(file.getByRole("heading")).toBeInViewport();
  await page.screenshot({ path: info.outputPath("repository-file.png"), animations: "disabled" });
  await file.locator("[data-sheet-close]").click();
  await expect(file).toHaveCount(0);
  await expect(card).toHaveAttribute("data-focused", "true");

  await card.getByRole("button", { name: /^(Свойства задачи|Task properties)$/ }).click();
  await page.locator('[data-task-file-path="reports/excel.txt"]').click();
  await expect(file.getByRole("heading", { name: "reports/excel.txt" })).toBeVisible();
  await file.locator("[data-sheet-close]").click();
  await expect(card).toHaveAttribute("data-focused", "true");

  await card.getByRole("button", { name: "Вложение" }).first().click();
  await expect(attachment.getByRole("heading", { name: "notes.txt" })).toBeVisible();
  await expect(attachment).toContainText(attached);
  await expect(page.locator('[data-file-preview]')).toHaveCount(0);
  await attachment.locator("[data-sheet-close]").click();
  await expect(card).toHaveAttribute("data-focused", "true");
});

test("file sheet renders Markdown, highlights code and follows links in the same commit", async ({ page, openDesk }, info) => {
  const state = cloneFixtureState();
  const task = state.data.tasks[0];
  const attachmentText = "# Attached guide\n\n**Attached text**";
  const blob = (value: string) => {
    const bytes = Buffer.from(value);
    return { sha256: createHash("sha256").update(bytes).digest("hex"), data_base64: bytes.toString("base64"), size_bytes: bytes.length };
  };
  const chunk = blob(attachmentText);
  const manifest = blob(JSON.stringify({
    kind: "vrn-file-v1", name: "attached.md", type: "text/markdown", size: chunk.size_bytes, chunks: [chunk.sha256],
  }));
  const links = `[Руководство](reports/guide.md)\n\n[Вложение MD](#vrn-file-${manifest.sha256})`;
  task.history.find(entry => entry.id === 12)!.body = links;
  task.parts.find(part => part.request === 12)!.body = links;
  state.data.letters[0].body = links;
  await routeFixtureState(page, state);
  const head = "c".repeat(40);
  await page.route(origin + "/api/git/file?**", route => {
    const query = new URL(route.request().url()).searchParams;
    expect(query.get("head")).toBe(head);
    expect(query.get("repo")).toBe("fixture");
    const path = query.get("path")!;
    expect(["reports/guide.md", "src/main.go"]).toContain(path);
    const text = path.endsWith(".md")
      ? '# Project guide\n\n| Key | Value |\n|---|---|\n| One | Two |\n\n```go\nfunc example() {}\n```\n\n[Открыть Go](../src/main.go#L2)'
      : 'package main\nfunc main() { println("hello") }\n';
    return route.fulfill({ json: { path, head, text } });
  });
  await page.route(origin + "/api/blobs/**", route => {
    const id = route.request().url().split("/").at(-1);
    const data = [chunk, manifest].find(item => item.sha256 === id);
    expect(data).toBeDefined();
    return route.fulfill({ json: data });
  });
  await openDesk("#review-12");
  const card = page.locator('[data-sheet-id="entity:VRN-280"]');
  const fileByName = (name: string) => page.locator('[data-desk-file-sheet]').filter({
    has: page.getByRole("heading", { name, exact: true }),
  });
  const guide = fileByName("reports/guide.md");
  const code = fileByName("src/main.go");
  const attachment = fileByName("attached.md");
  await card.getByRole("button", { name: "Руководство" }).first().click();
  await expect(guide.getByRole("heading", { name: "Project guide" })).toBeVisible();
  await expect(guide.getByRole("table")).toContainText("Two");
  await expect(guide.locator('[data-file-code="go"] [data-code-token="keyword"]')).toHaveText("func");
  await guide.getByRole("button", { name: /^(Исходник|Source)$/ }).click();
  await expect(guide.locator('[data-file-markdown="source"]')).toContainText("# Project guide");
  await guide.getByRole("button", { name: /^(Просмотр|Preview)$/ }).click();
  await expect(guide.getByRole("heading", { name: "Project guide" })).toBeInViewport();
  await page.screenshot({ path: info.outputPath("markdown-preview.png"), animations: "disabled" });

  await guide.getByRole("button", { name: "Открыть Go" }).click();
  const line = code.locator('[data-file-line="2"]');
  await expect(line.locator('[data-code-token="keyword"]')).toHaveText("func");
  await expect(line.locator('[data-code-token="string"]')).toHaveText('"hello"');
  await code.locator("[data-sheet-close]").click();
  await expect(code).toHaveCount(0);
  await expect(guide.getByRole("heading", { name: "Project guide" })).toBeVisible();
  await guide.locator("[data-sheet-close]").click();
  await expect(guide).toHaveCount(0);

  await card.getByRole("button", { name: "Вложение MD" }).first().click();
  await expect(attachment.getByRole("heading", { name: "Attached guide" })).toBeVisible();
  await expect(attachment).toContainText("Attached text");
});
