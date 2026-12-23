import type { DeskInboxItem } from "./types";

function nextDemoThreadLetterId(
  items: DeskInboxItem[],
  targetLetterId?: number,
): number {
  let maxId = 0;
  if (
    typeof targetLetterId === "number" &&
    Number.isFinite(targetLetterId) &&
    targetLetterId > maxId
  ) {
    maxId = Math.floor(targetLetterId);
  }
  for (const item of items) {
    const refLetterId = item.liveRef?.letterId;
    if (
      typeof refLetterId === "number" &&
      Number.isFinite(refLetterId) &&
      refLetterId > maxId
    ) {
      maxId = Math.floor(refLetterId);
    }
    for (const letter of item.threadLetters ?? []) {
      if (
        typeof letter.id === "number" &&
        Number.isFinite(letter.id) &&
        letter.id > maxId
      ) {
        maxId = Math.floor(letter.id);
      }
    }
  }
  return maxId + 1;
}

export function appendDemoThreadReply(
  items: DeskInboxItem[],
  matches: (item: DeskInboxItem) => boolean,
  title: string,
  text: string,
  targetLetterId?: number,
): DeskInboxItem[] {
  let nextId = nextDemoThreadLetterId(items, targetLetterId);
  return items.map((x) =>
    matches(x)
      ? {
          ...x,
          threadLetters: [
            ...(x.threadLetters ?? []),
            {
              id: nextId++,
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
