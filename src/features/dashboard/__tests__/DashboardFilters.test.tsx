import { DashboardFilters } from "@/features/dashboard/components/DashboardFilters";
import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

describe("DashboardFilters accessibility", () => {
  const workspaces = [
    { id: "ws-1", name: "Production API" },
    { id: "ws-2", name: "Staging Cluster" },
  ];
  const sources = [
    { id: "src-1", name: "gateway.log" },
    { id: "src-2", name: "auth.log" },
  ];

  it("exposes distinct accessible names for workspace and log source SelectTrigger controls", () => {
    render(
      <DashboardFilters
        selectedWorkspaceId="ws-1"
        onWorkspaceChange={vi.fn()}
        workspaces={workspaces}
        selectedSourceId="all"
        onSourceChange={vi.fn()}
        sources={sources}
        timeRange={{ start: "", end: "" }}
        onTimeRangeChange={vi.fn()}
        timeBounds={null}
        onResetTime={vi.fn()}
        loading={false}
        onRefresh={vi.fn()}
      />,
    );

    const workspaceTrigger = screen.getByRole("combobox", { name: /^Workspace$/i });
    const sourceTrigger = screen.getByRole("combobox", { name: /^Log Source$/i });

    expect(workspaceTrigger).toBeDefined();
    expect(sourceTrigger).toBeDefined();
    expect(workspaceTrigger).not.toBe(sourceTrigger);
  });
});
