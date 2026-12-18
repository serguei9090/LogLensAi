import { GridPattern } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Progress } from "@/components/ui/progress";
import { StatusRegion } from "@/components/ui/status-region";
import type { IngestionJob } from "@/lib/hooks/useIngestionStatus";
import { Download, FileUp, Filter, Rocket, Sparkles } from "lucide-react";

interface TableOverlaysProps {
  readonly showPreparing: boolean;
  readonly showHydrating: boolean;
  readonly showOverlay: boolean;
  readonly isQueued: boolean;
  readonly isIndexing: boolean;
  readonly activeJob?: IngestionJob | null;
  readonly isEmpty: boolean;
  readonly hasActiveFilters: boolean;
  readonly searchQuery?: string;
  readonly onClearFilters: () => void;
  readonly onImport?: () => void;
}

export function TableOverlays({
  showPreparing,
  showHydrating,
  showOverlay,
  isQueued,
  isIndexing,
  activeJob,
  isEmpty,
  hasActiveFilters,
  searchQuery,
  onClearFilters,
  onImport,
}: TableOverlaysProps) {
  if (showPreparing) {
    return (
      <div className="absolute inset-0 flex flex-col items-center justify-center p-8 text-center animate-in fade-in zoom-in-95 duration-500 bg-bg-base/50 backdrop-blur-sm z-50">
        <StatusRegion
          variant="unstyled"
          className="flex flex-col items-center gap-6 max-w-md w-full"
        >
          <div className="relative" aria-hidden="true">
            <div className="absolute -inset-4 bg-primary/20 rounded-full blur-2xl animate-pulse" />
            <div className="relative bg-bg-surface border border-border shadow-2xl rounded-2xl p-6">
              <Sparkles className="size-12 text-primary animate-pulse" />
            </div>
          </div>
          <div className="space-y-2">
            <h3 className="text-xl font-bold text-text-primary animate-pulse">
              Preparing Ingestion...
            </h3>
            <p className="text-sm text-text-muted leading-relaxed">
              Initializing storage buffers and checking queue status.
            </p>
          </div>
        </StatusRegion>
      </div>
    );
  }

  if (showHydrating) {
    return (
      <div className="absolute inset-0 flex flex-col items-center justify-center p-8 text-center animate-in fade-in zoom-in-95 duration-500 bg-bg-base/50 backdrop-blur-sm z-50">
        <StatusRegion
          variant="unstyled"
          className="flex flex-col items-center gap-6 max-w-md w-full"
        >
          <div className="relative" aria-hidden="true">
            <div className="absolute -inset-4 bg-primary/20 rounded-full blur-2xl animate-pulse" />
            <div className="relative bg-bg-surface border border-border shadow-2xl rounded-2xl p-6">
              <Sparkles className="size-12 text-primary animate-pulse" />
            </div>
          </div>
          <div className="space-y-2">
            <h3 className="text-xl font-bold text-text-primary animate-pulse">
              Retrieving logs...
            </h3>
            <p className="text-sm text-text-muted leading-relaxed">
              Hydrating log records from storage.
            </p>
          </div>
        </StatusRegion>
      </div>
    );
  }

  if (showOverlay && !showPreparing && !showHydrating) {
    const hasKnownTotal = Boolean(activeJob && activeJob.total_lines > 0);
    const indexingPercent =
      activeJob && activeJob.total_lines > 0
        ? Math.min(
            100,
            Math.max(0, Math.round((activeJob.processed_lines / activeJob.total_lines) * 100)),
          )
        : 0;

    return (
      <div className="absolute inset-0 flex flex-col items-center justify-center p-8 text-center animate-in fade-in zoom-in-95 duration-500 bg-bg-base/50 backdrop-blur-sm z-50">
        <div className="flex flex-col items-center gap-6 max-w-md w-full">
          {isQueued && activeJob ? (
            <>
              <div className="relative" aria-hidden="true">
                <div className="absolute -inset-4 bg-amber-500/20 rounded-full blur-2xl animate-pulse" />
                <div className="relative bg-bg-surface border border-amber-500/30 shadow-2xl rounded-2xl p-6">
                  <span className="text-4xl">⏳</span>
                </div>
              </div>
              <StatusRegion variant="unstyled" className="space-y-2">
                <h3 className="text-xl font-bold text-amber-400">Queued for Processing</h3>
                <p className="text-sm text-text-muted leading-relaxed">
                  {activeJob.queue_position > 1
                    ? `This file is position #${activeJob.queue_position} in the queue. The system processes one file at a time to ensure maximum throughput and data integrity.`
                    : "This file is next in line. Processing will begin momentarily."}
                </p>
              </StatusRegion>
              <div className="w-full space-y-2">
                <Progress
                  value={null}
                  aria-label="Queued log ingestion progress"
                  className="w-full"
                  trackClassName="h-1.5 w-full bg-white/5 rounded-full overflow-hidden border border-white/5 relative"
                  indicatorClassName="h-full w-full bg-gradient-to-r from-transparent via-amber-500/60 to-transparent animate-shimmer absolute inset-0"
                />
                <p className="text-xs text-amber-400/60 font-bold uppercase tracking-widest text-center">
                  {activeJob.total_lines > 0
                    ? `${activeJob.total_lines.toLocaleString()} lines ready to index`
                    : "Counting lines..."}
                </p>
              </div>
            </>
          ) : (
            <>
              <div className="relative" aria-hidden="true">
                <div className="absolute -inset-4 bg-primary/20 rounded-full blur-2xl animate-pulse" />
                <div className="relative bg-bg-surface border border-border shadow-2xl rounded-2xl p-6">
                  <Sparkles className="size-12 text-primary animate-pulse" />
                </div>
              </div>
              <StatusRegion variant="unstyled" className="space-y-2">
                <h3 className="text-xl font-bold text-text-primary animate-pulse">
                  {isIndexing ? "Indexing Dataset..." : "Retrieving logs..."}
                </h3>
                <p className="text-sm text-text-muted leading-relaxed">
                  {isIndexing
                    ? "Building database indices and mapping patterns for the complete file. Almost ready."
                    : "Hydrating log records from storage."}
                </p>
              </StatusRegion>
              {isIndexing && (
                <div className="w-full space-y-3">
                  {activeJob ? (
                    <>
                      <div className="flex justify-between text-xs font-bold uppercase tracking-widest text-text-muted">
                        <span>
                          {activeJob.processed_lines.toLocaleString()} /{" "}
                          {activeJob.total_lines.toLocaleString()} lines
                        </span>
                        <span className="text-primary">{indexingPercent}%</span>
                      </div>
                      <Progress
                        value={hasKnownTotal ? indexingPercent : null}
                        aria-label="Log dataset indexing progress"
                        className="w-full"
                        trackClassName="h-1.5 w-full bg-white/5 rounded-full overflow-hidden border border-white/5"
                        indicatorClassName="h-full bg-primary transition-all duration-500 ease-out shadow-[0_0_10px_rgba(34,197,94,0.5)]"
                      />
                    </>
                  ) : (
                    <>
                      <div className="flex justify-between text-xs font-bold uppercase tracking-widest text-text-muted">
                        <span>Preparing Ingestion...</span>
                      </div>
                      <Progress
                        value={null}
                        aria-label="Preparing log ingestion"
                        className="w-full"
                        trackClassName="h-1.5 w-full bg-white/5 rounded-full overflow-hidden border border-white/5 relative"
                        indicatorClassName="h-full w-full bg-gradient-to-r from-transparent via-primary/80 to-transparent animate-shimmer absolute inset-0"
                      />
                    </>
                  )}
                </div>
              )}
            </>
          )}
        </div>
        {(isQueued || isIndexing) && (
          <div className="mt-12 flex items-center gap-6 text-xs font-bold uppercase tracking-widest text-text-muted">
            <div className="flex items-center gap-1.5">
              <Download className="size-3" aria-hidden="true" /> local files
            </div>
            <div aria-hidden="true" className="w-1 h-1 rounded-full bg-current" />
            <div className="flex items-center gap-1.5">
              <Rocket className="size-3" aria-hidden="true" /> live streams
            </div>
            <div aria-hidden="true" className="w-1 h-1 rounded-full bg-current" />
            <div className="flex items-center gap-1.5">
              <Sparkles className="size-3" aria-hidden="true" /> ssh tailing
            </div>
          </div>
        )}
      </div>
    );
  }

  if (isEmpty) {
    if (hasActiveFilters) {
      return (
        <div className="absolute inset-0 flex flex-col items-center justify-center p-8 text-center animate-in fade-in zoom-in-95 duration-300 relative overflow-hidden">
          <GridPattern width={24} height={24} className="opacity-30" dotSize={1} />
          <div className="relative mb-6 z-10" aria-hidden="true">
            <div className="absolute -inset-4 bg-amber-500/10 rounded-full blur-2xl" />
            <div className="relative bg-bg-surface border border-border shadow-2xl rounded-2xl p-6">
              <Filter className="size-12 text-amber-400" />
            </div>
          </div>
          <StatusRegion variant="unstyled" className="z-10">
            <h3 className="text-xl font-bold text-text-primary">No logs match active filters</h3>
            <p className="text-sm text-text-muted mt-2 max-w-[340px] leading-relaxed">
              {searchQuery ? `No results found matching query "${searchQuery}". ` : ""}
              Adjust or clear your active filters to display matching log records.
            </p>
          </StatusRegion>
          <Button
            onClick={onClearFilters}
            variant="outline"
            className="mt-6 px-6 py-2.5 rounded-xl border-border/80 hover:bg-white/5 text-text-primary font-semibold transition-all active:scale-95 z-10"
          >
            Clear Filters
          </Button>
        </div>
      );
    }

    return (
      <div className="absolute inset-0 flex flex-col items-center justify-center p-8 text-center animate-in fade-in zoom-in-95 duration-500 relative overflow-hidden">
        <GridPattern width={24} height={24} className="opacity-35" dotSize={1} />
        <div className="relative mb-6 z-10" aria-hidden="true">
          <div className="absolute -inset-4 bg-primary/10 rounded-full blur-2xl animate-pulse" />
          <div className="relative bg-bg-surface border border-border shadow-2xl rounded-2xl p-6">
            <FileUp className="size-12 text-primary" />
          </div>
        </div>
        <h3 className="text-xl font-bold text-text-primary z-10">No logs detected</h3>
        <p className="text-sm text-text-muted mt-2 max-w-[280px] leading-relaxed z-10">
          This workspace is currently empty. Connect a data source or upload a log file to begin
          analysis.
        </p>
        <Button
          onClick={onImport}
          className="mt-8 px-8 py-6 rounded-2xl font-bold shadow-xl shadow-primary/20 transition-all active:scale-95 group z-10"
        >
          <Rocket
            className="size-5 mr-2 group-hover:-translate-y-0.5 transition-transform duration-200 ease-out"
            aria-hidden="true"
          />
          Import First Log
        </Button>
        <div className="mt-12 flex items-center gap-6 text-xs font-bold uppercase tracking-widest text-text-muted z-10">
          <div className="flex items-center gap-1.5">
            <Download className="size-3" aria-hidden="true" /> local files
          </div>
          <div aria-hidden="true" className="w-1 h-1 rounded-full bg-current" />
          <div className="flex items-center gap-1.5">
            <Rocket className="size-3" aria-hidden="true" /> live streams
          </div>
          <div aria-hidden="true" className="w-1 h-1 rounded-full bg-current" />
          <div className="flex items-center gap-1.5">
            <Sparkles className="size-3" aria-hidden="true" /> ssh tailing
          </div>
        </div>
      </div>
    );
  }

  return null;
}
