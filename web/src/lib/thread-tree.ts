export interface LetterDiscrepancy {
  summary: string;
  codeRef?: string;
  targetKind: "diff" | "doc" | "entity" | "spec";
  targetId: string;
  targetLabel: string;
}

export interface DeskThreadLetter {
  id: number;
  parent: number | null;
  sender: string;
  senderKind?: "human" | "agent" | "external_ai" | "system" | "unknown";
  channelLabel?: string;
  fluffNote?: string;
  discrepancy?: LetterDiscrepancy;
  title: string;
  body: string;
  createdAt: string;
  timeLabel: string;
  status: string;
  private?: boolean;
  imported?: boolean;
  obsolete?: boolean;
  provenance?: {
    channel?: string | null;
    sender_kind?: string | null;
    integrity?: string | null;
    confidentiality?: string | null;
  } | null;
  suggestedTaskId?: string;
  auditFindings?: string[];
  quarantined?: boolean;
  options?: string[] | null;
  answer?: string | null;
  criterion?: {
    part: string;
    version: number;
    status: "current" | "changed";
  } | null;
}

export interface ThreadTreeRow {
  letter: DeskThreadLetter;
  depth: number;
  replies: number;
}

/**
 * Builds either a chronological flat list or a parent->child nested tree
 * with collapsible sub-branches (ported from legacy web/src/thread.tsx).
 */
export function buildThreadTree(
  letters: DeskThreadLetter[],
  flat = false,
  collapsed: Set<number> = new Set(),
): ThreadTreeRow[] {
  if (flat) {
    return letters.map((letter) => ({ letter, depth: 0, replies: 0 }));
  }

  const ids = new Set(letters.map((m) => m.id));
  const children = new Map<number, DeskThreadLetter[]>();
  const roots: DeskThreadLetter[] = [];

  for (const m of letters) {
    if (!m.parent || !ids.has(m.parent)) {
      roots.push(m);
    } else {
      const list = children.get(m.parent) ?? [];
      list.push(m);
      children.set(m.parent, list);
    }
  }

  const seen = new Set<number>();
  const rows: ThreadTreeRow[] = [];
  const stack: { letter: DeskThreadLetter; depth: number; hidden: boolean }[] =
    [];

  for (const root of [...roots, ...letters]) {
    if (seen.has(root.id)) continue;
    stack.push({ letter: root, depth: 0, hidden: false });
    while (stack.length > 0) {
      const node = stack.pop()!;
      if (seen.has(node.letter.id)) continue;
      seen.add(node.letter.id);
      const kids = children.get(node.letter.id) ?? [];
      if (!node.hidden) {
        rows.push({
          letter: node.letter,
          depth: Math.min(node.depth, 4),
          replies: kids.length,
        });
      }
      for (let i = kids.length - 1; i >= 0; i--) {
        stack.push({
          letter: kids[i],
          depth: node.depth + 1,
          hidden: node.hidden || collapsed.has(node.letter.id),
        });
      }
    }
  }

  return rows;
}

export function threadParticipants(letters: DeskThreadLetter[]): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const l of letters) {
    if (l.private) continue;
    const name = l.sender?.trim() || "Vernier";
    if (!seen.has(name)) {
      seen.add(name);
      out.push(name);
    }
  }
  return out;
}

export function defaultReplyTarget(
  letters: DeskThreadLetter[],
): DeskThreadLetter | undefined {
  return (
    [...letters].reverse().find((l) => l.sender !== "Вы") ?? letters.at(-1)
  );
}

const AVATAR_TONES = [
  "bg-l1-bg text-l1-fg border-l1-border",
  "bg-l2-bg text-l2-fg border-l2-border",
  "bg-l3-bg text-l3-fg border-l3-border",
  "bg-l4-bg text-l4-fg border-l4-border",
  "bg-info-bg text-info-fg border-info-border",
];

export function avatarToneClass(sender: string): string {
  if (sender === "Вы") {
    return "border-foreground/22 bg-surface-subtle text-foreground";
  }
  let hash = 0;
  for (const c of sender) {
    hash = (Math.imul(hash, 31) + c.charCodeAt(0)) >>> 0;
  }
  return AVATAR_TONES[hash % AVATAR_TONES.length];
}

export function avatarInitial(sender: string): string {
  const clean = sender.replace(/^Агент\s*·\s*/i, "").trim();
  return (clean[0] || "C").toUpperCase();
}

export function formatQuoteMarkdown(sender: string, body: string): string {
  const author = sender.trim() || "Участник";
  const lines = body
    .replace(/\r\n/g, "\n")
    .trim()
    .split("\n")
    .slice(0, 6)
    .map((line) => (line ? `> ${line}` : ">"))
    .join("\n");
  return `> **${author}:**\n${lines}\n\n`;
}

export function pluralMessages(n: number): string {
  const mod10 = n % 10;
  const mod100 = n % 100;
  if (mod10 === 1 && mod100 !== 11) return `${n} сообщение`;
  if (mod10 >= 2 && mod10 <= 4 && (mod100 < 12 || mod100 > 14)) {
    return `${n} сообщения`;
  }
  return `${n} сообщений`;
}

const LEGACY_SYSTEM_CLOSE_BODY_RE =
  /^(?:Задача закрыта оператором(?:[ \t]+со статусом[ \t]+«отменена»|[ \t]+как дубликат(?:[ \t]+[A-Z]+-\d+)?)|Task closed by operator(?:[ \t]+(?:with status[ \t]+(?:«cancelled»|"cancelled")|as[ \t]+(?:cancelled|duplicate(?:[ \t]+[A-Z]+-\d+)?)))?)\.(?:\n\n(?:Причина|Reason):[ \t]*(\S[\s\S]*))?$/;

export type SystemCloseNoticeMatch =
  { matched: true; reason?: string } | { matched: false };

/**
 * Matches a complete system close notice body (exact close sentence with an
 * optional separate Причина/Reason paragraph) and extracts its reason if present.
 */
export function matchSystemCloseNoticeBody(
  body: string,
): SystemCloseNoticeMatch {
  const normalized = body.replace(/\r\n/g, "\n").trim();
  const match = LEGACY_SYSTEM_CLOSE_BODY_RE.exec(normalized);
  if (!match) {
    return { matched: false };
  }
  return {
    matched: true,
    reason: match[1]?.trim() || undefined,
  };
}

export type SystemThreadMessageInput = Pick<
  DeskThreadLetter,
  "sender" | "senderKind" | "body"
> & {
  channelLabel?: string;
  kind?: string;
  provenance?: DeskThreadLetter["provenance"];
};

/**
 * Reports whether a thread message is an internal system notice rather than a
 * human, agent, or external message.
 */
export function isSystemThreadMessage(
  letter: SystemThreadMessageInput,
): boolean {
  const senderKind = (letter.senderKind ?? "").trim().toLowerCase();
  const provSenderKind = (letter.provenance?.sender_kind ?? "")
    .trim()
    .toLowerCase();
  const provChannel = (letter.provenance?.channel ?? "").trim().toLowerCase();
  const provIntegrity = (letter.provenance?.integrity ?? "")
    .trim()
    .toLowerCase();
  const channelLabel = (letter.channelLabel ?? "").trim().toLowerCase();
  const kind = (letter.kind ?? "").trim().toLowerCase();
  const sender = letter.sender.trim().toLowerCase();

  if (
    senderKind === "system" ||
    provSenderKind === "system" ||
    kind === "system_close" ||
    channelLabel === "system" ||
    provChannel === "system"
  ) {
    return true;
  }

  if (
    senderKind === "external_ai" ||
    senderKind.startsWith("external_") ||
    provSenderKind.startsWith("external_") ||
    provIntegrity === "untrusted"
  ) {
    return false;
  }

  if (sender === "система") {
    return true;
  }

  if (senderKind || provSenderKind) {
    return false;
  }

  if (
    channelLabel.startsWith("external_") ||
    channelLabel.startsWith("внешний") ||
    (provChannel && provChannel !== "local")
  ) {
    return false;
  }

  return matchSystemCloseNoticeBody(letter.body).matched;
}
