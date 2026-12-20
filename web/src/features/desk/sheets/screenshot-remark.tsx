import * as React from "react";
import { Scan } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/input";
import { useLocale, useT } from "@/lib/i18n";
import type { ReviewArtifact } from "./review-artifacts-panel";
import { screenshotLabels } from "./screenshot-remark-labels";
import type { EntitySheetProps } from "./use-entity-sheet";

type Review = Pick<EntitySheetProps, "entity" | "isMutating" | "onAddTextRemark" | "onOpenReturnDialog">;
export const ScreenshotReview = React.createContext<Review | null>(null);

type Point = { x: number; y: number };
type Area = Point & { width: number; height: number };
const clamp = (v: number, min = 0, max = 100) => Math.min(max, Math.max(min, v));

export function relativePoint(rect: Pick<DOMRect, "left" | "top" | "width" | "height">, x: number, y: number): Point | null {
  if (!(rect.width > 0 && rect.height > 0)) return null;
  const percent = (ratio: number) => clamp(Math.round(ratio * 1000) / 10);
  return { x: percent((x - rect.left) / rect.width), y: percent((y - rect.top) / rect.height) };
}

export function selectionArea(a: Point, b: Point): Area | null {
  if (a.x === b.x || a.y === b.y) return null;
  return {
    x: Math.min(a.x, b.x), y: Math.min(a.y, b.y),
    width: Number(Math.abs(a.x - b.x).toFixed(1)), height: Number(Math.abs(a.y - b.y).toFixed(1)),
  };
}

export function moveSelection(area: Area | null, key: string, resize: boolean): Area | null {
  const dx = key === "ArrowRight" ? 1 : key === "ArrowLeft" ? -1 : 0;
  const dy = key === "ArrowDown" ? 1 : key === "ArrowUp" ? -1 : 0;
  if (!dx && !dy) return area;
  const { x, y, width, height } = area ?? { x: 40, y: 40, width: 20, height: 20 };
  return resize
    ? { x, y, width: clamp(width + dx, 1, 100 - x), height: clamp(height + dy, 1, 100 - y) }
    : { x: clamp(x + dx, 0, 100 - width), y: clamp(y + dy, 0, 100 - height), width, height };
}

// A historical screenshot can match its own review in the gallery. Only the live
// request can establish the identity and tree for a new return draft.
export function currentScreenshot(review: Review | null, shot: ReviewArtifact): review is Review {
  if (!review) return false;
  const { entity: e } = review;
  const ref = e.liveRef;
  const inbox = e.inboxItem;
  if (!e.isPending || e.closedStatus || e.supersededBy || e.quarantined || !ref?.requestId ||
      inbox?.kind !== "review" || inbox.status !== "pending" || !ref.partKey ||
      shot.kind !== "screenshot" || shot.task_key !== inbox.task || shot.part_key !== ref.partKey ||
      shot.request_id !== ref.requestId || inbox.liveRef?.requestId !== ref.requestId ||
      !/^(?:[a-f0-9]{40}|[a-f0-9]{64})$/i.test(shot.tree_sha)) return false;
  const trees = ref.evidence?.map(item => item.tree_sha?.trim().toLowerCase()).filter(Boolean);
  return Boolean(trees?.length && trees.every(tree => tree === shot.tree_sha.toLowerCase()));
}

function coordinates(area: Area) {
  return [area.x, area.y, area.width, area.height].map(n => Number(n.toFixed(1)) + "%").join(", ");
}

export function prepareReturn(
  review: Review | null, shot: ReviewArtifact, area: Area | null, note: string, label: string,
) {
  if (!currentScreenshot(review, shot) || review.isMutating || !area || !note.trim()) return false;
  const anchor = [
    label, shot.task_key, shot.part_key, "request #" + shot.request_id,
    "xywh(" + coordinates(area) + ")", "tree " + shot.tree_sha,
  ].join(" · ");
  review.onAddTextRemark(anchor, note.trim());
  review.onOpenReturnDialog();
  return true;
}

type Pointer = React.PointerEvent<HTMLButtonElement>;
const point = (event: Pointer) => relativePoint(event.currentTarget.getBoundingClientRect(), event.clientX, event.clientY);

export function ScreenshotRemark({ artifact, heading, onClose, stale }: {
  artifact: ReviewArtifact; heading: string; onClose: () => void; stale: boolean;
}) {
  const review = React.useContext(ScreenshotReview);
  const [locale] = useLocale();
  const t = useT();
  const copy = screenshotLabels[locale];
  const [area, setArea] = React.useState<Area | null>(null);
  const [note, setNote] = React.useState("");
  const [loaded, setLoaded] = React.useState(false);
  const drag = React.useRef<{ point: Point; id: number } | null>(null);
  const hint = React.useId();
  if (stale || !currentScreenshot(review, artifact)) {
    return <img src={artifact.content_url} alt={heading} className="max-h-[72vh] w-full rounded-lg bg-black/5 object-contain" />;
  }
  function begin(event: Pointer) {
    const start = point(event);
    if (!start || !event.isPrimary || event.button !== 0) return;
    event.currentTarget.setPointerCapture(event.pointerId);
    drag.current = { point: start, id: event.pointerId };
    setArea(null);
  }
  function update(event: Pointer) {
    if (drag.current?.id !== event.pointerId) return;
    const end = point(event);
    if (end) setArea(selectionArea(drag.current.point, end));
  }
  const add = () => {
    const label = t("sheet.artifactsScreenshotNum", { id: artifact.id });
    if (loaded && !drag.current && prepareReturn(review, artifact, area, note, label)) onClose();
  };

  return (
    <div className="flex w-full flex-col items-center gap-2">
      <p className="flex items-center gap-1.5 text-xs text-foreground-secondary">
        <Scan className="size-4" aria-hidden="true" />{copy.select}
      </p>
      <button type="button" disabled={!loaded} aria-label={copy.select} aria-describedby={hint}
        className="relative block max-w-full touch-none cursor-crosshair overflow-hidden rounded-lg select-none focus-visible:outline-2 focus-visible:outline-offset-2"
        onPointerDown={begin} onPointerMove={update}
        onPointerUp={update}
        onLostPointerCapture={event => { if (drag.current?.id === event.pointerId) drag.current = null; }}
        onPointerCancel={event => { if (drag.current?.id === event.pointerId) setArea(null); }}
        onKeyDown={event => {
          if (!event.key.startsWith("Arrow")) return;
          event.preventDefault();
          setArea(moveSelection(area, event.key, event.shiftKey));
        }}>
        <img src={artifact.content_url} alt={heading} draggable={false} onLoad={() => setLoaded(true)}
          onError={() => setLoaded(false)} className="pointer-events-none block max-h-[52vh] max-w-full" />
        {area && (
          <span aria-hidden="true" className="pointer-events-none absolute border-2 border-surface bg-info-bg/40 ring-2 ring-info-fg"
            style={{ left: area.x + "%", top: area.y + "%", width: area.width + "%", height: area.height + "%" }} />
        )}
      </button>
      <div className="w-full max-w-2xl space-y-2">
        <p id={hint} className="text-center text-[11px] text-muted-foreground">{copy.keys}</p>
        <Textarea rows={2} className="min-h-14" aria-label={copy.note} placeholder={copy.note}
          value={note} onChange={event => setNote(event.target.value)} />
        <div className="flex flex-col items-start gap-2 sm:flex-row sm:items-center sm:justify-between">
          <output className="min-h-4 font-mono text-[11px] leading-4 text-muted-foreground">{area && coordinates(area)}</output>
          <Button type="button" size="sm" variant="primary" className="h-auto whitespace-normal py-1.5"
            disabled={!loaded || !area || !note.trim() || review.isMutating} onClick={add}>{copy.draft}</Button>
        </div>
      </div>
    </div>
  );
}
