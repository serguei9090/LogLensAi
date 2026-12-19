import { FacetList } from "@/components/common/FacetList";
import { Button } from "@/components/ui/button";
import { ScrollArea } from "@/components/ui/scroll-area";
import { cn } from "@/lib/utils";
import { useInvestigationStore } from "@/store/investigationStore";
import { useUIStore } from "@/store/uiStore";
import { motion } from "framer-motion";
import { FilterX, Loader2, PanelLeftClose } from "lucide-react";

interface FacetSidebarProps {
  isLoading?: boolean;
}

export function FacetSidebar({ isLoading = false }: Readonly<FacetSidebarProps>) {
  const { filters, setFilters } = useInvestigationStore();
  const { facetSidebarCollapsed, toggleFacetSidebar } = useUIStore();

  const clearFacetFilters = () => {
    setFilters(filters.filter((f) => !f.field.startsWith("facets.") && f.field !== "level"));
  };

  const hasFacetFilters = filters.some((f) => f.field.startsWith("facets.") || f.field === "level");

  return (
    <motion.div
      initial={false}
      animate={{
        width: facetSidebarCollapsed ? 0 : 256,
        opacity: facetSidebarCollapsed ? 0 : 1,
        marginRight: 0,
      }}
      transition={{ type: "spring", stiffness: 400, damping: 40 }}
      className={cn(
        "border-r border-border-subtle bg-bg-app flex flex-col h-full overflow-hidden select-none relative",
        facetSidebarCollapsed ? "pointer-events-none" : "",
      )}
    >
      <div className="h-12 border-b border-border-subtle flex items-center justify-between px-4 shrink-0">
        <div className="flex items-center gap-2">
          <span className="text-xs font-semibold text-text-secondary uppercase tracking-wider whitespace-nowrap">
            Log Facets
          </span>
          {isLoading && <Loader2 className="h-3 w-3 text-primary animate-spin" />}
        </div>
        <div className="flex items-center gap-1">
          {hasFacetFilters && (
            <Button
              variant="ghost"
              size="icon"
              aria-label="Clear Facet Filters"
              onClick={clearFacetFilters}
              className="h-7 w-7 text-text-muted hover:text-primary hover:bg-primary/10 transition-colors"
              title="Clear Facet Filters"
            >
              <FilterX className="h-3.5 w-3.5" />
            </Button>
          )}
          <Button
            variant="ghost"
            size="icon"
            aria-label="Collapse Facets"
            onClick={toggleFacetSidebar}
            className="h-7 w-7 text-text-muted hover:text-primary hover:bg-primary/10 transition-colors"
            title="Collapse Facets"
          >
            <PanelLeftClose className="h-3.5 w-3.5" />
          </Button>
        </div>
      </div>

      <ScrollArea className="flex-1">
        <FacetList isLoading={isLoading} />
      </ScrollArea>
    </motion.div>
  );
}
