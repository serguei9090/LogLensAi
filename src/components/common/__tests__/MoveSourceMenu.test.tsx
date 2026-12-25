import {
  MoveSourceMenu,
  findSourceParentFolderId,
  flattenFolders,
} from "@/components/common/MoveSourceMenu";
import { SourceItem } from "@/components/common/SourceItem";
import { LiveAnnouncerProvider } from "@/components/ui/live-announcer";
import { ExplorerView } from "@/features/investigation/ExplorerView";
import { type HierarchyNode, type LogSource, useWorkspaceStore } from "@/store/workspaceStore";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const rootSource: LogSource = {
  id: "src-root",
  name: "app.log",
  type: "local",
  path: "/var/log/app.log",
};

const nestedSource: LogSource = {
  id: "src-nested",
  name: "api.log",
  type: "local",
  path: "/var/log/api.log",
};

const sampleHierarchy: HierarchyNode = {
  id: "root",
  name: "Root",
  type: "folder",
  sources: [rootSource],
  children: [
    {
      id: "folder-prod",
      name: "Production",
      type: "folder",
      sources: [nestedSource],
      children: [
        {
          id: "folder-edge",
          name: "Edge",
          type: "folder",
          sources: [],
          children: [],
        },
      ],
    },
    {
      id: "folder-staging",
      name: "Staging",
      type: "folder",
      sources: [],
      children: [],
    },
  ],
};

describe("MoveSourceMenu helpers", () => {
  it("flattens Workspace root and nested folders in depth-first order", () => {
    expect(flattenFolders(sampleHierarchy)).toEqual([
      { id: null, name: "Workspace root", depth: 0 },
      { id: "folder-prod", name: "Production", depth: 1 },
      { id: "folder-edge", name: "Edge", depth: 2 },
      { id: "folder-staging", name: "Staging", depth: 1 },
    ]);
  });

  it("finds the current parent folder id for root and nested sources", () => {
    expect(findSourceParentFolderId(sampleHierarchy, "src-root")).toBeNull();
    expect(findSourceParentFolderId(sampleHierarchy, "src-nested")).toBe("folder-prod");
    expect(findSourceParentFolderId(sampleHierarchy, "missing")).toBeUndefined();
  });
});

describe("MoveSourceMenu & integrations", () => {
  const moveSourceMock = vi.fn();

  beforeEach(() => {
    vi.useFakeTimers();
    moveSourceMock.mockReset().mockResolvedValue(undefined);
    useWorkspaceStore.setState({
      activeWorkspaceId: "ws-1",
      workspaces: [
        {
          id: "ws-1",
          name: "Main Workspace",
          sources: [rootSource, nestedSource],
          hierarchy: sampleHierarchy,
          activeSourceId: rootSource.id,
          activeFolderId: null,
          createdAt: "2026-01-01T00:00:00.000Z",
        },
      ],
      moveSource: moveSourceMock,
    });
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("lists Workspace root and all folders, disables current parent, calls moveSource, and announces move", async () => {
    render(
      <LiveAnnouncerProvider>
        <MoveSourceMenu source={rootSource} mode="standalone" />
      </LiveAnnouncerProvider>,
    );

    const trigger = screen.getByRole("button", { name: "Move app.log to folder" });
    fireEvent.click(trigger);

    const rootItem = screen.getByRole("menuitem", { name: /Workspace root/i });
    const prodItem = screen.getByRole("menuitem", { name: /Production/i });
    const edgeItem = screen.getByRole("menuitem", { name: /Edge/i });
    const stagingItem = screen.getByRole("menuitem", { name: /Staging/i });

    expect(rootItem.getAttribute("aria-disabled")).toBe("true");
    expect(prodItem.getAttribute("aria-disabled")).not.toBe("true");
    expect(edgeItem.getAttribute("aria-disabled")).not.toBe("true");
    expect(stagingItem.getAttribute("aria-disabled")).not.toBe("true");

    await act(async () => {
      fireEvent.click(edgeItem);
      await Promise.resolve();
    });

    expect(moveSourceMock).toHaveBeenCalledWith("src-root", "folder-edge");

    act(() => {
      vi.advanceTimersByTime(30);
    });
    expect(screen.getByTestId("live-announcer-polite").textContent).toBe("Moved app.log to Edge.");
  });

  it("wires MoveSourceMenu into SourceItem HoverActionBar", async () => {
    render(
      <LiveAnnouncerProvider>
        <SourceItem
          source={nestedSource}
          active={false}
          onClick={vi.fn()}
          onDelete={vi.fn()}
          onRename={vi.fn()}
          isRenaming={false}
          onRenamingChange={vi.fn()}
        />
      </LiveAnnouncerProvider>,
    );

    const moveTrigger = screen.getByRole("button", { name: "Move api.log to folder" });
    fireEvent.click(moveTrigger);

    // Current folder (Production) is disabled; Workspace root is enabled
    const prodItem = screen.getByRole("menuitem", { name: /Production/i });
    const rootItem = screen.getByRole("menuitem", { name: /Workspace root/i });
    expect(prodItem.getAttribute("aria-disabled")).toBe("true");
    expect(rootItem.getAttribute("aria-disabled")).not.toBe("true");

    await act(async () => {
      fireEvent.click(rootItem);
      await Promise.resolve();
    });

    expect(moveSourceMock).toHaveBeenCalledWith("src-nested", null);
  });

  it("wires MoveSourceMenu submenu into ExplorerView source dropdown menu", async () => {
    render(
      <LiveAnnouncerProvider>
        <ExplorerView
          folderId={null}
          hierarchy={sampleHierarchy}
          onSelectFolder={vi.fn()}
          onSelectSource={vi.fn()}
          workspaceName="Main Workspace"
        />
      </LiveAnnouncerProvider>,
    );

    const actionsBtn = screen.getByRole("button", { name: "Actions for source app.log" });
    fireEvent.click(actionsBtn);

    const moveSubTrigger = screen.getByRole("menuitem", { name: /Move to folder/i });
    fireEvent.click(moveSubTrigger);

    const stagingItem = screen.getByRole("menuitem", { name: /Staging/i });
    await act(async () => {
      fireEvent.click(stagingItem);
      await Promise.resolve();
    });

    expect(moveSourceMock).toHaveBeenCalledWith("src-root", "folder-staging");
    act(() => {
      vi.advanceTimersByTime(30);
    });
    expect(screen.getByTestId("live-announcer-polite").textContent).toBe(
      "Moved app.log to Staging.",
    );
  });
});
