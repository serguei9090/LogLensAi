// Assume Role: Frontend Engineer (@frontend)

import type { NavTab } from "@/App";
import { flattenFolders } from "@/components/common/MoveSourceMenu";
import { useAnnounce } from "@/components/ui/live-announcer";
import { TooltipProvider } from "@/components/ui/tooltip";
import { callSidecar } from "@/lib/hooks/useSidecarBridge";
import { type IngestionJob, useIngestionStore } from "@/store/ingestion";
import type { Workspace } from "@/store/workspaceStore";
import { useWorkspaceStore } from "@/store/workspaceStore";
import {
  DndContext,
  type DragEndEvent,
  KeyboardSensor,
  PointerSensor,
  useSensor,
  useSensors,
} from "@dnd-kit/core";
import { restrictToWindowEdges } from "@dnd-kit/modifiers";
import { type ReactNode, useEffect } from "react";
import { type DiagnosticData, DiagnosticSidebar } from "./DiagnosticSidebar";
import { Sidebar } from "./Sidebar";

interface AppLayoutProps {
  readonly workspaces: readonly Workspace[];
  readonly activeWorkspaceId: string;
  readonly onWorkspaceSelect: (id: string) => void;
  readonly onWorkspaceCreate: (name: string) => void;
  readonly onWorkspaceRename?: (id: string, name: string) => void;
  readonly onWorkspaceDelete?: (id: string) => void;
  readonly activeNav: NavTab;
  readonly onNavSelect: (nav: NavTab) => void;
  readonly children: ReactNode;
  readonly diagnosticOpen: boolean;
  readonly onDiagnosticClose: () => void;
  readonly diagnosticData: DiagnosticData | null;
  readonly diagnosticLoading: boolean;
  readonly activeFolderId?: string | null;
}

class CustomPointerSensor extends PointerSensor {
  static readonly activators = [
    {
      eventName: "onPointerDown" as const,
      handler: ({ nativeEvent }: { nativeEvent: PointerEvent }) => {
        let target = nativeEvent.target as HTMLElement | null;
        while (target) {
          if (["BUTTON", "INPUT", "TEXTAREA", "SELECT", "OPTION"].includes(target.tagName)) {
            return false;
          }
          target = target.parentElement;
        }
        return true;
      },
    },
  ];
}

const POINTER_SENSOR_OPTIONS = {
  activationConstraint: {
    distance: 10,
  },
};

export function AppLayout({
  workspaces,
  activeWorkspaceId,
  onWorkspaceSelect,
  onWorkspaceCreate,
  onWorkspaceRename,
  onWorkspaceDelete,
  activeNav,
  onNavSelect,
  children,
  diagnosticOpen,
  onDiagnosticClose,
  diagnosticData,
  diagnosticLoading,
  activeFolderId,
}: AppLayoutProps) {
  const moveSource = useWorkspaceStore((state) => state.moveSource);
  const { announce } = useAnnounce();

  const pointerSensor = useSensor(CustomPointerSensor, POINTER_SENSOR_OPTIONS);
  const keyboardSensor = useSensor(KeyboardSensor);
  const sensors = useSensors(pointerSensor, keyboardSensor);

  // Restore ingestion state from sidecar on mount and workspace switch
  useEffect(() => {
    if (!activeWorkspaceId) {
      return;
    }

    const restoreIngestionState = async () => {
      try {
        const fetchedJobs = await callSidecar<IngestionJob[]>({
          method: "get_ingestion_jobs",
          params: { workspace_id: activeWorkspaceId },
          silent: true,
        });

        if (!fetchedJobs || fetchedJobs.length === 0) {
          return;
        }

        const store = useIngestionStore.getState();

        for (const job of fetchedJobs) {
          if (job.status === "queued" || job.status === "pending" || job.status === "processing") {
            store.addOrUpdateJob(job);
            store.startIngestion(job.source_id);

            if (job.status === "queued" || job.status === "pending") {
              store.addTransitioningSource(job.source_id);
            }
            if (job.status === "processing") {
              store.removeTransitioningSource(job.source_id);
            }
          }
        }

        const hasActiveJobs = fetchedJobs.some(
          (j) => j.status === "queued" || j.status === "pending" || j.status === "processing",
        );
        if (hasActiveJobs) {
          store.startPolling(activeWorkspaceId);
        }

        console.log(`[AppLayout] Restored ${fetchedJobs.length} ingestion jobs from sidecar`);
      } catch (err) {
        console.error("[AppLayout] Failed to restore ingestion state:", err);
      }
    };

    restoreIngestionState();
  }, [activeWorkspaceId]);

  const handleDragEnd = (event: DragEndEvent) => {
    const { active, over } = event;
    if (over) {
      const sourceId = (active.id as string).replace(/^(sidebar-source-|explorer-source-)/, "");
      const rawOverId = over.id as string;
      const targetFolderId =
        rawOverId === "root" || rawOverId === "sidebar-folder-root"
          ? null
          : rawOverId.replace(/^(sidebar-folder-|explorer-folder-)/, "");

      const activeWorkspace = workspaces.find((w) => w.id === activeWorkspaceId);
      const sourceName =
        activeWorkspace?.sources.find((s) => s.id === sourceId)?.name ?? "Log source";
      const targetName =
        targetFolderId === null
          ? "Workspace root"
          : (flattenFolders(activeWorkspace?.hierarchy).find((f) => f.id === targetFolderId)
              ?.name ?? "folder");

      void moveSource(sourceId, targetFolderId).then(() => {
        announce(`Moved ${sourceName} to ${targetName}.`, {
          politeness: "polite",
          force: true,
        });
      });
    }
  };

  return (
    <TooltipProvider delay={0}>
      <DndContext sensors={sensors} modifiers={[restrictToWindowEdges]} onDragEnd={handleDragEnd}>
        {/* OPTIMIZATION 1: Force Hardware acceleration context across the application frame */}
        <div
          className="flex h-screen w-full bg-bg-app overflow-hidden relative font-sans"
          style={{
            transform: "translate3d(0,0,0)",
            backfaceVisibility: "hidden",
            willChange: "transform",
          }}
        >
          <Sidebar
            workspaces={workspaces}
            activeWorkspaceId={activeWorkspaceId}
            onWorkspaceSelect={onWorkspaceSelect}
            onWorkspaceCreate={onWorkspaceCreate}
            onWorkspaceRename={onWorkspaceRename}
            onWorkspaceDelete={onWorkspaceDelete}
            activeNav={activeNav}
            onNavSelect={onNavSelect}
            activeFolderId={activeFolderId}
          />

          {/* OPTIMIZATION 2: Apply layout boundaries specifically targeting sub-renders (Charts & Logs) */}
          <main
            className="flex-1 flex flex-col min-w-0 relative h-full bg-bg-base"
            style={{
              transform: "translate3d(0,0,0)",
              backfaceVisibility: "hidden",
              contain: "strict", // Prevents child chart calculations from forcing tree-wide paint updates
            }}
          >
            {children}
          </main>

          <DiagnosticSidebar
            open={diagnosticOpen}
            onClose={onDiagnosticClose}
            data={diagnosticData}
            loading={diagnosticLoading}
          />
        </div>
      </DndContext>
    </TooltipProvider>
  );
}
