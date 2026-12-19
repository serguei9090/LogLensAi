import { Input } from "@/components/ui/input";
import { useDebounce } from "@/lib/hooks/useDebounce";
import { Search, X } from "lucide-react";
import { forwardRef, useEffect, useState } from "react";

export interface SearchBarProps {
  readonly value: string;
  readonly onChange: (value: string) => void;
  readonly placeholder?: string;
  readonly className?: string;
  readonly disabled?: boolean;
  readonly ariaLabel?: string;
  readonly ariaLabelledBy?: string;
  readonly id?: string;
}

export const SearchBar = forwardRef<HTMLInputElement, SearchBarProps>(
  (
    {
      value,
      onChange,
      placeholder = "Search logs (e.g., level:error AND 'database')...",
      className,
      disabled,
      ariaLabel,
      ariaLabelledBy,
      id,
    },
    ref,
  ) => {
    const [localValue, setLocalValue] = useState(value);
    const debouncedValue = useDebounce(localValue, 300);

    useEffect(() => {
      onChange(debouncedValue);
    }, [debouncedValue, onChange]);

    useEffect(() => {
      setLocalValue(value);
    }, [value]);

    const handleClear = () => {
      setLocalValue("");
      onChange("");
    };

    return (
      <div className={`relative flex items-center w-full max-w-sm ${className || ""}`}>
        <Search className="absolute left-3 top-1/2 -translate-y-1/2 h-4 w-4 text-text-muted pointer-events-none" />
        <Input
          ref={ref}
          {...(id
            ? { id, "aria-label": ariaLabel, "aria-labelledby": ariaLabelledBy }
            : ariaLabelledBy
              ? { "aria-labelledby": ariaLabelledBy, "aria-label": ariaLabel }
              : { "aria-label": ariaLabel ?? "Search logs" })}
          type="text"
          autoComplete="off"
          placeholder={placeholder}
          value={localValue}
          onChange={(e) => setLocalValue(e.target.value)}
          disabled={disabled}
          className="pl-9 pr-9 h-9 bg-bg-surface-bright border-border text-sm placeholder:text-text-muted focus-visible:ring-1 focus-visible:ring-primary focus-visible:border-primary transition-colors disabled:opacity-50 disabled:pointer-events-none"
        />
        {localValue && (
          <button
            type="button"
            onClick={handleClear}
            className="absolute right-2 top-1/2 -translate-y-1/2 h-5 w-5 rounded-full flex items-center justify-center text-text-muted hover:text-text-primary hover:bg-bg-hover transition-colors focus-ring"
            aria-label="Clear search"
          >
            <X className="h-3 w-3" />
          </button>
        )}
      </div>
    );
  },
);

SearchBar.displayName = "SearchBar";
