import { cn } from "@/lib/utils";
import type * as React from "react";

export function SettingInput(props: Readonly<React.InputHTMLAttributes<HTMLInputElement>>) {
  return (
    <input
      {...props}
      className={cn(
        "w-full h-10 px-4 rounded-xl text-sm bg-bg-surface border border-border text-text-primary placeholder:text-text-muted/30",
        "focus-ring transition-all",
        props.className,
      )}
    />
  );
}
