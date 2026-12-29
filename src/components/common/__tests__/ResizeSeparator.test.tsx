import { ResizeSeparator } from "@/components/common/ResizeSeparator";
import { LiveAnnouncerProvider } from "@/components/ui/live-announcer";
import { AIInvestigationSidebar } from "@/features/investigation/ai-sidebar/AIInvestigationSidebar";
import { TableHeader } from "@/features/investigation/log-table/components/TableHeader";
import { useAiStore } from "@/store/aiStore";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

function ControlledSeparator({
  initialValue = 180,
  min = 50,
  max = 600,
  defaultValue = 180,
  step = 24,
  shiftStep = 64,
  resizeEdge = "right" as "right" | "left",
  onChangeSpy,
}: {
  initialValue?: number;
  min?: number;
  max?: number;
  defaultValue?: number;
  step?: number;
  shiftStep?: number;
  resizeEdge?: "right" | "left";
  onChangeSpy?: (val: number) => void;
}) {
  const [value, setValue] = useState(initialValue);
  return (
    <LiveAnnouncerProvider>
      <ResizeSeparator
        label="Resize Timestamp column"
        value={value}
        min={min}
        max={max}
        defaultValue={defaultValue}
        step={step}
        shiftStep={shiftStep}
        resizeEdge={resizeEdge}
        onChange={(next) => {
          setValue(next);
          onChangeSpy?.(next);
        }}
      />
    </LiveAnnouncerProvider>
  );
}

describe("ResizeSeparator", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("exposes role=separator with live ARIA attributes and supports Arrow, Shift+Arrow, Home, and End keys", () => {
    const onChangeSpy = vi.fn();
    render(<ControlledSeparator initialValue={180} defaultValue={180} onChangeSpy={onChangeSpy} />);

    const separator = screen.getByRole("separator", { name: "Resize Timestamp column" });
    expect(separator.getAttribute("aria-orientation")).toBe("vertical");
    expect(separator.getAttribute("aria-valuemin")).toBe("50");
    expect(separator.getAttribute("aria-valuemax")).toBe("600");
    expect(separator.getAttribute("aria-valuenow")).toBe("180");
    expect(separator.getAttribute("aria-valuetext")).toBe("180 pixels");
    expect(separator.getAttribute("tabindex")).toBe("0");

    // ArrowRight widens by standard step (24)
    fireEvent.keyDown(separator, { key: "ArrowRight" });
    expect(onChangeSpy).toHaveBeenLastCalledWith(204);
    expect(separator.getAttribute("aria-valuenow")).toBe("204");

    // Shift+ArrowRight widens by shiftStep (64)
    fireEvent.keyDown(separator, { key: "ArrowRight", shiftKey: true });
    expect(onChangeSpy).toHaveBeenLastCalledWith(268);
    expect(separator.getAttribute("aria-valuenow")).toBe("268");

    // ArrowLeft narrows by standard step (24)
    fireEvent.keyDown(separator, { key: "ArrowLeft" });
    expect(onChangeSpy).toHaveBeenLastCalledWith(244);

    // End jumps to max (600)
    fireEvent.keyDown(separator, { key: "End" });
    expect(onChangeSpy).toHaveBeenLastCalledWith(600);
    expect(separator.getAttribute("aria-valuenow")).toBe("600");

    // Home resets to defaultValue (180)
    fireEvent.keyDown(separator, { key: "Home" });
    expect(onChangeSpy).toHaveBeenLastCalledWith(180);
    expect(separator.getAttribute("aria-valuenow")).toBe("180");

    // Live announcer receives polite status update
    act(() => {
      vi.advanceTimersByTime(30);
    });
    expect(screen.getByTestId("live-announcer-polite").textContent).toContain(
      "Resize Timestamp column: 180 pixels",
    );
  });

  it("inverts keyboard direction for left-edge resize handles (right-docked sidebar)", () => {
    const onChangeSpy = vi.fn();
    render(
      <ControlledSeparator
        initialValue={450}
        min={320}
        max={800}
        defaultValue={450}
        resizeEdge="left"
        onChangeSpy={onChangeSpy}
      />,
    );

    const separator = screen.getByRole("separator", { name: "Resize Timestamp column" });

    // Moving left edge to the left widens the sidebar
    fireEvent.keyDown(separator, { key: "ArrowLeft" });
    expect(onChangeSpy).toHaveBeenLastCalledWith(474);

    // Moving left edge to the right narrows the sidebar
    fireEvent.keyDown(separator, { key: "ArrowRight" });
    expect(onChangeSpy).toHaveBeenLastCalledWith(450);
  });

  it("opens single-pointer width popover on click without dragging and adjusts width via Narrower, Wider, and Reset", () => {
    const onChangeSpy = vi.fn();
    render(<ControlledSeparator initialValue={180} defaultValue={180} onChangeSpy={onChangeSpy} />);

    const separator = screen.getByRole("separator", { name: "Resize Timestamp column" });
    fireEvent.click(separator);

    const narrowerBtn = screen.getByRole("button", { name: "Narrower" });
    const widerBtn = screen.getByRole("button", { name: "Wider" });
    const resetBtn = screen.getByRole("button", { name: "Reset Resize Timestamp column" });

    expect(resetBtn).toHaveProperty("disabled", true);

    fireEvent.click(widerBtn);
    expect(onChangeSpy).toHaveBeenLastCalledWith(204);
    expect(resetBtn).toHaveProperty("disabled", false);

    fireEvent.click(narrowerBtn);
    expect(onChangeSpy).toHaveBeenLastCalledWith(180);

    fireEvent.click(widerBtn);
    fireEvent.click(resetBtn);
    expect(onChangeSpy).toHaveBeenLastCalledWith(180);
  });

  it("does not accidentally open the popover when dragging past the 4px threshold", () => {
    const onChangeSpy = vi.fn();
    render(<ControlledSeparator initialValue={180} defaultValue={180} onChangeSpy={onChangeSpy} />);

    const separator = screen.getByRole("separator", { name: "Resize Timestamp column" });

    fireEvent.pointerDown(separator, { button: 0, pointerId: 1, clientX: 100 });
    fireEvent.pointerMove(separator, { pointerId: 1, clientX: 120 });
    fireEvent.pointerUp(separator, { pointerId: 1, clientX: 120 });
    // Browser synthesizes a click after pointerup on the same element
    fireEvent.click(separator);

    expect(onChangeSpy).toHaveBeenLastCalledWith(200);
    expect(screen.queryByRole("button", { name: "Wider" })).toBeNull();

    // A subsequent genuine click (without dragging) opens the popover
    act(() => {
      vi.advanceTimersByTime(10);
    });
    fireEvent.click(separator);
    expect(screen.getByRole("button", { name: "Wider" })).toBeDefined();
  });

  it("integrates into TableHeader for resizable columns with 50px min, 24px step, and 64px shift step", () => {
    const onColumnResize = vi.fn();
    render(
      <table>
        <TableHeader
          gridTemplateColumns="12px 80px 180px 1fr 100px"
          activeVisibleColumns={["id", "timestamp", "message", "actions"]}
          selectedLogIds={[]}
          totalLogsCount={1}
          onToggleSelectAll={vi.fn()}
          getColumnLabel={(col) => col.toUpperCase()}
          getColumnWidth={(col) => (col === "id" ? 60 : 180)}
          getDefaultColumnWidth={(col) => (col === "id" ? 80 : 180)}
          onSort={vi.fn()}
          sortBy="timestamp"
          sortOrder="desc"
          onColumnResize={onColumnResize}
        />
      </table>,
    );

    // Resizable columns expose separator; message and actions do not
    const idSep = screen.getByRole("separator", { name: "Resize ID column" });
    expect(screen.getByRole("separator", { name: "Resize TIMESTAMP column" })).toBeDefined();
    expect(screen.queryByRole("separator", { name: /MESSAGE/ })).toBeNull();
    expect(screen.queryByRole("separator", { name: /ACTIONS/ })).toBeNull();

    // ArrowLeft clamps at 50px minimum (60 - 24 -> 50)
    fireEvent.keyDown(idSep, { key: "ArrowLeft" });
    expect(onColumnResize).toHaveBeenLastCalledWith("id", 50);

    // Shift+ArrowRight widens by 64px (60 + 64 -> 124)
    fireEvent.keyDown(idSep, { key: "ArrowRight", shiftKey: true });
    expect(onColumnResize).toHaveBeenLastCalledWith("id", 124);
  });

  it("integrates into AIInvestigationSidebar within 320px to 800px bounds", () => {
    useAiStore.setState({
      isSidebarOpen: true,
      sidebarWidth: 450,
      messages: [],
      sessions: [],
      currentSessionId: null,
    });

    render(
      <LiveAnnouncerProvider>
        <AIInvestigationSidebar />
      </LiveAnnouncerProvider>,
    );

    const separator = screen.getByRole("separator", { name: "Resize AI Investigation Sidebar" });
    expect(separator.getAttribute("aria-valuemin")).toBe("320");
    expect(separator.getAttribute("aria-valuemax")).toBe("800");
    expect(separator.getAttribute("aria-valuenow")).toBe("450");

    // ArrowLeft widens the right-docked sidebar
    fireEvent.keyDown(separator, { key: "ArrowLeft" });
    expect(useAiStore.getState().sidebarWidth).toBe(474);

    // Home resets to 450
    fireEvent.keyDown(separator, { key: "Home" });
    expect(useAiStore.getState().sidebarWidth).toBe(450);

    // Click opens popover and Wider increases width
    fireEvent.click(separator);
    fireEvent.click(screen.getByRole("button", { name: "Wider" }));
    expect(useAiStore.getState().sidebarWidth).toBe(474);

    useAiStore.setState({ isSidebarOpen: false, sidebarWidth: 450 });
  });
});
