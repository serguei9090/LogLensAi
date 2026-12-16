import { Button } from "@/components/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { cn } from "@/lib/utils";
import type React from "react";

export interface SidebarNavItemProps {
  icon: React.ReactNode;
  label: string;
  active: boolean;
  collapsed: boolean;
  onClick?: () => void;
  disabled?: boolean;
  badge?: string;
  className?: string;
}

export function SidebarNavItem({
  icon,
  label,
  active,
  collapsed,
  onClick,
  disabled,
  badge,
  className,
}: Readonly<SidebarNavItemProps>) {
  const buttonClassName = cn(
    "flex items-center px-3 py-2.5 text-sm rounded-md transition-all text-left overflow-hidden border-none bg-transparent w-full h-auto",
    active
      ? "bg-primary/10 text-primary font-medium border border-primary/20 cursor-default"
      : "text-text-secondary hover:bg-bg-hover hover:text-text-primary cursor-pointer",
    disabled && "opacity-40 cursor-not-allowed",
    collapsed ? "justify-center" : "gap-3",
    className,
  );

  const navButton = (
    <Button
      type="button"
      variant="ghost"
      disabled={disabled || active}
      onClick={disabled ? undefined : onClick}
      aria-label={collapsed ? (badge ? `${label} (${badge})` : label) : undefined}
      className={buttonClassName}
    >
      <span className="shrink-0">{icon}</span>
      {!collapsed && <span className="flex-1 whitespace-nowrap truncate">{label}</span>}
      {!collapsed && badge && (
        <span className="ml-auto text-xs font-mono bg-bg-surface-bright text-text-muted border border-border px-1.5 py-0.5 rounded">
          {badge}
        </span>
      )}
    </Button>
  );

  if (collapsed) {
    return (
      <Tooltip>
        <TooltipTrigger render={navButton} />
        <TooltipContent
          side="right"
          className="bg-bg-surface-bright border-border text-text-primary"
        >
          {label} {badge && `(${badge})`}
        </TooltipContent>
      </Tooltip>
    );
  }

  return navButton;
}
