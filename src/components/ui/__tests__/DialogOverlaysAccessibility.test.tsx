import { TooltipProvider } from "@/components/ui/tooltip";
import { StudioDiagramHelperModal } from "@/features/dashboard/components/AIInsightsStudio/StudioDiagramHelperModal";
import { CustomParserModal } from "@/features/investigation/custom-parser/CustomParserModal";
import { ImportFeedModal } from "@/features/investigation/import-modal/ImportFeedModal";
import { OrchestratorHub } from "@/features/orchestrator/OrchestratorHub";
import { SettingsPanel } from "@/features/settings/SettingsPanel";
import { DiagnosticSidebar } from "@/features/shell/DiagnosticSidebar";
import { callSidecar } from "@/lib/hooks/useSidecarBridge";
import { useClusteringStore } from "@/store/clusteringStore";
import { useIngestionStore } from "@/store/ingestion";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { useState } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("@/lib/hooks/useSidecarBridge", () => ({
  callSidecar: vi.fn(),
}));

const mockedCallSidecar = vi.mocked(callSidecar);

function pressEscape() {
  fireEvent.keyDown(document.activeElement ?? document.body, {
    key: "Escape",
    code: "Escape",
  });
}

describe("Migrated Dialog & Drawer Overlays Accessibility", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    useIngestionStore.setState({
      isImportOpen: false,
      isImportProcessing: false,
      importActiveTab: "local",
    });
    useClusteringStore.setState({
      fetchStatus: vi.fn().mockResolvedValue(undefined),
      setPaused: vi.fn().mockResolvedValue(undefined),
    });
    mockedCallSidecar.mockImplementation(async (methodOrRequest) => {
      const method = typeof methodOrRequest === "string" ? methodOrRequest : methodOrRequest.method;
      if (method === "get_sample_lines") {
        return ["2026-01-01 12:00:00 INFO Service started"] as any;
      }
      if (method === "get_templates") {
        return [] as any;
      }
      if (method === "get_temporal_offsets") {
        return { offsets: {} } as any;
      }
      if (method === "get_fusion_config") {
        return {
          sources: [
            {
              source_id: "/var/log/app.log",
              enabled: true,
              tz_offset: 0,
              custom_format: null,
              parser_config: null,
            },
          ],
        } as any;
      }
      return {} as any;
    });
  });

  describe("ImportFeedModal", () => {
    function ImportFeedHarness() {
      const setImportOpen = useIngestionStore((s) => s.setImportOpen);
      return (
        <div>
          <button type="button" onClick={() => setImportOpen(true)}>
            Open Import
          </button>
          <ImportFeedModal
            onImportLocal={vi.fn()}
            onImportSSH={vi.fn()}
            onIngestManual={vi.fn()}
            onImportLive={vi.fn()}
          />
        </div>
      );
    }

    it("exposes dialog semantics, labeled close button, Escape dismissal, and restores focus", async () => {
      render(<ImportFeedHarness />);

      const trigger = screen.getByRole("button", { name: "Open Import" });
      trigger.focus();
      fireEvent.click(trigger);

      const dialog = await screen.findByRole("dialog", { name: "Ingest Source" });
      expect(dialog.getAttribute("aria-modal")).toBe("true");

      const closeBtn = screen.getByRole("button", { name: "Close modal" });
      expect(closeBtn).toBeDefined();

      pressEscape();

      await waitFor(() => {
        expect(screen.queryByRole("dialog", { name: "Ingest Source" })).toBeNull();
      });
      await waitFor(() => {
        expect(document.activeElement).toBe(trigger);
      });
    });

    it("blocks Escape dismissal and disables close button while processing", async () => {
      useIngestionStore.setState({
        isImportOpen: true,
        isImportProcessing: true,
      });

      render(
        <ImportFeedModal
          onImportLocal={vi.fn()}
          onImportSSH={vi.fn()}
          onIngestManual={vi.fn()}
          onImportLive={vi.fn()}
        />,
      );

      const dialog = await screen.findByRole("dialog", { name: "Ingest Source" });
      expect(dialog.getAttribute("aria-modal")).toBe("true");

      const closeBtn = screen.getByRole("button", { name: "Close modal" });
      expect(closeBtn).toHaveProperty("disabled", true);

      pressEscape();

      expect(screen.getByRole("dialog", { name: "Ingest Source" })).toBeDefined();
      expect(useIngestionStore.getState().isImportOpen).toBe(true);
    });
  });

  describe("CustomParserModal", () => {
    function CustomParserHarness() {
      const [open, setOpen] = useState(false);
      return (
        <div>
          <button type="button" onClick={() => setOpen(true)}>
            Open Parser
          </button>
          <CustomParserModal
            workspaceId="ws-1"
            sourceId="/var/log/app.log"
            isOpen={open}
            onClose={() => setOpen(false)}
            onSaved={vi.fn()}
          />
        </div>
      );
    }

    it("exposes dialog semantics, renders SelectionToolbar inside dialog, dismisses on Escape, and restores focus", async () => {
      render(<CustomParserHarness />);

      const trigger = screen.getByRole("button", { name: "Open Parser" });
      trigger.focus();
      fireEvent.click(trigger);

      const dialog = await screen.findByRole("dialog", { name: "Parser Architect" });
      expect(dialog.getAttribute("aria-modal")).toBe("true");

      // Wait for sample line to load
      const sampleText = await screen.findByText(/2026-01-01 12:00:00 INFO Service started/);
      const textNode = sampleText.firstChild;
      expect(textNode).not.toBeNull();

      // Mock text selection inside the sample line to trigger SelectionToolbar
      const mockRange = {
        startContainer: textNode as Node,
        startOffset: 0,
        endOffset: 19,
        getBoundingClientRect: () => ({
          top: 100,
          left: 100,
          width: 120,
          height: 20,
          right: 220,
          bottom: 120,
          x: 100,
          y: 100,
          toJSON: () => ({}),
        }),
      };
      const getSelectionSpy = vi.spyOn(globalThis, "getSelection").mockReturnValue({
        rangeCount: 1,
        toString: () => "2026-01-01 12:00:00",
        getRangeAt: () => mockRange,
      } as unknown as Selection);

      fireEvent.mouseUp(sampleText);

      const mapTimestampBtn = await screen.findByRole("button", { name: /Map Timestamp/i });
      expect(dialog.contains(mapTimestampBtn)).toBe(true);

      getSelectionSpy.mockRestore();

      pressEscape();

      await waitFor(() => {
        expect(screen.queryByRole("dialog", { name: "Parser Architect" })).toBeNull();
      });
      await waitFor(() => {
        expect(document.activeElement).toBe(trigger);
      });
    });
  });

  describe("StudioDiagramHelperModal", () => {
    it("exposes dialog semantics, aria-pressed category filters, labeled close button, Escape dismissal, and focus restoration", async () => {
      render(<StudioDiagramHelperModal onSelectPrompt={vi.fn()} />);

      const trigger = screen.getByRole("button", { name: /Diagrams & Visuals/i });
      trigger.focus();
      fireEvent.click(trigger);

      const dialog = await screen.findByRole("dialog", {
        name: "Diagram & Histogram Blueprints",
      });
      expect(dialog.getAttribute("aria-modal")).toBe("true");

      const closeBtn = screen.getByRole("button", {
        name: "Close Diagram & Histogram Blueprints",
      });
      expect(closeBtn).toBeDefined();

      const allFilter = screen.getByRole("button", { name: "All" });
      const histogramsFilter = screen.getByRole("button", { name: "Histograms" });
      const metricsFilter = screen.getByRole("button", { name: "Metrics" });
      const tablesFilter = screen.getByRole("button", { name: "Tables" });
      const drilldownFilter = screen.getByRole("button", { name: "Drilldown" });

      expect(allFilter.getAttribute("aria-pressed")).toBe("true");
      expect(histogramsFilter.getAttribute("aria-pressed")).toBe("false");
      expect(metricsFilter.getAttribute("aria-pressed")).toBe("false");
      expect(tablesFilter.getAttribute("aria-pressed")).toBe("false");
      expect(drilldownFilter.getAttribute("aria-pressed")).toBe("false");

      fireEvent.click(histogramsFilter);
      expect(histogramsFilter.getAttribute("aria-pressed")).toBe("true");
      expect(allFilter.getAttribute("aria-pressed")).toBe("false");

      pressEscape();

      await waitFor(() => {
        expect(screen.queryByRole("dialog", { name: "Diagram & Histogram Blueprints" })).toBeNull();
      });
      await waitFor(() => {
        expect(document.activeElement).toBe(trigger);
      });
    });
  });

  describe("SettingsPanel Add Custom AI Skill modal", () => {
    it("exposes dialog semantics, labeled close button, labeled Skill Name input, Escape dismissal, and restores focus", async () => {
      render(<SettingsPanel onSave={vi.fn()} />);

      const toolsSectionBtn = screen.getByRole("button", { name: /Tools & Skills/i });
      fireEvent.click(toolsSectionBtn);

      const trigger = await screen.findByRole("button", { name: /Add Skill/i });
      trigger.focus();
      fireEvent.click(trigger);

      const dialog = await screen.findByRole("dialog", { name: "Add Custom AI Skill" });
      expect(dialog.getAttribute("aria-modal")).toBe("true");

      const closeBtn = screen.getByRole("button", { name: "Close Add Custom AI Skill modal" });
      expect(closeBtn).toBeDefined();

      const skillNameInput = screen.getByLabelText("Skill Name");
      expect(skillNameInput.tagName).toBe("INPUT");

      pressEscape();

      await waitFor(() => {
        expect(screen.queryByRole("dialog", { name: "Add Custom AI Skill" })).toBeNull();
      });
      await waitFor(() => {
        expect(document.activeElement).toBe(trigger);
      });
    });
  });

  describe("OrchestratorHub & nested CustomParserModal", () => {
    function OrchestratorHarness({ editingFusionId }: { editingFusionId?: string }) {
      const [open, setOpen] = useState(false);
      return (
        <div>
          <button type="button" onClick={() => setOpen(true)}>
            Open Orchestrator
          </button>
          <OrchestratorHub
            isOpen={open}
            onClose={() => setOpen(false)}
            workspaceId="ws-1"
            availableSources={[
              { id: "src-1", type: "local", path: "/var/log/app.log", name: "app.log" },
            ]}
            editingFusionId={editingFusionId}
            editingFusionName="App Fusion"
            onFusionSaved={vi.fn()}
          />
        </div>
      );
    }

    it("exposes dialog semantics, dismisses on Escape, and restores focus", async () => {
      render(<OrchestratorHarness />);

      const trigger = screen.getByRole("button", { name: "Open Orchestrator" });
      trigger.focus();
      fireEvent.click(trigger);

      const dialog = await screen.findByRole("dialog", { name: "Orchestrator" });
      expect(dialog.getAttribute("aria-modal")).toBe("true");

      pressEscape();

      await waitFor(() => {
        expect(screen.queryByRole("dialog", { name: "Orchestrator" })).toBeNull();
      });
      await waitFor(() => {
        expect(document.activeElement).toBe(trigger);
      });
    });

    it("closes only nested CustomParserModal on first Escape and OrchestratorHub on second Escape", async () => {
      render(<OrchestratorHarness editingFusionId="fusion-1" />);

      const trigger = screen.getByRole("button", { name: "Open Orchestrator" });
      trigger.focus();
      fireEvent.click(trigger);

      const orchestratorDialog = await screen.findByRole("dialog", { name: "Orchestrator" });
      expect(orchestratorDialog.getAttribute("aria-modal")).toBe("true");

      // Wait for fusion sources to load and click the source's parser settings button
      await screen.findByText("app.log");
      const parserButton = screen.getByRole("button", {
        name: "Configure parser for app.log",
      });

      await act(async () => {
        fireEvent.click(parserButton);
      });

      const parserDialog = await screen.findByRole("dialog", { name: "Parser Architect" });
      expect(parserDialog.getAttribute("aria-modal")).toBe("true");

      // First Escape closes only the nested Parser Architect modal
      pressEscape();

      await waitFor(() => {
        expect(screen.queryByRole("dialog", { name: "Parser Architect" })).toBeNull();
      });
      expect(screen.getByRole("dialog", { name: "Orchestrator" })).toBeDefined();

      // Second Escape closes OrchestratorHub and restores focus to trigger
      pressEscape();

      await waitFor(() => {
        expect(screen.queryByRole("dialog", { name: "Orchestrator" })).toBeNull();
      });
      await waitFor(() => {
        expect(document.activeElement).toBe(trigger);
      });
    });
  });

  describe("DiagnosticSidebar", () => {
    function DiagnosticHarness() {
      const [open, setOpen] = useState(false);
      return (
        <TooltipProvider delay={0}>
          <button type="button" onClick={() => setOpen(true)}>
            Open Diagnostics
          </button>
          <DiagnosticSidebar
            open={open}
            onClose={() => setOpen(false)}
            data={null}
            loading={false}
          />
        </TooltipProvider>
      );
    }

    it("exposes dialog semantics, labeled close button, Escape dismissal, and restores focus", async () => {
      render(<DiagnosticHarness />);

      const trigger = screen.getByRole("button", { name: "Open Diagnostics" });
      trigger.focus();
      fireEvent.click(trigger);

      const dialog = await screen.findByRole("dialog", { name: "AI Diagnostics" });
      expect(dialog.getAttribute("aria-modal")).toBe("true");

      expect(screen.getByRole("button", { name: "Close AI Diagnostics" })).toBeDefined();

      pressEscape();

      await waitFor(() => {
        expect(screen.queryByRole("dialog", { name: "AI Diagnostics" })).toBeNull();
      });
      await waitFor(() => {
        expect(document.activeElement).toBe(trigger);
      });
    });
  });
});
