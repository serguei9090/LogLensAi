import { cn } from "@/lib/utils";
import { ArrowDown, ArrowUp } from "lucide-react";
import { IconButton, type IconButtonProps } from "./IconButton";

export interface ReorderControlsProps {
  /** Accessible item name used in button labels (e.g., "Timestamp column"). */
  readonly itemLabel: string;
  /** Whether moving this item up is allowed (false for the first item). */
  readonly canMoveUp: boolean;
  /** Whether moving this item down is allowed (false for the last item). */
  readonly canMoveDown: boolean;
  /** Called when the Move Up button is activated. */
  readonly onMoveUp: () => void;
  /** Called when the Move Down button is activated. */
  readonly onMoveDown: () => void;
  /** Optional button size; defaults to "icon-xs" (24x24px). */
  readonly size?: IconButtonProps["size"];
  /** Whether to show tooltips on hover/focus. Defaults to false. */
  readonly showTooltip?: boolean;
  /** Optional extra classes for the wrapper container. */
  readonly className?: string;
}

/**
 * Single-pointer and keyboard-accessible Move Up / Move Down buttons
 * satisfying WCAG 2.2 SC 2.1.1 (Keyboard), SC 2.5.7 (Dragging Movements),
 * and SC 2.5.8 (Target Size Minimum >= 24x24px).
 */
export function ReorderControls({
  itemLabel,
  canMoveUp,
  canMoveDown,
  onMoveUp,
  onMoveDown,
  size = "icon-xs",
  showTooltip = false,
  className,
}: ReorderControlsProps) {
  return (
    <div className={cn("flex items-center gap-0.5 shrink-0", className)}>
      <IconButton
        icon={<ArrowUp className="size-3" />}
        label={`Move ${itemLabel} up`}
        title={`Move ${itemLabel} up`}
        variant="ghost"
        size={size}
        disabled={!canMoveUp}
        showTooltip={showTooltip}
        onClick={(e) => {
          e.stopPropagation();
          onMoveUp();
        }}
        className="h-6 w-6 text-text-muted hover:text-primary hover:bg-primary/10 transition-colors"
      />
      <IconButton
        icon={<ArrowDown className="size-3" />}
        label={`Move ${itemLabel} down`}
        title={`Move ${itemLabel} down`}
        variant="ghost"
        size={size}
        disabled={!canMoveDown}
        showTooltip={showTooltip}
        onClick={(e) => {
          e.stopPropagation();
          onMoveDown();
        }}
        className="h-6 w-6 text-text-muted hover:text-primary hover:bg-primary/10 transition-colors"
      />
    </div>
  );
}
