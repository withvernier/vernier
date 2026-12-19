import { expect } from "@playwright/test";
import { createHash } from "node:crypto";
import { cloneFixtureState, test } from "./fixture";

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
  state.data.letters[0].body = links;
  await page.route(origin + "/api/state", route => route.fulfill({ json: state }));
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

  await card.getByRole("button", { name: "Свойства задачи" }).click();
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
