import {
  FilterBuilder,
  type FilterEntry,
  HighlightBuilder,
  type HighlightEntry,
  SearchBar,
  StatusDot,
  TailSwitch,
  TimeRangePicker,
} from "@/components/common";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { cn } from "@/lib/utils";
import { useAiStore } from "@/store/aiStore";
import { useInvestigationStore } from "@/store/investigationStore";
import { useUIStore } from "@/store/uiStore";
import type { LogSource } from "@/store/workspaceStore";
import {
  Bookmark,
  Columns,
  Cpu,
  Download,
  LayoutTemplate,
  List,
  Plus,
  Sparkles,
  Upload,
} from "lucide-react";
import { useMemo, useState } from "react";
import { LoadTemplateModal } from "./LoadTemplateModal";
import { SaveTemplateModal } from "./SaveTemplateModal";

interface LogToolbarProps {
  readonly searchQuery: string;
  readonly onSearch: (q: string) => void;
  readonly activeFilters: FilterEntry[];
  readonly onFilterChange: (f: FilterEntry[]) => void;
  readonly activeHighlights: HighlightEntry[];
  readonly onHighlightChange: (h: HighlightEntry[]) => void;
  readonly isTailing: boolean;
  readonly onTailToggle: (v: boolean) => void;
  readonly status: boolean;
  readonly onImportOpen: () => void;
  readonly onOrchestrateOpen: () => void;
  readonly sources?: LogSource[];
  readonly activeSourceId?: string | null;
  readonly tailingSourceIds?: Set<string>;
  readonly onSelectSource?: (sourceId: string | null) => void;
  readonly onRemoveSource?: (sourceId: string) => void;
  readonly onEditFusion?: (sourceId: string) => void;
  readonly onRenameSource?: (workspaceId: string, sourceId: string, name: string) => void;
  readonly activeWorkspaceId?: string;
  readonly onExport: () => void;
  readonly onEngineSettingsOpen?: () => void;
  readonly searchRef?: React.RefObject<HTMLInputElement | null>;
}

export function LogToolbar({
  searchQuery,
  onSearch,
  activeFilters,
  onFilterChange,
  activeHighlights,
  onHighlightChange,
  isTailing,
  onTailToggle,
  status,
  onImportOpen,
  onOrchestrateOpen,
  sources: _sources = [],
  activeSourceId: _activeSourceId = null,
  tailingSourceIds: _tailingSourceIds,
  onSelectSource: _onSelectSource,
  onRemoveSource: _onRemoveSource,
  onEditFusion: _onEditFusion,
  onRenameSource: _onRenameSource,
  activeWorkspaceId,
  onExport,
  onEngineSettingsOpen,
  searchRef,
}: LogToolbarProps) {
  const { timeRange, timeRangeBounds, setTimeRange, resetTimeRangeToAllTime } =
    useInvestigationStore();
  const { isSidebarOpen, setSidebarOpen } = useAiStore();
  const { facetSidebarCollapsed, toggleFacetSidebar, columnManagerCollapsed, toggleColumnManager } =
    useUIStore();

  const isFiltered = useMemo(() => {
    return (
      (timeRange.start && timeRange.start !== timeRangeBounds.start) ||
      (timeRange.end && timeRange.end !== timeRangeBounds.end)
    );
  }, [timeRange, timeRangeBounds]);
  const [isSaveTemplateModalOpen, setIsSaveTemplateModalOpen] = useState(false);
  const [isLoadTemplateModalOpen, setIsLoadTemplateModalOpen] = useState(false);

  return (
    <div className="sticky top-0 z-10 flex flex-nowrap items-center gap-3 bg-bg-app/95 backdrop-blur-sm border-b border-border-subtle px-4 py-2.5 shadow-sm overflow-x-auto scrollbar-none">
      {/* ... previous buttons ... */}
      <SaveTemplateModal
        isOpen={isSaveTemplateModalOpen}
        onClose={() => setIsSaveTemplateModalOpen(false)}
        workspaceId={activeWorkspaceId ?? ""}
        filters={activeFilters}
        highlights={activeHighlights}
      />
      <LoadTemplateModal
        isOpen={isLoadTemplateModalOpen}
        onClose={() => setIsLoadTemplateModalOpen(false)}
        workspaceId={activeWorkspaceId ?? ""}
        onLoad={(f, h) => {
          onFilterChange(f);
          onHighlightChange(h);
        }}
      />

      {/* Left Group */}
      <div className="flex items-center gap-3 shrink-0">
        <StatusDot active={status} />

        <Button
          size="icon"
          aria-label="Import Logs"
          onClick={onImportOpen}
          className="size-8 shrink-0"
          title="Import Logs"
        >
          <Upload className="size-4" />
        </Button>

        {_activeSourceId && (
          <>
            <Button
              variant="outline"
              size="icon"
              aria-label="Export Logs"
              onClick={onExport}
              disabled={!_activeSourceId}
              className="size-8 shrink-0 bg-bg-surface-bright/50 border-border-subtle text-text-muted hover:text-text-primary"
              title="Export Logs"
            >
              <Download className="size-4" />
            </Button>

            <Button
              variant="outline"
              aria-label="Orchestrate Streams"
              onClick={onOrchestrateOpen}
              disabled={!_activeSourceId}
              className="gap-2 px-2.5 2xl:px-3 py-1.5 text-xs font-bold shrink-0 border-violet-500/20 bg-violet-500/10 text-violet-400 hover:bg-violet-500/20 hover:border-violet-500/40 disabled:opacity-50 disabled:pointer-events-none"
              title="Orchestrate Streams"
            >
              <Cpu className="size-3.5" />
              <span className="hidden 2xl:inline">Orchestrate</span>
            </Button>

            <Button
              variant="outline"
              size="icon"
              aria-label={facetSidebarCollapsed ? "Show Facets" : "Hide Facets"}
              onClick={toggleFacetSidebar}
              disabled={!_activeSourceId}
              className={cn(
                "size-8 shrink-0",
                facetSidebarCollapsed
                  ? "bg-bg-surface-bright/50 border-border-subtle text-text-muted hover:text-text-primary"
                  : "bg-primary/10 border-primary/20 text-primary hover:text-primary-hover shadow-[0_0_12px_rgba(var(--color-primary-rgb),0.15)]",
              )}
              title={facetSidebarCollapsed ? "Show Facets" : "Hide Facets"}
            >
              <Columns className="size-4" />
            </Button>

            <Button
              variant="outline"
              size="icon"
              aria-label={columnManagerCollapsed ? "Show Column Manager" : "Hide Column Manager"}
              onClick={toggleColumnManager}
              disabled={!_activeSourceId}
              className={cn(
                "size-8 shrink-0",
                columnManagerCollapsed
                  ? "bg-bg-surface-bright/50 border-border-subtle text-text-muted hover:text-text-primary"
                  : "bg-primary/10 border-primary/20 text-primary hover:text-primary-hover shadow-[0_0_12px_rgba(var(--color-primary-rgb),0.15)]",
              )}
              title={columnManagerCollapsed ? "Show Column Manager" : "Hide Column Manager"}
            >
              <LayoutTemplate className="size-4" />
            </Button>

            <div className="h-5 w-px bg-zinc-800 shrink-0" />

            {/* Tail control moved to left */}
            {(() => {
              const currentSource = _sources.find((s) => s.id === _activeSourceId);
              return (
                <div
                  className={cn(
                    "flex items-center gap-3 shrink-0",
                    !_activeSourceId && "opacity-50 pointer-events-none",
                  )}
                >
                  <TailSwitch
                    checked={isTailing}
                    onCheckedChange={onTailToggle}
                    sourceType={currentSource?.type}
                    sourceName={currentSource?.name}
                  />
                </div>
              );
            })()}
          </>
        )}
      </div>

      {_activeSourceId && (
        <>
          {/* Spacer to center search */}
          <div className="flex-1" />

          {/* Middle Group - Search (Centered) */}
          <div className="w-full max-w-sm shrink-0">
            <SearchBar
              ref={searchRef}
              ariaLabel="Search logs"
              value={searchQuery}
              onChange={onSearch}
              disabled={!_activeSourceId}
            />
          </div>

          {/* Spacer to center search */}
          <div className="flex-1" />
        </>
      )}

      {/* Right Group */}
      {_activeSourceId && (
        <div
          className={cn(
            "flex items-center gap-3 shrink-0",
            !_activeSourceId && "opacity-50 pointer-events-none",
          )}
        >
          {isFiltered && (
            <Button
              type="button"
              variant="outline"
              onClick={resetTimeRangeToAllTime}
              disabled={!_activeSourceId}
              className="text-[11px] h-7 px-2 border-primary/20 bg-primary/5 text-primary hover:bg-primary hover:text-text-inverse transition-all rounded cursor-pointer font-semibold"
              title="Reset Time Filter"
            >
              <span className="hidden md:inline">Reset Time</span>
              <span className="inline md:hidden">Reset</span>
            </Button>
          )}
          <TimeRangePicker value={timeRange} onChange={setTimeRange} />

          <div className="h-5 w-px bg-zinc-800 shrink-0" />

          <div className="flex items-center gap-2">
            <FilterBuilder filters={activeFilters} onChange={onFilterChange} />
            <HighlightBuilder highlights={activeHighlights} onChange={onHighlightChange} />

            <DropdownMenu>
              <DropdownMenuTrigger
                disabled={!_activeSourceId}
                aria-label="Saved Filter & Highlight Views"
                className="p-1.5 rounded-md hover:bg-bg-hover text-text-muted hover:text-text-primary transition-colors ml-1 disabled:opacity-50 disabled:pointer-events-none cursor-pointer"
                title="Saved Filter & Highlight Views"
              >
                <Bookmark className="size-4" />
              </DropdownMenuTrigger>
              <DropdownMenuContent
                align="end"
                className="w-52 bg-bg-surface border-border-subtle p-1"
              >
                <div className="text-[9px] font-bold text-text-muted uppercase tracking-wider px-2 py-1 border-b border-border/30 mb-1">
                  Saved Views
                </div>
                <DropdownMenuItem
                  onClick={() => setIsSaveTemplateModalOpen(true)}
                  className="gap-2 text-xs py-2 cursor-pointer"
                >
                  <Plus className="size-3.5" />
                  Save as View
                </DropdownMenuItem>
                <DropdownMenuItem
                  onClick={() => setIsLoadTemplateModalOpen(true)}
                  className="gap-2 text-xs py-2 cursor-pointer"
                >
                  <List className="size-3.5" />
                  Load Saved View
                </DropdownMenuItem>
                {onEngineSettingsOpen && (
                  <>
                    <div className="h-px bg-border/50 my-1" />
                    <DropdownMenuItem
                      onClick={onEngineSettingsOpen}
                      className="gap-2 text-xs py-2 text-primary hover:text-primary-hover"
                    >
                      <Cpu className="size-3.5" />
                      Engine Settings
                    </DropdownMenuItem>
                  </>
                )}
              </DropdownMenuContent>
            </DropdownMenu>

            <div className="h-5 w-px bg-border-subtle shrink-0 mx-1" />

            <Button
              variant="outline"
              size="icon"
              onClick={() => setSidebarOpen(!isSidebarOpen)}
              disabled={!_activeSourceId}
              className={cn(
                "size-8 shrink-0",
                isSidebarOpen
                  ? "bg-primary/10 border-primary/20 text-primary ring-1 ring-primary/30 shadow-[0_0_12px_rgba(var(--color-primary-rgb),0.15)]"
                  : "bg-bg-surface-bright/50 border-border-subtle text-text-muted hover:text-text-primary",
              )}
              aria-label={isSidebarOpen ? "Close AI Assistant" : "Open AI Assistant"}
              title={isSidebarOpen ? "Close AI Assistant" : "Open AI Assistant"}
            >
              <Sparkles
                className={cn(
                  "size-4 transition-transform",
                  isSidebarOpen ? "scale-110" : "group-hover:scale-110",
                )}
              />
            </Button>
          </div>
        </div>
      )}
    </div>
  );
}
