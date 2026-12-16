import { buttonVariants } from "@/components/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { cn } from "@/lib/utils";
import type { VariantProps } from "class-variance-authority";
import type * as React from "react";
import type { ReactNode } from "react";

export interface IconButtonProps {
  icon: ReactNode;
  label: string;
  onClick?: (e: React.MouseEvent<HTMLButtonElement>) => void;
  size?: VariantProps<typeof buttonVariants>["size"];
  variant?: VariantProps<typeof buttonVariants>["variant"];
  disabled?: boolean;
  side?: React.ComponentProps<typeof TooltipContent>["side"];
  showTooltip?: boolean;
  className?: string;
  type?: "button" | "submit" | "reset";
  title?: string;
}

/**
 * A standard Icon Button that enforces a required accessible label (`aria-label`)
 * and optional tooltip. Uses `buttonVariants` to ensure visual and focus-ring
 * consistency while avoiding nested `<button>` elements.
 */
export function IconButton({
  icon,
  label,
  onClick,
  size = "icon",
  variant = "ghost",
  disabled = false,
  side = "top",
  showTooltip = true,
  className,
  type = "button",
  title,
}: Readonly<IconButtonProps>) {
  const buttonClasses = cn(buttonVariants({ variant, size }), className);

  if (!showTooltip) {
    return (
      <button
        type={type}
        onClick={onClick}
        disabled={disabled}
        className={buttonClasses}
        aria-label={label}
        title={title}
      >
        {icon}
      </button>
    );
  }

  return (
    <Tooltip>
      <TooltipTrigger
        type={type}
        onClick={onClick}
        disabled={disabled}
        className={buttonClasses}
        aria-label={label}
      >
        {icon}
      </TooltipTrigger>
      <TooltipContent side={side}>
        <p>{label}</p>
      </TooltipContent>
    </Tooltip>
  );
}
