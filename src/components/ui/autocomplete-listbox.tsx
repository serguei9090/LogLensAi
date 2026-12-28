import { cn } from "@/lib/utils";
import type * as React from "react";
import { useEffect, useRef } from "react";

export interface AutocompleteListboxProps<T> {
  /** Stable DOM ID for the `role="listbox"` container (referenced by `aria-controls`). */
  readonly id: string;
  /** Accessible name for the `role="listbox"` container. */
  readonly label: string;
  /** Filtered suggestion items rendered as `role="option"` elements. */
  readonly items: readonly T[];
  /** Zero-based index of the currently highlighted item, or -1 if none. */
  readonly selectedIndex: number;
  /** Returns a unique React key for each item. */
  readonly getItemKey: (item: T) => string;
  /** Returns the deterministic DOM ID for the option at `index` (referenced by `aria-activedescendant`). */
  readonly getOptionId: (index: number) => string;
  /** Called when an option is activated by pointer click. */
  readonly onSelect: (item: T) => void;
  /** Optional callback to sync highlighted index on pointer hover. */
  readonly onHighlight?: (index: number) => void;
  /** Renders the inner content of each `role="option"` element. */
  readonly renderItem: (
    item: T,
    state: { readonly isSelected: boolean; readonly index: number },
  ) => React.ReactNode;
  /** Optional per-option className builder. */
  readonly getOptionClassName?: (state: {
    readonly isSelected: boolean;
    readonly index: number;
  }) => string;
  /** Optional header rendered outside `role="listbox"`. */
  readonly header?: React.ReactNode;
  /** Optional footer rendered outside `role="listbox"`. */
  readonly footer?: React.ReactNode;
  /** Optional empty state rendered outside `role="listbox"` when `items.length === 0`. */
  readonly emptyState?: React.ReactNode;
  /** Optional outer container className. */
  readonly className?: string;
  /** Optional `role="listbox"` container className. */
  readonly listClassName?: string;
}

/**
 * Shared accessible autocomplete listbox primitive.
 *
 * Keeps headers, footers, and empty states outside `role="listbox"` so that
 * `role="listbox"` contains exclusively `role="option"` children, each exposing
 * a deterministic ID for `aria-activedescendant` and `aria-selected` state.
 */
export function AutocompleteListbox<T>({
  id,
  label,
  items,
  selectedIndex,
  getItemKey,
  getOptionId,
  onSelect,
  onHighlight,
  renderItem,
  getOptionClassName,
  header,
  footer,
  emptyState,
  className,
  listClassName,
}: Readonly<AutocompleteListboxProps<T>>) {
  const listRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (listRef.current && selectedIndex >= 0 && selectedIndex < items.length) {
      const activeEl = listRef.current.children[selectedIndex] as HTMLElement | undefined;
      if (activeEl && typeof activeEl.scrollIntoView === "function") {
        activeEl.scrollIntoView({ block: "nearest" });
      }
    }
  }, [selectedIndex, items.length]);

  return (
    <div className={className}>
      {header}

      {items.length > 0 ? (
        <div
          ref={listRef}
          id={id}
          // biome-ignore lint/a11y/useSemanticElements: Custom autocomplete listbox paired with combobox textarea
          role="listbox"
          tabIndex={-1}
          aria-label={label}
          className={cn("space-y-0.5", listClassName)}
        >
          {items.map((item, index) => {
            const isSelected = index === selectedIndex;
            return (
              <button
                key={getItemKey(item)}
                id={getOptionId(index)}
                type="button"
                // biome-ignore lint/a11y/useSemanticElements: Custom autocomplete option inside listbox
                role="option"
                aria-selected={isSelected}
                tabIndex={-1}
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => onSelect(item)}
                onMouseEnter={() => onHighlight?.(index)}
                className={cn(
                  "w-full text-left transition-all cursor-pointer focus-ring",
                  getOptionClassName?.({ isSelected, index }),
                )}
              >
                {renderItem(item, { isSelected, index })}
              </button>
            );
          })}
        </div>
      ) : (
        <>
          <div id={id} role="listbox" tabIndex={-1} aria-label={label} className="sr-only" />
          {emptyState}
        </>
      )}

      {footer}
    </div>
  );
}
