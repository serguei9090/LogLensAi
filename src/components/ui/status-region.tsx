import { mergeProps } from "@base-ui/react/merge-props";
import { useRender } from "@base-ui/react/use-render";
import { type VariantProps, cva } from "class-variance-authority";

import { cn } from "@/lib/utils";

const statusRegionVariants = cva("", {
  variants: {
    variant: {
      default:
        "flex items-center gap-2 rounded-lg border border-border bg-bg-surface px-3 py-2 text-xs text-text-secondary",
      subtle:
        "inline-flex items-center gap-1.5 rounded-full border border-border-muted bg-bg-surface/80 px-2.5 py-1 text-xs font-medium text-text-secondary",
      info: "flex items-center gap-2 rounded-lg border border-info/30 bg-info-bg/60 px-3 py-2 text-xs text-info",
      success:
        "flex items-center gap-2 rounded-lg border border-primary/30 bg-primary-muted/60 px-3 py-2 text-xs text-primary",
      warning:
        "flex items-center gap-2 rounded-lg border border-warning/30 bg-warning-bg/60 px-3 py-2 text-xs text-warning",
      unstyled: "",
    },
  },
  defaultVariants: {
    variant: "default",
  },
});

type StatusRegionProps = useRender.ComponentProps<"div"> &
  VariantProps<typeof statusRegionVariants>;

/**
 * Polite live region primitive for non-urgent status messages (WCAG 2.2 SC 4.1.3 / ARIA22).
 * Renders with `role="status"`, `aria-live="polite"`, and `aria-atomic="true"`.
 */
function StatusRegion({ className, variant = "default", render, ...props }: StatusRegionProps) {
  return useRender({
    defaultTagName: "div",
    props: mergeProps<"div">(
      {
        role: "status",
        "aria-live": "polite",
        "aria-atomic": true,
        className: cn(statusRegionVariants({ variant }), className),
      },
      props,
    ),
    render,
    state: {
      slot: "status-region",
      variant,
    },
  });
}

const alertBannerVariants = cva("", {
  variants: {
    variant: {
      error:
        "flex items-center gap-2 rounded-lg border border-error/30 bg-error-bg/60 px-3 py-2.5 text-xs text-error",
      warning:
        "flex items-center gap-2 rounded-lg border border-warning/30 bg-warning-bg/60 px-3 py-2.5 text-xs text-warning",
      info: "flex items-center gap-2 rounded-lg border border-info/30 bg-info-bg/60 px-3 py-2.5 text-xs text-info",
      inline: "flex items-center gap-1 text-xs text-error",
      unstyled: "",
    },
  },
  defaultVariants: {
    variant: "error",
  },
});

type AlertBannerProps = useRender.ComponentProps<"div"> & VariantProps<typeof alertBannerVariants>;

/**
 * Assertive live region primitive for urgent error or warning banners (WCAG 2.2 SC 4.1.3 / ARIA19).
 * Renders with `role="alert"`, `aria-live="assertive"`, and `aria-atomic="true"`.
 */
function AlertBanner({ className, variant = "error", render, ...props }: AlertBannerProps) {
  return useRender({
    defaultTagName: "div",
    props: mergeProps<"div">(
      {
        role: "alert",
        "aria-live": "assertive",
        "aria-atomic": true,
        className: cn(alertBannerVariants({ variant }), className),
      },
      props,
    ),
    render,
    state: {
      slot: "alert-banner",
      variant,
    },
  });
}

export {
  AlertBanner,
  StatusRegion,
  alertBannerVariants,
  statusRegionVariants,
  type AlertBannerProps,
  type StatusRegionProps,
};
