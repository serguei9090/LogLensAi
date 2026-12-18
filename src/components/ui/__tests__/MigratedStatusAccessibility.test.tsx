import { AddColumnModal } from "@/components/common/AddColumnModal";
import { IngestionOverlay } from "@/components/common/IngestionOverlay";
import { IngestionProgressBadge } from "@/components/common/IngestionProgressBadge";
import { ModelWeightsStatus } from "@/components/common/ModelWeightsStatus";
import { ProcessingNotification } from "@/components/common/ProcessingNotification";
import { TypingIndicator } from "@/components/common/TypingIndicator";
import { LiveAnnouncerProvider } from "@/components/ui/live-announcer";
import { TooltipProvider } from "@/components/ui/tooltip";
import { SampleViewer } from "@/features/investigation/custom-parser/SampleViewer";
import { TableOverlays } from "@/features/investigation/log-table/components/TableOverlays";
import { SidecarStartupGateway } from "@/features/shell/SidecarStartupGateway";
import { callSidecar } from "@/lib/hooks/useSidecarBridge";
import { useIngestionStore } from "@/store/ingestion";
import { useWorkspaceStore } from "@/store/workspaceStore";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { createRef } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("@/lib/hooks/useSidecarBridge", () => ({
  callSidecar: vi.fn(),
  setBridgeInitialized: vi.fn(),
}));

const mockedCallSidecar = vi.mocked(callSidecar);

describe("Migrated status, alert, and progressbar accessibility", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    useIngestionStore.setState({ jobs: [] });
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("TypingIndicator exposes role=status, sr-only label, and hides decorative dots", () => {
    const { container } = render(<TypingIndicator />);
    const status = screen.getByRole("status");
    expect(status.getAttribute("aria-live")).toBe("polite");
    expect(status.textContent).toContain("AI is generating a response");

    const hiddenDots = container.querySelectorAll('[aria-hidden="true"]');
    expect(hiddenDots.length).toBe(3);
  });

  it("IngestionOverlay renders a single semantic ProgressTrack with accessible label and status region", () => {
    const { container } = render(
      <LiveAnnouncerProvider>
        <IngestionOverlay
          job={{
            id: 42,
            workspace_id: "ws-1",
            source_id: "app.log",
            status: "processing",
            processed_lines: 500,
            total_lines: 1000,
            queue_position: 0,
            created_at: "",
            updated_at: "",
          }}
        />
      </LiveAnnouncerProvider>,
    );

    const statusRegions = screen.getAllByRole("status");
    expect(statusRegions.some((el) => el.textContent?.includes("Ingesting Logs"))).toBe(true);

    const bar = screen.getByRole("progressbar", { name: "Log ingestion progress" });
    expect(bar.getAttribute("aria-valuenow")).toBe("50");
    expect(container.querySelectorAll('[data-slot="progress-track"]').length).toBe(1);
  });

  it("ProcessingNotification exposes status role, labeled progressbar, and announces Drain3 progress", () => {
    vi.useFakeTimers();
    useIngestionStore.setState({
      jobs: [
        {
          id: 7,
          workspace_id: "ws-1",
          source_id: "sys.log",
          status: "processing",
          processed_lines: 250,
          total_lines: 1000,
          queue_position: 0,
          created_at: "",
          updated_at: "",
        },
      ],
    });

    render(
      <LiveAnnouncerProvider>
        <ProcessingNotification />
      </LiveAnnouncerProvider>,
    );

    const bar = screen.getByRole("progressbar", { name: "Drain3 pattern mining progress" });
    expect(bar.getAttribute("aria-valuenow")).toBe("25");

    act(() => {
      vi.advanceTimersByTime(20);
    });
    expect(screen.getByTestId("live-announcer-polite").textContent).toContain(
      "Drain3 pattern mining started",
    );
  });

  it("IngestionProgressBadge exposes status, alert, sr-only text, and compact progressbar", () => {
    const { rerender } = render(<IngestionProgressBadge status="queued" queuePosition={2} />);
    expect(screen.getByRole("status").textContent).toContain("Queued — position #2");

    rerender(<IngestionProgressBadge status="failed" />);
    expect(screen.getByRole("alert").textContent).toContain("Ingestion failed");

    rerender(<IngestionProgressBadge status="processing" progress={0.6} />);
    const bar = screen.getByRole("progressbar", { name: "Source ingestion progress" });
    expect(bar.getAttribute("aria-valuenow")).toBe("60");
    expect(screen.getByRole("status").textContent).toContain("Ingestion processing, 60% complete");
  });

  it("ModelWeightsStatus exposes status badges, labeled download progressbar, and alert error banner", () => {
    const { rerender } = render(
      <TooltipProvider delay={0}>
        <ModelWeightsStatus
          modelStatus={{
            state: "downloading",
            progress: 45,
            downloaded_bytes: 200 * 1024 * 1024,
            total_bytes: 524 * 1024 * 1024,
          }}
          onDownloadModel={vi.fn()}
        />
      </TooltipProvider>,
    );

    expect(screen.getByRole("status").textContent).toContain("Downloading 45.0%");
    const bar = screen.getByRole("progressbar", {
      name: "Model Weights & Local Cache download progress",
    });
    expect(bar.getAttribute("aria-valuenow")).toBe("45");

    rerender(
      <TooltipProvider delay={0}>
        <ModelWeightsStatus
          modelStatus={{
            state: "error",
            progress: 0,
            downloaded_bytes: 0,
            total_bytes: 0,
            error_message: "Network timeout",
          }}
          onDownloadModel={vi.fn()}
        />
      </TooltipProvider>,
    );

    expect(screen.getByRole("alert").textContent).toContain("Network timeout");
  });

  it("AddColumnModal links regexError with aria-describedby/aria-invalid and announces match count", async () => {
    useWorkspaceStore.getState().addWorkspace({ id: "ws-1", name: "Test WS" });
    useWorkspaceStore.getState().setActive("ws-1");
    mockedCallSidecar.mockResolvedValue({
      samples: ["2026-01-01 ERROR timeout", "2026-01-01 INFO ok"],
    });

    render(<AddColumnModal open={true} onOpenChange={vi.fn()} onSave={vi.fn()} />);

    const textarea = await screen.findByLabelText("Regex Pattern");

    // Trigger invalid regex
    fireEvent.change(textarea, { target: { value: "[unclosed" } });
    const alert = await screen.findByRole("alert");
    expect(alert.id).toBe("col-regex-error");
    expect(textarea.getAttribute("aria-invalid")).toBe("true");
    expect(textarea.getAttribute("aria-describedby")).toBe("col-regex-error");

    // Trigger valid regex with match count
    fireEvent.change(textarea, { target: { value: "(ERROR)" } });
    await waitFor(() => {
      expect(screen.queryByRole("alert")).toBeNull();
    });
    expect(textarea.getAttribute("aria-invalid")).toBeNull();
    expect(screen.getByRole("status").textContent).toContain("1/2 matches");
  });

  it("TableOverlays exposes status regions and determinate/indeterminate progressbars", () => {
    const { rerender } = render(
      <TableOverlays
        showPreparing={false}
        showHydrating={false}
        showOverlay={true}
        isQueued={true}
        isIndexing={false}
        activeJob={{
          id: 1,
          workspace_id: "ws-1",
          source_id: "a.log",
          status: "queued",
          processed_lines: 0,
          total_lines: 100,
          queue_position: 2,
          created_at: "",
          updated_at: "",
        }}
        isEmpty={false}
        hasActiveFilters={false}
        onClearFilters={vi.fn()}
      />,
    );

    expect(screen.getByRole("status").textContent).toContain("Queued for Processing");
    const queuedBar = screen.getByRole("progressbar", { name: "Queued log ingestion progress" });
    expect(queuedBar.hasAttribute("aria-valuenow")).toBe(false);

    rerender(
      <TableOverlays
        showPreparing={false}
        showHydrating={false}
        showOverlay={true}
        isQueued={false}
        isIndexing={true}
        activeJob={{
          id: 1,
          workspace_id: "ws-1",
          source_id: "a.log",
          status: "processing",
          processed_lines: 75,
          total_lines: 100,
          queue_position: 0,
          created_at: "",
          updated_at: "",
        }}
        isEmpty={false}
        hasActiveFilters={false}
        onClearFilters={vi.fn()}
      />,
    );

    const indexingBar = screen.getByRole("progressbar", { name: "Log dataset indexing progress" });
    expect(indexingBar.getAttribute("aria-valuenow")).toBe("75");

    rerender(
      <TableOverlays
        showPreparing={false}
        showHydrating={false}
        showOverlay={false}
        isQueued={false}
        isIndexing={false}
        isEmpty={true}
        hasActiveFilters={true}
        searchQuery="timeout"
        onClearFilters={vi.fn()}
      />,
    );

    expect(screen.getByRole("status").textContent).toContain("No logs match active filters");
  });

  it("SampleViewer exposes role=status for loading and empty sample states", () => {
    const ref = createRef<HTMLDivElement>();
    const { rerender } = render(
      <TooltipProvider delay={0}>
        <SampleViewer
          samples={[]}
          isLoading={true}
          sourceId="src-1"
          mapping={{}}
          containerRef={ref}
        />
      </TooltipProvider>,
    );

    expect(screen.getByRole("status").textContent).toContain("Sampling log stream...");

    rerender(
      <TooltipProvider delay={0}>
        <SampleViewer
          samples={[]}
          isLoading={false}
          sourceId="src-1"
          mapping={{}}
          containerRef={ref}
        />
      </TooltipProvider>,
    );

    expect(screen.getByRole("status").textContent).toContain("No samples found.");
  });

  it("SidecarStartupGateway exposes status, progressbar during startup, and alert on failure", async () => {
    vi.useFakeTimers();
    mockedCallSidecar.mockRejectedValue(new Error("ECONNREFUSED"));

    render(
      <LiveAnnouncerProvider>
        <SidecarStartupGateway>
          <div>App Ready</div>
        </SidecarStartupGateway>
      </LiveAnnouncerProvider>,
    );

    expect(
      screen.getByRole("progressbar", { name: "LogLens engine startup progress" }),
    ).toBeDefined();
    expect(
      screen.getAllByRole("status").some((el) => el.textContent?.includes("Starting LogLens")),
    ).toBe(true);

    // Exhaust all 5 probes (4 delays of 1500ms)
    for (let i = 0; i < 5; i++) {
      await act(async () => {
        await vi.advanceTimersByTimeAsync(1600);
      });
    }

    const alerts = screen.getAllByRole("alert");
    expect(alerts.some((el) => el.textContent?.includes("Engine Unreachable"))).toBe(true);
  });
});
