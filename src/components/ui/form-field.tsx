import * as React from "react";

import { Label } from "@/components/ui/label";
import { cn } from "@/lib/utils";

export interface FormFieldRenderProps {
  id: string;
}

export interface FormFieldProps {
  /** Visible (or visually hidden when `hideLabel` is true) label text for the form control. */
  label: React.ReactNode;
  /** Optional explicit ID for the form control; defaults to a stable `useId()` value. */
  id?: string;
  /** When true, hides the label visually with `sr-only` while preserving programmatic association (WCAG ARIA14). */
  hideLabel?: boolean;
  /** Optional wrapper container class names. */
  className?: string;
  /** Optional `<Label>` class names. */
  labelClassName?: string;
  /** Optional content rendered on the right side of the label row (e.g. format hints). */
  headerRight?: React.ReactNode;
  /**
   * Either a render function receiving `{ id }` (recommended for strict primitives like `Input`/`Textarea`/`Switch`)
   * or a single React element that accepts an `id` prop.
   */
  children:
    | ((props: FormFieldRenderProps) => React.ReactNode)
    | React.ReactElement<{ id?: string }>;
}

/**
 * Shared form field primitive that generates a stable ID with `useId` and
 * programmatically associates `<Label htmlFor={id}>` with its child control (WCAG H44).
 * Supports `hideLabel` (`sr-only`) for compact toolbars and table rows (WCAG ARIA14).
 */
export function FormField({
  label,
  id,
  hideLabel = false,
  className,
  labelClassName,
  headerRight,
  children,
}: Readonly<FormFieldProps>) {
  const generatedId = React.useId();
  const fieldId = id ?? generatedId;

  const renderedControl =
    typeof children === "function"
      ? children({ id: fieldId })
      : React.cloneElement(children, { id: children.props.id ?? fieldId });

  const labelElement = (
    <Label htmlFor={fieldId} className={cn(hideLabel && "sr-only", labelClassName)}>
      {label}
    </Label>
  );

  return (
    <div data-slot="form-field" className={cn(!hideLabel && "space-y-1.5", className)}>
      {headerRight && !hideLabel ? (
        <div className="flex justify-between items-center">
          {labelElement}
          {headerRight}
        </div>
      ) : (
        labelElement
      )}
      {renderedControl}
    </div>
  );
}
