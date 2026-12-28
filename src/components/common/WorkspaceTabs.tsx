import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { cn } from "@/lib/utils";
import type { LogSource } from "@/store/workspaceStore";
import { Check, Copy, Pencil, X } from "lucide-react";
import { useRef, useState } from "react";

interface WorkspaceTabsProps {
  /** All sources attached to the active workspace */
  sources: LogSource[];
  /** Currently-active source id, or null for the aggregate "All" tab */
  activeSourceId: string | null;
  /** Set of source IDs that are currently live-tailing */
  tailingSourceIds?: Set<string>;
  /** Called when user selects a tab */
  onSelectSource: (sourceId: string | null) => void;
  /** Called when user removes a source tab */
  onRemoveSource?: (sourceId: string) => void;
  /** Called when user duplicates a source tab */
  onDuplicateSource?: (source: LogSource) => void;
  /** Called when user wants to edit a fusion-type tab */
  onEditFusion?: (sourceId: string) => void;
  /** Called when user renames a source tab */
  onRenameSource?: (workspaceId: string, sourceId: string, name: string) => void;
  activeWorkspaceId: string;
}

function getSourceLabel(src: LogSource): string {
  return src.name || src.path.split(/[\\/]/).pop() || src.path;
}

/**
 * WorkspaceTabs renders a horizontal tab-strip for switching between log
 * sources within the active workspace using Base UI Tabs primitives.
 *
 * - `role="tablist"` contains only `role="tab"` elements with roving keyboard focus.
 * - Per-tab actions (rename, duplicate, configure fusion, remove) live in an
 *   adjacent `role="toolbar"` outside `role="tablist"`.
 * - Inline rename renders outside `role="tab"` so typing never triggers tab activation.
 */
export function WorkspaceTabs({
  sources,
  activeSourceId,
  tailingSourceIds = new Set(),
  onSelectSource,
  onRemoveSource,
  onDuplicateSource,
  onEditFusion,
  onRenameSource,
  activeWorkspaceId,
}: Readonly<WorkspaceTabsProps>) {
  const [editingId, setEditingId] = useState<string | null>(null);
  const [newName, setNewName] = useState("");
  const renameCancelledRef = useRef(false);

  const handleStartRename = (id: string, currentName: string) => {
    renameCancelledRef.current = false;
    setEditingId(id);
    setNewName(currentName);
  };

  const handleConfirmRename = (id: string) => {
    if (renameCancelledRef.current) {
      renameCancelledRef.current = false;
      return;
    }
    if (onRenameSource && newName.trim()) {
      onRenameSource(activeWorkspaceId, id, newName.trim());
    }
    setEditingId(null);
  };

  const handleCancelRename = () => {
    renameCancelledRef.current = true;
    setEditingId(null);
  };

  if (sources.length === 0) {
    return null;
  }

  const activeSource = sources.find((src) => src.id === activeSourceId) ?? sources[0];
  const activeLabel = activeSource ? getSourceLabel(activeSource) : "";
  const isActiveFusion = activeSource?.type === "fusion";
  const editingSource = editingId ? sources.find((src) => src.id === editingId) : undefined;
  const editingLabel = editingSource ? getSourceLabel(editingSource) : "";

  const hasActions = Boolean(
    activeSource &&
      (onRenameSource ||
        (onDuplicateSource && !isActiveFusion) ||
        (isActiveFusion && onEditFusion) ||
        onRemoveSource),
  );

  return (
    <div className="flex items-center gap-1.5 overflow-x-auto scrollbar-none shrink-0">
      <Tabs
        value={activeSourceId ?? undefined}
        onValueChange={(val) => {
          if (typeof val === "string") {
            onSelectSource(val);
          }
        }}
        className="flex-row items-center gap-0"
      >
        <TabsList
          variant="line"
          aria-label="Log source tabs"
          className="h-auto p-0 bg-transparent gap-1 flex items-center"
        >
          {sources.map((src) => {
            const isActive = activeSourceId === src.id;
            const isTailing = tailingSourceIds.has(src.id);
            const isFusion = src.type === "fusion";
            const label = getSourceLabel(src);

            let activeStyles = "border-transparent hover:bg-white/5";
            if (isActive) {
              activeStyles = isFusion
                ? "bg-violet-500/15 border-violet-500/30"
                : "bg-primary/15 border-primary/30";
            }

            let labelStyles = "text-text-muted hover:text-text-secondary";
            if (isActive) {
              labelStyles = isFusion ? "text-violet-400" : "text-primary";
            }

            return (
              <TabsTrigger
                key={src.id}
                value={src.id}
                title={src.path}
                className={cn(
                  "flex-none h-auto px-2.5 py-1.5 rounded-md border text-xs font-semibold transition-all whitespace-nowrap shrink-0 focus-ring after:hidden data-active:bg-transparent dark:data-active:bg-transparent",
                  activeStyles,
                  labelStyles,
                )}
              >
                {/* Fusion icon or live-tail indicator */}
                {isFusion && (
                  <span
                    className="text-violet-400/70 text-xs font-bold uppercase tracking-wider"
                    aria-hidden="true"
                  >
                    ⚡
                  </span>
                )}

                {!isFusion && isTailing && (
                  <output aria-label="Live tailing" className="relative flex h-2 w-2 shrink-0">
                    <span className="animate-ping absolute inline-flex h-full w-full rounded-full bg-primary opacity-60" />
                    <span className="relative inline-flex h-2 w-2 rounded-full bg-primary" />
                  </output>
                )}

                <span className="max-w-[140px] truncate">{label}</span>
              </TabsTrigger>
            );
          })}
        </TabsList>
      </Tabs>

      {/* Inline Rename Editor (rendered outside role="tablist" and role="tab") */}
      {editingSource && (
        <div className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded-md border border-primary/40 bg-primary/10 shrink-0">
          <input
            // biome-ignore lint/a11y/noAutofocus: intentional for renaming when triggered explicitly
            autoFocus
            value={newName}
            onChange={(e) => setNewName(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter") {
                e.preventDefault();
                handleConfirmRename(editingSource.id);
              }
              if (e.key === "Escape") {
                e.preventDefault();
                handleCancelRename();
              }
            }}
            onBlur={() => handleConfirmRename(editingSource.id)}
            aria-label={`Rename ${editingLabel}`}
            className="bg-bg-base/80 border border-primary/30 rounded px-1.5 py-0.5 text-xs font-semibold text-primary focus-ring w-[140px]"
          />
          <button
            type="button"
            aria-label={`Confirm rename ${editingLabel}`}
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => handleConfirmRename(editingSource.id)}
            className="rounded-full p-0.5 text-primary hover:bg-primary/20 focus-ring"
          >
            <Check className="h-3 w-3" />
          </button>
          <button
            type="button"
            aria-label={`Cancel rename ${editingLabel}`}
            onMouseDown={(e) => e.preventDefault()}
            onClick={handleCancelRename}
            className="rounded-full p-0.5 text-text-muted hover:text-text-primary hover:bg-white/10 focus-ring"
          >
            <X className="h-3 w-3" />
          </button>
        </div>
      )}

      {/* Active Tab Action Toolbar (outside role="tablist") */}
      {hasActions && activeSource && !editingSource && (
        <div
          role="toolbar"
          aria-label={`Actions for ${activeLabel}`}
          className="flex items-center gap-0.5 pl-1 border-l border-border/50 shrink-0"
        >
          {onRenameSource && (
            <button
              type="button"
              aria-label={`Rename ${activeLabel}`}
              title={`Rename ${activeLabel}`}
              onClick={() => handleStartRename(activeSource.id, activeLabel)}
              className="rounded-full p-1 text-text-muted hover:text-text-primary hover:bg-white/10 transition-colors focus-ring"
            >
              <Pencil className="h-3 w-3" />
            </button>
          )}

          {onDuplicateSource && !isActiveFusion && (
            <button
              type="button"
              aria-label={`Duplicate ${activeLabel} view`}
              title="Duplicate view (clone tab with independent filters)"
              onClick={() => onDuplicateSource(activeSource)}
              className="rounded-full p-1 text-text-muted hover:text-text-primary hover:bg-white/10 transition-colors focus-ring"
            >
              <Copy className="h-3 w-3" />
            </button>
          )}

          {isActiveFusion && onEditFusion && (
            <button
              type="button"
              aria-label={`Configure Fusion ${activeLabel}`}
              title={`Configure Fusion ${activeLabel}`}
              onClick={() => onEditFusion(activeSource.id)}
              className="rounded-full p-1 text-text-muted hover:text-violet-400 hover:bg-violet-500/20 transition-colors focus-ring"
            >
              <span className="text-xs font-bold" aria-hidden="true">
                ⚙️
              </span>
            </button>
          )}

          {onRemoveSource && (
            <button
              type="button"
              aria-label={`Remove ${activeLabel}`}
              title={`Remove ${activeLabel}`}
              onClick={() => onRemoveSource(activeSource.id)}
              className="rounded-full p-1 text-text-muted hover:text-text-primary hover:bg-white/10 transition-colors focus-ring"
            >
              <X className="h-3 w-3" />
            </button>
          )}
        </div>
      )}

      {/* Right-side divider */}
      <div className="h-4 w-px bg-border/60 mx-1 shrink-0" aria-hidden />
    </div>
  );
}
