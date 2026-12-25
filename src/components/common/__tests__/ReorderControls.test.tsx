import { ReorderControls } from "@/components/common/ReorderControls";
import { LiveAnnouncerProvider } from "@/components/ui/live-announcer";
import { ColumnManagerSidebar } from "@/features/investigation/ColumnManagerSidebar";
import { useUIStore } from "@/store/uiStore";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

describe("ReorderControls", () => {
  it("renders Move Up and Move Down buttons with boundary disabled states and click handlers", () => {
    const onMoveUp = vi.fn();
    const onMoveDown = vi.fn();

    const { rerender } = render(
      <ReorderControls
        itemLabel="ID column"
        canMoveUp={false}
        canMoveDown={true}
        onMoveUp={onMoveUp}
        onMoveDown={onMoveDown}
      />,
    );

    const upBtn = screen.getByRole("button", { name: "Move ID column up" });
    const downBtn = screen.getByRole("button", { name: "Move ID column down" });

    expect(upBtn).toHaveProperty("disabled", true);
    expect(downBtn).toHaveProperty("disabled", false);

    fireEvent.click(upBtn);
    expect(onMoveUp).not.toHaveBeenCalled();

    fireEvent.click(downBtn);
    expect(onMoveDown).toHaveBeenCalledTimes(1);

    rerender(
      <ReorderControls
        itemLabel="Actions column"
        canMoveUp={true}
        canMoveDown={false}
        onMoveUp={onMoveUp}
        onMoveDown={onMoveDown}
      />,
    );

    expect(screen.getByRole("button", { name: "Move Actions column up" })).toHaveProperty(
      "disabled",
      false,
    );
    expect(screen.getByRole("button", { name: "Move Actions column down" })).toHaveProperty(
      "disabled",
      true,
    );
  });
});

describe("ColumnManagerSidebar accessibility", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    useUIStore.setState({
      columnManagerCollapsed: false,
      columnOrder: ["id", "timestamp", "level", "message"],
      visibleColumns: {
        id: true,
        timestamp: true,
        level: true,
        message: true,
      },
      customColumns: [],
    });
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("renders focusable drag handle buttons, accessible Checkboxes, and single-pointer Move Up/Down buttons with live announcements", () => {
    render(
      <LiveAnnouncerProvider>
        <ColumnManagerSidebar />
      </LiveAnnouncerProvider>,
    );

    // Focusable drag handles are native buttons
    const idDragHandle = screen.getByRole("button", { name: "Drag to reorder ID column" });
    expect(idDragHandle.tagName).toBe("BUTTON");
    expect(idDragHandle.className).toContain("focus-ring");

    // Shared Checkbox toggles visibility with visible focus ring
    const timestampCheckbox = screen.getByRole("checkbox", {
      name: "Timestamp",
    });
    expect(timestampCheckbox.className).toContain("focus-visible:ring-ring/50");
    expect(useUIStore.getState().visibleColumns.timestamp).toBe(true);
    fireEvent.click(timestampCheckbox);
    expect(useUIStore.getState().visibleColumns.timestamp).toBe(false);

    // Boundary buttons are disabled at top and bottom
    expect(screen.getByRole("button", { name: "Move ID column up" })).toHaveProperty(
      "disabled",
      true,
    );
    expect(screen.getByRole("button", { name: "Move Message column down" })).toHaveProperty(
      "disabled",
      true,
    );

    // Move Timestamp up via single-pointer button (no drag events)
    const moveTimestampUp = screen.getByRole("button", { name: "Move Timestamp column up" });
    fireEvent.click(moveTimestampUp);
    expect(useUIStore.getState().columnOrder).toEqual(["timestamp", "id", "level", "message"]);

    // Live region announces the new position
    act(() => {
      vi.advanceTimersByTime(30);
    });
    expect(screen.getByTestId("live-announcer-polite").textContent).toBe(
      "Moved Timestamp column to position 1 of 4.",
    );

    // Now Timestamp is first, so its Move Up button is disabled
    expect(screen.getByRole("button", { name: "Move Timestamp column up" })).toHaveProperty(
      "disabled",
      true,
    );
    expect(screen.getByRole("button", { name: "Move ID column up" })).toHaveProperty(
      "disabled",
      false,
    );
  });
});
