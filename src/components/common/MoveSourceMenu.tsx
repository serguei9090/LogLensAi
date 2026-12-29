import { buttonVariants } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { useAnnounce } from "@/components/ui/live-announcer";
import { cn } from "@/lib/utils";
import {
  type HierarchyNode,
  type LogSource,
  selectActiveWorkspace,
  useWorkspaceStore,
} from "@/store/workspaceStore";
import { Check, Folder, FolderInput, Home } from "lucide-react";
import { useMemo } from "react";

export interface FolderDestination {
  readonly id: string | null;
  readonly name: string;
  readonly depth: number;
}

/**
 * Flattens a workspace hierarchy into Workspace root followed by all folders
 * in depth-first order with depth metadata for indentation.
 */
export function flattenFolders(hierarchy: HierarchyNode | undefined): FolderDestination[] {
  const result: FolderDestination[] = [{ id: null, name: "Workspace root", depth: 0 }];

  if (!hierarchy) {
    return result;
  }

  const visit = (nodes: HierarchyNode[], depth: number) => {
    for (const node of nodes) {
      result.push({ id: node.id, name: node.name, depth });
      if (node.children?.length) {
        visit(node.children, depth + 1);
      }
    }
  };

  if (hierarchy.children?.length) {
    visit(hierarchy.children, 1);
  }

  return result;
}

/**
 * Finds the current parent folder ID of a source within a hierarchy tree.
 * Returns `null` when the source is directly under Workspace root,
 * a folder ID string when nested inside a folder, or `undefined` if not found.
 */
export function findSourceParentFolderId(
  hierarchy: HierarchyNode | undefined,
  sourceId: string,
): string | null | undefined {
  if (!hierarchy) {
    return undefined;
  }

  if (hierarchy.sources?.some((s) => s.id === sourceId)) {
    return hierarchy.id === "root" ? null : hierarchy.id;
  }

  for (const child of hierarchy.children ?? []) {
    const found = findSourceParentFolderId(child, sourceId);
    if (found !== undefined) {
      return found;
    }
  }

  return undefined;
}

export interface MoveSourceMenuProps {
  readonly source: Pick<LogSource, "id" | "name">;
  /** Optional hierarchy override; defaults to the active workspace's hierarchy from store. */
  readonly hierarchy?: HierarchyNode;
  /**
   * - `"standalone"`: renders a self-contained DropdownMenu with an icon button trigger (e.g. inside HoverActionBar).
   * - `"submenu"`: renders a DropdownMenuSub inside an existing DropdownMenuContent (e.g. inside ExplorerView).
   */
  readonly mode?: "standalone" | "submenu";
  /** Optional className for the standalone trigger button. */
  readonly triggerClassName?: string;
}

/**
 * Accessible single-pointer and keyboard menu to move a log source to Workspace root
 * or any folder in the active workspace hierarchy, satisfying WCAG 2.2 SC 2.5.7
 * (Dragging Movements) and SC 2.1.1 (Keyboard).
 */
export function MoveSourceMenu({
  source,
  hierarchy: hierarchyProp,
  mode = "standalone",
  triggerClassName,
}: MoveSourceMenuProps) {
  const activeWorkspace = useWorkspaceStore(selectActiveWorkspace);
  const moveSource = useWorkspaceStore((state) => state.moveSource);
  const { announce } = useAnnounce();

  const hierarchy = hierarchyProp ?? activeWorkspace?.hierarchy;

  const destinations = useMemo(() => flattenFolders(hierarchy), [hierarchy]);
  const currentParentId = useMemo(
    () => findSourceParentFolderId(hierarchy, source.id),
    [hierarchy, source.id],
  );

  const handleMove = async (destination: FolderDestination) => {
    if (destination.id === currentParentId) {
      return;
    }
    try {
      await moveSource(source.id, destination.id);
      announce(`Moved ${source.name} to ${destination.name}.`, {
        politeness: "polite",
        force: true,
      });
    } catch (err) {
      console.error("[MoveSourceMenu] Failed to move source:", err);
      announce(`Failed to move ${source.name} to ${destination.name}.`, {
        politeness: "assertive",
        force: true,
      });
    }
  };

  const menuItems = destinations.map((dest) => {
    const isCurrent = dest.id === currentParentId;
    return (
      <DropdownMenuItem
        key={dest.id ?? "__workspace_root__"}
        disabled={isCurrent}
        onClick={(e) => {
          e.stopPropagation();
          void handleMove(dest);
        }}
        style={{ paddingLeft: `${8 + dest.depth * 14}px` }}
        className="min-h-7 py-1.5 pr-2 text-xs gap-2"
      >
        {dest.id === null ? (
          <Home className="size-3.5 shrink-0 text-text-muted" aria-hidden="true" />
        ) : (
          <Folder className="size-3.5 shrink-0 text-primary/80" aria-hidden="true" />
        )}
        <span className="truncate flex-1">{dest.name}</span>
        {isCurrent && (
          <Check className="size-3.5 shrink-0 text-primary" aria-label="Current folder" />
        )}
      </DropdownMenuItem>
    );
  });

  if (mode === "submenu") {
    return (
      <DropdownMenuSub>
        <DropdownMenuSubTrigger className="min-h-7 py-1.5 text-sm gap-2">
          <FolderInput className="size-3.5 shrink-0" aria-hidden="true" />
          <span>Move to folder</span>
        </DropdownMenuSubTrigger>
        <DropdownMenuSubContent className="min-w-44 bg-bg-surface border-border-subtle">
          {menuItems}
        </DropdownMenuSubContent>
      </DropdownMenuSub>
    );
  }

  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        aria-label={`Move ${source.name} to folder`}
        title={`Move ${source.name} to folder`}
        onClick={(e) => e.stopPropagation()}
        className={cn(
          buttonVariants({ variant: "ghost", size: "icon-xs" }),
          "h-6 w-6 text-text-muted hover:text-primary transition-colors",
          triggerClassName,
        )}
      >
        <FolderInput className="h-3 w-3" aria-hidden="true" />
      </DropdownMenuTrigger>
      <DropdownMenuContent
        align="end"
        side="bottom"
        className="min-w-44 w-auto bg-bg-surface border-border-subtle"
        onClick={(e) => e.stopPropagation()}
      >
        {menuItems}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
