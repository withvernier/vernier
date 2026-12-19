import type { DeskInboxItem } from "./types";

export function appendDemoThreadReply(
  items: DeskInboxItem[],
  matches: (item: DeskInboxItem) => boolean,
  title: string,
  text: string,
  targetLetterId?: number,
): DeskInboxItem[] {
  const nextId = Date.now() % 100_000;
  return items.map((x) =>
    matches(x)
      ? {
          ...x,
          threadLetters: [
            ...(x.threadLetters ?? []),
            {
              id: nextId,
              parent:
                targetLetterId ??
                x.threadLetters?.[x.threadLetters.length - 1]?.id ??
                null,
              sender: "Вы",
              title,
              body: text,
              createdAt: new Date().toISOString(),
              timeLabel: "сейчас",
              status: "open",
            },
          ],
        }
      : x,
  );
}

export function buildDemoCreatedTask(
  title: string,
  body: string | undefined,
  existingCount: number,
): { created: DeskInboxItem; nextNum: number } {
  const nextNum = 282 + existingCount;
  const created: DeskInboxItem = {
    id: `demo-created-${Date.now()}`,
    task: `VRN-${nextNum}`,
    title,
    kind: "review",
    level: "L2",
    risk: "low",
    riskReason: "Новая задача (Demo)",
    unread: true,
    status: "pending",
    author: "Вы",
    time: "только что",
    summary: body || "Создана из интерфейса Vernier Desk.",
    body: [body || "Ожидает плана OpenSpec от агента."],
    messages: [],
    unblocks: [],
    paths: [],
    timeline: [
      { label: "Создана", time: "сейчас", state: "current" },
      { label: "План A2", time: "далее", state: "next" },
    ],
  };
  return { created, nextNum };
}
