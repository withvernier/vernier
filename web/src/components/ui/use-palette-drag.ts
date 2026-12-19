import * as React from "react";

type Point = { x: number; y: number };

export function usePaletteDrag() {
  const panelRef = React.useRef<HTMLDivElement>(null);
  const position = React.useRef<Point>({ x: 0, y: 0 });
  const drag = React.useRef<{ id: number; pointer: Point; origin: Point } | null>(null);

  const setPosition = React.useCallback((next: Point) => {
    const panel = panelRef.current;
    if (!panel) return;
    const rect = panel.getBoundingClientRect();
    const margin = 8;
    const originX = rect.left - position.current.x;
    const originY = rect.top - position.current.y;
    const clamp = (value: number, min: number, max: number) => Math.min(Math.max(value, min), Math.max(min, max));
    const x = clamp(next.x, margin - originX, window.innerWidth - rect.width - margin - originX);
    const y = clamp(next.y, margin - originY, window.innerHeight - rect.height - margin - originY);
    if (x === position.current.x && y === position.current.y) return;
    position.current = { x, y };
    // Update before the next pointer event or ResizeObserver callback reads the rect.
    panel.style.translate = `${x}px ${y}px`;
  }, []);

  React.useEffect(() => {
    const panel = panelRef.current;
    if (!panel) return;
    const keepVisible = () => setPosition(position.current);
    const observer = new ResizeObserver(keepVisible);
    observer.observe(panel);
    window.addEventListener("resize", keepVisible);
    return () => {
      observer.disconnect();
      window.removeEventListener("resize", keepVisible);
    };
  }, [setPosition]);

  function onPointerDown(event: React.PointerEvent<HTMLElement>) {
    if (!event.isPrimary || event.button !== 0 || drag.current) return;
    event.preventDefault();
    event.currentTarget.setPointerCapture(event.pointerId);
    drag.current = {
      id: event.pointerId,
      pointer: { x: event.clientX, y: event.clientY },
      origin: position.current,
    };
  }

  function onPointerMove(event: React.PointerEvent<HTMLElement>) {
    const start = drag.current;
    if (start?.id !== event.pointerId) return;
    setPosition({
      x: start.origin.x + event.clientX - start.pointer.x,
      y: start.origin.y + event.clientY - start.pointer.y,
    });
  }

  function endDrag(event: React.PointerEvent<HTMLElement>) {
    if (drag.current?.id === event.pointerId) drag.current = null;
  }

  return {
    panelRef,
    handle: {
      onPointerDown, onPointerMove,
      onPointerUp: endDrag, onPointerCancel: endDrag, onLostPointerCapture: endDrag,
    },
  };
}
