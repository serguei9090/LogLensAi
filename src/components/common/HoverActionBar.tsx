import { cn } from "@/lib/utils";
import type { ReactNode } from "react";

export interface HoverActionBarProps {
  children: ReactNode;
  /**
   * - `"opacity"`: layout-preserving reveal (`opacity-0` until hover or focus-within).
   * - `"compact"`: space-saving reveal (`sr-only` until hover or focus-within, replacing `hidden group-hover:flex`).
   */
  mode?: "opacity" | "compact";
  /** Keep actions permanently visible (e.g., for active items). */
  alwaysVisible?: boolean;
  className?: string;
}

/**
 * Accessible action container that reveals child controls on both pointer hover
 * and keyboard focus (`group-focus-within` / `focus-within`), ensuring controls
 * remain reachable in Tab order and visible when focused.
 */
export function HoverActionBar({
  children,
  mode = "opacity",
  alwaysVisible = false,
  className,
}: Readonly<HoverActionBarProps>) {
  const revealClasses = alwaysVisible
    ? "opacity-100"
    : mode === "compact"
      ? "sr-only group-hover:not-sr-only group-focus-within:not-sr-only focus-within:not-sr-only"
      : "opacity-0 group-hover:opacity-100 group-focus-within:opacity-100 focus-within:opacity-100 transition-opacity";

  return <div className={cn("flex items-center", revealClasses, className)}>{children}</div>;
}
