import * as React from "react";

export interface WaitAge {
  label: string;
  urgent: boolean;
}

export function formatWaitAge(iso?: string): WaitAge | null {
  if (!iso) return null;
  const parsed = Date.parse(iso);
  if (!Number.isFinite(parsed)) return null;
  const hours = Math.max(0, Math.floor((Date.now() - parsed) / 3_600_000));
  if (hours < 1) return { label: "Ждёт < 1ч", urgent: false };
  if (hours < 24) return { label: `Ждёт ${hours}ч`, urgent: false };
  const days = Math.floor(hours / 24);
  return { label: `Ждёт ${days}д`, urgent: true };
}

export function highlightMatch(text: string, query?: string): React.ReactNode {
  const q = query?.trim().toLowerCase();
  if (!q) return text;
  const lower = text.toLowerCase();
  let start = lower.indexOf(q);
  if (start < 0) return text;

  const out: React.ReactNode[] = [];
  let cursor = 0;
  let k = 0;
  while (start >= 0) {
    if (start > cursor) {
      out.push(React.createElement(React.Fragment, { key: k++ }, text.slice(cursor, start)));
    }
    out.push(
      React.createElement(
        "mark",
        {
          key: k++,
          className:
            "rounded-[3px] bg-warning-bg px-0.5 text-foreground ring-1 ring-warning-border/60",
        },
        text.slice(start, start + q.length),
      ),
    );
    cursor = start + q.length;
    start = lower.indexOf(q, cursor);
  }
  if (cursor < text.length) {
    out.push(React.createElement(React.Fragment, { key: k++ }, text.slice(cursor)));
  }
  return React.createElement(React.Fragment, null, ...out);
}

const DRAFT_KEY_PREFIX = "vrn-next-ui-drafts:";

export function loadReplyDrafts(project: string): Record<string, string> {
  try {
    const raw = sessionStorage.getItem(DRAFT_KEY_PREFIX + (project || "default"));
    if (!raw) return {};
    const parsed = JSON.parse(raw) as unknown;
    return parsed && typeof parsed === "object" ? (parsed as Record<string, string>) : {};
  } catch {
    return {};
  }
}

export function saveReplyDrafts(project: string, drafts: Record<string, string>) {
  try {
    const clean: Record<string, string> = {};
    for (const [k, v] of Object.entries(drafts)) {
      if (v.trim()) clean[k] = v;
    }
    const key = DRAFT_KEY_PREFIX + (project || "default");
    if (Object.keys(clean).length === 0) {
      sessionStorage.removeItem(key);
    } else {
      sessionStorage.setItem(key, JSON.stringify(clean));
    }
  } catch {
    // Ignore storage restrictions
  }
}
