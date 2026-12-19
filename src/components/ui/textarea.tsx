import type * as React from "react";

import { cn } from "@/lib/utils";

type TextareaAccessibleNameProps =
  | {
      "aria-label": string;
      "aria-labelledby"?: string;
      id?: string;
    }
  | {
      "aria-label"?: string;
      "aria-labelledby": string;
      id?: string;
    }
  | {
      "aria-label"?: string;
      "aria-labelledby"?: string;
      /** Associates this textarea with a `<Label htmlFor={id}>` or `<FormField>` (WCAG 4.1.2 / H44). */
      id: string;
    };

type TextareaProps = Omit<
  React.ComponentProps<"textarea">,
  "aria-label" | "aria-labelledby" | "id"
> &
  TextareaAccessibleNameProps;

function Textarea({ className, ...props }: TextareaProps) {
  return (
    <textarea
      data-slot="textarea"
      className={cn(
        "flex field-sizing-content min-h-16 w-full rounded-lg border border-input bg-transparent px-2.5 py-2 text-base transition-colors outline-none placeholder:text-muted-foreground focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50 disabled:cursor-not-allowed disabled:bg-input/50 disabled:opacity-50 aria-invalid:border-destructive aria-invalid:ring-3 aria-invalid:ring-destructive/20 md:text-sm dark:bg-input/30 dark:disabled:bg-input/80 dark:aria-invalid:border-destructive/50 dark:aria-invalid:ring-destructive/40",
        className,
      )}
      {...props}
    />
  );
}

export { Textarea, type TextareaProps };
