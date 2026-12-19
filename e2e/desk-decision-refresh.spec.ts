import { expect, type Page } from "@playwright/test";
import { cloneFixtureState, taskTitle, test as fixture } from "./fixture";

const origin = "https://desk.test";
const actionURL = origin + "/api/action";
const conflict = "Карточка изменилась. Обновите страницу и проверьте новую версию.";

// Keep openDesk's context-wide deny-by-default routing. Use a separate tab
// because Chrome logs the deliberately injected HTTP 409 as a console error.
const test = fixture.extend<{ decisionPage: Page }>({
  decisionPage: async ({ context, openDesk: _openDesk }, use) => {
    const page = await context.newPage();
    await page.clock.setFixedTime(new Date("2026-03-15T09:00:00Z"));
    await page.addInitScript(() => {
      Object.defineProperty(window, "EventSource", {
        value: class {
          onopen?: () => void;
          constructor() {
            // Connected, but no SSE updates or background fallback polling.
            queueMicrotask(() => this.onopen?.());
          }
          addEventListener() {}
          removeEventListener() {}
          close() {}
        },
      });
    });
    const errors: string[] = [];
    page.on("pageerror", (error) => errors.push(error.message));
    page.on("console", (message) => {
      if (message.type() !== "error") return;
      if (message.location().url === actionURL &&
          message.text().startsWith("Failed to load resource: the server responded with a status of 409")) return;
      errors.push(message.text());
    });
    await use(page);
    await page.close();
    expect(errors).toEqual([]);
  },
});

type Approval = { Action: string; ID: number; Rev: number; command_id: string };

for (const changed of [false, true]) {
  const title = changed
    ? "Desk stops after a conflict when the reviewed task changed"
    : "Desk retries one approval click once when only the Desk revision changed";

  test(title, async ({ decisionPage: page }, info) => {
    const state = cloneFixtureState();
    state.data.letters = [];
    const task = state.data.tasks[0];
    const review = task.history.find((entry) => entry.id === 12)!;
    const posts: Approval[] = [];
    const reads: number[] = [];
    const nextTitle = "Экспорт отчётов с новыми требованиями";
    await page.route(origin + "/api/state", (route) => {
      reads.push(state.data.rev);
      return route.fulfill({ json: state });
    });
    await page.route(actionURL, (route) => {
      const request = route.request();
      expect(request.method()).toBe("POST");
      posts.push(request.postDataJSON());
      if (posts.length === 1) {
        state.data.rev = 17;
        if (changed) task.title = nextTitle;
        return route.fulfill({ status: 409, json: { detail: conflict } });
      }
      expect(changed).toBe(false);
      expect(posts).toHaveLength(2);
      expect(reads).toContain(17);
      review.decision = "approve";
      task.parts[1].state = "accepted";
      task.state = "evidence_complete";
      state.data.rev = 18;
      return route.fulfill({ json: { rev: 18, task: task.id, request: review.id } });
    });

    await page.goto(origin + "/#review-12");
    const sheet = page.locator('[data-sheet-id="entity:VRN-280"]');
    const approve = sheet.getByRole("button", { name: /^(Принять|Accept) R2/ });
    await expect(sheet.getByRole("heading", { name: taskTitle, exact: true })).toBeVisible();
    await approve.click();

    const warning = page.locator('[data-sonner-toast][data-type="warning"]');
    const success = page.locator('[data-sonner-toast][data-type="success"]');
    if (changed) {
      await expect(warning).toContainText("Карточка изменилась");
      await expect(sheet.getByRole("heading", { name: nextTitle })).toBeVisible();
      await expect(approve).toBeEnabled();
      await expect(success).toHaveCount(0);
    } else {
      await expect(success).toContainText("Подтверждено в vrn-desk");
      await expect(warning).toHaveCount(0);
      await expect(approve).toHaveCount(0);
      expect(reads).toContain(18);
    }
    expect(posts).toHaveLength(changed ? 1 : 2);
    expect(posts[0]).toMatchObject({ Action: "approve", ID: 12, Rev: 12, command_id: expect.any(String) });
    expect(posts[0].command_id).toBeTruthy();
    if (!changed) {
      expect(posts[1]).toEqual({ ...posts[0], Rev: 17, command_id: expect.any(String) });
      expect(posts[1].command_id).toBeTruthy();
      expect(posts[1].command_id).not.toBe(posts[0].command_id);
    }
    await expect.poll(() => page.evaluate(() =>
      document.documentElement.scrollWidth - window.innerWidth,
    )).toBeLessThanOrEqual(0);
    // Let the sliding sheet finish its requestAnimationFrame transition.
    await page.waitForTimeout(1000);
    const path = info.outputPath(changed ? "changed.png" : "approved.png");
    await page.screenshot({ path, animations: "disabled" });
    await info.attach("decision", { path, contentType: "image/png" });
  });
}
