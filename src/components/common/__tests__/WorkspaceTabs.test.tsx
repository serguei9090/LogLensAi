import { WorkspaceTabs } from "@/components/common/WorkspaceTabs";
import type { LogSource } from "@/store/workspaceStore";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

const mockSources: LogSource[] = [
  { id: "src-1", name: "api.log", path: "/var/log/api.log", type: "local" },
  { id: "src-2", name: "worker.log", path: "/var/log/worker.log", type: "local" },
  { id: "src-3", name: "merged-stream", path: "fusion://merged", type: "fusion" },
];

describe("WorkspaceTabs accessibility and keyboard navigation", () => {
  it("renders only role='tab' items inside role='tablist' and places action buttons in an adjacent toolbar", () => {
    render(
      <WorkspaceTabs
        sources={mockSources}
        activeSourceId="src-1"
        activeWorkspaceId="ws-1"
        onSelectSource={vi.fn()}
        onRenameSource={vi.fn()}
        onDuplicateSource={vi.fn()}
        onRemoveSource={vi.fn()}
      />,
    );

    const tablist = screen.getByRole("tablist", { name: /Log source tabs/i });
    const tabs = screen.getAllByRole("tab");
    expect(tabs).toHaveLength(3);

    // Every direct interactive child inside tablist is a tab; no nested buttons or inputs
    for (const child of Array.from(tablist.children)) {
      expect(child.getAttribute("role")).toBe("tab");
      expect(child.querySelector("button")).toBeNull();
      expect(child.querySelector("input")).toBeNull();
    }

    const toolbar = screen.getByRole("toolbar", { name: /Actions for api\.log/i });
    expect(tablist.contains(toolbar)).toBe(false);
    expect(screen.getByLabelText("Rename api.log")).toBeDefined();
    expect(screen.getByLabelText("Duplicate api.log view")).toBeDefined();
    expect(screen.getByLabelText("Remove api.log")).toBeDefined();
  });

  it("supports ArrowRight, ArrowLeft, Home, and End keyboard navigation across tabs", async () => {
    const onSelectSource = vi.fn();
    render(
      <WorkspaceTabs
        sources={mockSources}
        activeSourceId="src-1"
        activeWorkspaceId="ws-1"
        onSelectSource={onSelectSource}
      />,
    );

    const tabs = screen.getAllByRole("tab");
    act(() => {
      tabs[0].focus();
    });
    expect(document.activeElement).toBe(tabs[0]);

    fireEvent.keyDown(tabs[0], { key: "ArrowRight" });
    await waitFor(() => {
      expect(tabs[1].getAttribute("tabindex")).toBe("0");
      expect(document.activeElement).toBe(tabs[1]);
    });

    fireEvent.keyDown(tabs[1], { key: "End" });
    await waitFor(() => {
      expect(tabs[2].getAttribute("tabindex")).toBe("0");
      expect(document.activeElement).toBe(tabs[2]);
    });

    fireEvent.keyDown(tabs[2], { key: "ArrowLeft" });
    await waitFor(() => {
      expect(tabs[1].getAttribute("tabindex")).toBe("0");
      expect(document.activeElement).toBe(tabs[1]);
    });

    fireEvent.keyDown(tabs[1], { key: "Home" });
    await waitFor(() => {
      expect(tabs[0].getAttribute("tabindex")).toBe("0");
      expect(document.activeElement).toBe(tabs[0]);
    });
  });

  it("renders inline rename input outside role='tab' and role='tablist' and supports Enter/Escape", () => {
    const onRenameSource = vi.fn();
    render(
      <WorkspaceTabs
        sources={mockSources}
        activeSourceId="src-1"
        activeWorkspaceId="ws-1"
        onSelectSource={vi.fn()}
        onRenameSource={onRenameSource}
      />,
    );

    const tablist = screen.getByRole("tablist", { name: /Log source tabs/i });
    fireEvent.click(screen.getByLabelText("Rename api.log"));

    const renameInput = screen.getByLabelText("Rename api.log") as HTMLInputElement;
    expect(renameInput.tagName).toBe("INPUT");
    expect(tablist.contains(renameInput)).toBe(false);
    expect(renameInput.closest('[role="tab"]')).toBeNull();

    // Cancel with Escape should not save
    fireEvent.change(renameInput, { target: { value: "ignored.log" } });
    fireEvent.keyDown(renameInput, { key: "Escape" });
    expect(onRenameSource).not.toHaveBeenCalled();

    // Re-open and confirm with Enter
    fireEvent.click(screen.getByLabelText("Rename api.log"));
    const secondInput = screen.getByLabelText("Rename api.log") as HTMLInputElement;
    fireEvent.change(secondInput, { target: { value: "gateway.log" } });
    fireEvent.keyDown(secondInput, { key: "Enter" });
    expect(onRenameSource).toHaveBeenCalledWith("ws-1", "src-1", "gateway.log");
  });
});
