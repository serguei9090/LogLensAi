import { Input as InputPrimitive } from "@base-ui/react/input";
import type * as React from "react";

import { cn } from "@/lib/utils";

type InputAccessibleNameProps =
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
      /** Associates this input with a `<Label htmlFor={id}>` or `<FormField>` (WCAG 4.1.2 / H44). */
      id: string;
    };

type InputProps = Omit<React.ComponentProps<"input">, "aria-label" | "aria-labelledby" | "id"> &
  InputAccessibleNameProps;

function Input({ className, type, ...props }: InputProps) {
  return (
    <InputPrimitive
      type={type}
      data-slot="input"
      className={cn(
        "h-8 w-full min-w-0 rounded-lg border border-input bg-transparent px-2.5 py-1 text-base transition-colors outline-none file:inline-flex file:h-6 file:border-0 file:bg-transparent file:text-sm file:font-medium file:text-foreground placeholder:text-muted-foreground focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50 disabled:pointer-events-none disabled:cursor-not-allowed disabled:bg-input/50 disabled:opacity-50 aria-invalid:border-destructive aria-invalid:ring-3 aria-invalid:ring-destructive/20 md:text-sm dark:bg-input/30 dark:disabled:bg-input/80 dark:aria-invalid:border-destructive/50 dark:aria-invalid:ring-destructive/40",
        className,
      )}
      {...props}
    />
  );
}

export { Input, type InputProps };
