import { Button } from "@/components/ui/button";
import { useAnnounce } from "@/components/ui/live-announcer";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { cn } from "@/lib/utils";
import { RotateCcw } from "lucide-react";
import type * as React from "react";
import { useCallback, useEffect, useRef, useState } from "react";

const DRAG_THRESHOLD_PX = 4;
const ANNOUNCE_INTERVAL_MS = 250;

export interface ResizeSeparatorProps {
  /** Accessible name describing the element being resized (e.g., "Resize Timestamp column"). */
  readonly label: string;
  /** Current width in pixels. */
  readonly value: number;
  /** Minimum allowed width in pixels. */
  readonly min: number;
  /** Maximum allowed width in pixels. */
  readonly max: number;
  /** Default width used by Home key and the Reset button. */
  readonly defaultValue?: number;
  /** Standard keyboard and single-pointer step in pixels. Defaults to 24. */
  readonly step?: number;
  /** Larger keyboard step when holding Shift. Defaults to 64. */
  readonly shiftStep?: number;
  /**
   * Which edge of the target pane this handle sits on:
   * - `"right"` (default): dragging right / ArrowRight widens; dragging left / ArrowLeft narrows.
   * - `"left"`: dragging left / ArrowLeft widens; dragging right / ArrowRight narrows (for right-docked sidebars).
   */
  readonly resizeEdge?: "right" | "left";
  /** Optional custom aria-valuetext; defaults to "<value> pixels". */
  readonly valueText?: string;
  /** Called whenever the width changes via drag, keyboard, or popover buttons. */
  readonly onChange: (nextValue: number) => void;
  /** Optional extra classes for the separator handle element. */
  readonly className?: string;
  /** Optional popover placement side. */
  readonly popoverSide?: React.ComponentProps<typeof PopoverContent>["side"];
  /** Optional popover alignment. */
  readonly popoverAlign?: React.ComponentProps<typeof PopoverContent>["align"];
}

function clamp(value: number, min: number, max: number): number {
  return Math.min(max, Math.max(min, Math.round(value)));
}

/**
 * Shared accessible vertical resize handle satisfying WCAG 2.2 SC 2.1.1 (Keyboard),
 * SC 2.5.7 (Dragging Movements), SC 2.4.7 (Focus Visible), SC 2.5.8 (Target Size),
 * and SC 4.1.2 (Name, Role, Value).
 *
 * Supports:
 * - Pointer drag with a 4px threshold so dragging never accidentally opens the popover.
 * - Keyboard ArrowLeft/ArrowRight (step), Shift+Arrow (shiftStep), Home (reset), End (max).
 * - Click-opened single-pointer popover with Narrower, Wider, and Reset controls.
 * - Throttled live-region announcements via `useAnnounce`.
 */
export function ResizeSeparator({
  label,
  value,
  min,
  max,
  defaultValue,
  step = 24,
  shiftStep = 64,
  resizeEdge = "right",
  valueText,
  onChange,
  className,
  popoverSide = "bottom",
  popoverAlign = "center",
}: ResizeSeparatorProps) {
  const { announce } = useAnnounce();
  const [popoverOpen, setPopoverOpen] = useState(false);

  const direction = resizeEdge === "left" ? -1 : 1;
  const resetTarget = clamp(defaultValue ?? min, min, max);
  const roundedValue = clamp(value, min, max);
  const resolvedValueText = valueText ?? `${roundedValue} pixels`;

  const dragStateRef = useRef<{
    active: boolean;
    pointerId: number | null;
    startX: number;
    startValue: number;
    hasDragged: boolean;
    lastValue: number;
  }>({
    active: false,
    pointerId: null,
    startX: 0,
    startValue: roundedValue,
    hasDragged: false,
    lastValue: roundedValue,
  });

  const suppressNextOpenRef = useRef(false);
  const suppressResetTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    return () => {
      if (suppressResetTimerRef.current !== null) {
        clearTimeout(suppressResetTimerRef.current);
      }
    };
  }, []);

  const announceWidth = useCallback(
    (nextWidth: number, force = false) => {
      announce(`${label}: ${nextWidth} pixels`, {
        politeness: "polite",
        throttleKey: `resize-${label}`,
        minIntervalMs: ANNOUNCE_INTERVAL_MS,
        force,
      });
    },
    [announce, label],
  );

  const commitWidth = useCallback(
    (nextRaw: number, forceAnnounce = false) => {
      const next = clamp(nextRaw, min, max);
      if (next !== roundedValue) {
        onChange(next);
        announceWidth(next, forceAnnounce);
      }
      return next;
    },
    [announceWidth, max, min, onChange, roundedValue],
  );

  const handleOpenChange = useCallback((nextOpen: boolean) => {
    if (nextOpen && suppressNextOpenRef.current) {
      suppressNextOpenRef.current = false;
      if (suppressResetTimerRef.current !== null) {
        clearTimeout(suppressResetTimerRef.current);
        suppressResetTimerRef.current = null;
      }
      return;
    }
    setPopoverOpen(nextOpen);
  }, []);

  const handlePointerDown = useCallback(
    (e: React.PointerEvent<HTMLDivElement>) => {
      if (e.button !== 0) {
        return;
      }
      e.stopPropagation();

      dragStateRef.current = {
        active: true,
        pointerId: e.pointerId,
        startX: e.clientX,
        startValue: roundedValue,
        hasDragged: false,
        lastValue: roundedValue,
      };

      e.currentTarget.setPointerCapture?.(e.pointerId);
    },
    [roundedValue],
  );

  const handlePointerMove = useCallback(
    (e: React.PointerEvent<HTMLDivElement>) => {
      const drag = dragStateRef.current;
      if (!drag.active) {
        return;
      }

      const deltaX = e.clientX - drag.startX;
      if (!drag.hasDragged && Math.abs(deltaX) >= DRAG_THRESHOLD_PX) {
        drag.hasDragged = true;
        setPopoverOpen(false);
      }

      if (drag.hasDragged) {
        const next = clamp(drag.startValue + deltaX * direction, min, max);
        if (next !== drag.lastValue) {
          drag.lastValue = next;
          onChange(next);
          announceWidth(next, false);
        }
      }
    },
    [announceWidth, direction, max, min, onChange],
  );

  const finishDrag = useCallback(
    (e: React.PointerEvent<HTMLDivElement>) => {
      const drag = dragStateRef.current;
      if (!drag.active) {
        return;
      }

      if (drag.pointerId !== null) {
        try {
          if (e.currentTarget.hasPointerCapture?.(drag.pointerId)) {
            e.currentTarget.releasePointerCapture?.(drag.pointerId);
          }
        } catch {
          // Ignore release errors when pointer capture was not active
        }
      }

      const didDrag = drag.hasDragged;
      const finalValue = drag.lastValue;
      const startValue = drag.startValue;

      drag.active = false;
      drag.pointerId = null;
      drag.hasDragged = false;

      if (didDrag) {
        suppressNextOpenRef.current = true;
        if (suppressResetTimerRef.current !== null) {
          clearTimeout(suppressResetTimerRef.current);
        }
        suppressResetTimerRef.current = setTimeout(() => {
          suppressNextOpenRef.current = false;
          suppressResetTimerRef.current = null;
        }, 0);

        if (finalValue !== startValue) {
          announceWidth(finalValue, true);
        }
      }
    },
    [announceWidth],
  );

  const handleKeyDown = useCallback(
    (e: React.KeyboardEvent<HTMLDivElement>) => {
      const increment = e.shiftKey ? shiftStep : step;

      switch (e.key) {
        case "ArrowLeft": {
          e.preventDefault();
          e.stopPropagation();
          commitWidth(roundedValue - increment * direction, false);
          break;
        }
        case "ArrowRight": {
          e.preventDefault();
          e.stopPropagation();
          commitWidth(roundedValue + increment * direction, false);
          break;
        }
        case "Home": {
          e.preventDefault();
          e.stopPropagation();
          commitWidth(resetTarget, true);
          break;
        }
        case "End": {
          e.preventDefault();
          e.stopPropagation();
          commitWidth(max, true);
          break;
        }
        default:
          break;
      }
    },
    [commitWidth, direction, max, resetTarget, roundedValue, shiftStep, step],
  );

  return (
    <Popover open={popoverOpen} onOpenChange={handleOpenChange}>
      <PopoverTrigger
        nativeButton={false}
        aria-label={label}
        render={
          <div
            role="separator"
            tabIndex={0}
            aria-orientation="vertical"
            aria-label={label}
            aria-valuemin={min}
            aria-valuemax={max}
            aria-valuenow={roundedValue}
            aria-valuetext={resolvedValueText}
            onPointerDown={handlePointerDown}
            onPointerMove={handlePointerMove}
            onPointerUp={finishDrag}
            onPointerCancel={finishDrag}
            onKeyDown={handleKeyDown}
            onClick={(e) => {
              e.stopPropagation();
            }}
            className={cn(
              "cursor-col-resize touch-none outline-none focus-visible:bg-primary focus-visible:ring-2 focus-visible:ring-ring/60 transition-colors",
              className,
            )}
          />
        }
      />
      <PopoverContent
        side={popoverSide}
        align={popoverAlign}
        className="w-56 p-3 gap-2.5"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex items-center justify-between gap-2">
          <span className="text-xs font-semibold text-text-primary truncate">{label}</span>
          <span className="text-xs font-mono text-text-secondary shrink-0">{roundedValue}px</span>
        </div>
        <div className="flex items-center gap-1.5">
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={roundedValue <= min}
            onClick={() => commitWidth(roundedValue - step, true)}
            className="flex-1 min-h-7 min-w-6 text-xs"
          >
            Narrower
          </Button>
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={roundedValue >= max}
            onClick={() => commitWidth(roundedValue + step, true)}
            className="flex-1 min-h-7 min-w-6 text-xs"
          >
            Wider
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            disabled={roundedValue === resetTarget}
            onClick={() => commitWidth(resetTarget, true)}
            aria-label={`Reset ${label}`}
            title={`Reset to ${resetTarget}px`}
            className="min-h-7 min-w-7 px-2 text-xs text-text-secondary hover:text-text-primary"
          >
            <RotateCcw className="size-3.5" aria-hidden="true" />
            <span className="sr-only">Reset</span>
          </Button>
        </div>
      </PopoverContent>
    </Popover>
  );
}
