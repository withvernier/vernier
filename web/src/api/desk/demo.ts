import type { MockInboxItem } from "@/data/mock-desk-types";
import type { DeskInboxItem } from "./types";

export function buildInitialDemoItems(rawItems: MockInboxItem[]): DeskInboxItem[] {
  return rawItems.map((item, idx) => ({
    ...item,
    threadLetters:
      idx === 0
        ? [
            {
              id: 101,
              parent: null,
              sender: "Вы",
              title: item.title,
              body: "Давай перепишем UI с нуля на **coss ui (Base UI)**, добавим **Dice UI** (`SelectionToolbar`, `ActionBar`, `Timeline`) и подключим **Orval** к нашему OpenAPI 3.1.",
              createdAt: new Date(Date.now() - 25 * 60_000).toISOString(),
              timeLabel: "25м",
              status: "accepted",
            },
            {
              id: 102,
              parent: 101,
              sender: "Агент · web-redesign",
              title: item.title,
              body: "Выгрузил **4 198 строк OpenAPI 3.1** напрямую из Huma v2, сгенерировал 151 TypeScript-модель и все TanStack Query хуки.",
              createdAt: new Date(Date.now() - 18 * 60_000).toISOString(),
              timeLabel: "18м",
              status: "open",
              criterion: { part: "R1", version: 1, status: "current" },
            },
            {
              id: 103,
              parent: 102,
              sender: "Вы",
              title: item.title,
              body: "Выглядит отлично! Добавь `SelectionToolbar` для замечаний по тексту и продумай спокойный color-coding `L1–L4`.",
              createdAt: new Date(Date.now() - 8 * 60_000).toISOString(),
              timeLabel: "8м",
              status: "open",
            },
            {
              id: 104,
              parent: 103,
              sender: "Агент · web-redesign",
              title: item.title,
              body: "Готово — добавил `SelectionToolbar`, OKLCH color-coding (`L1` Sky / `L2` Violet / `L3` Amber / `L4` Emerald), `CopyChip`, `Сводку дня`, `Задачи` и вложенные треды.",
              createdAt: new Date(Date.now() - 2 * 60_000).toISOString(),
              timeLabel: "2м",
              status: "open",
              criterion: { part: "R1", version: 2, status: "current" },
            },
          ]
        : item.messages.map((m, i) => ({
            id: (idx + 2) * 100 + i + 1,
            parent: i > 0 ? (idx + 2) * 100 + i : null,
            sender: m.author,
            senderKind:
              m.role === "external_ai"
                ? "external_ai"
                : m.role === "agent"
                  ? "agent"
                  : m.role === "human"
                    ? "human"
                    : "unknown",
            channelLabel: m.channelLabel,
            fluffNote: m.fluffNote,
            discrepancy: m.discrepancy,
            title: item.title,
            body: m.text,
            createdAt: new Date().toISOString(),
            timeLabel: m.time,
            status: item.status,
            obsolete: m.obsolete,
          })),
  }));
}
