import { FacetExtractionSettings } from "@/components/common/FacetExtractionSettings";
import { FilterBuilder } from "@/components/common/FilterBuilder";
import { HighlightBuilder } from "@/components/common/HighlightBuilder";
import { SearchBar } from "@/components/common/SearchBar";
import { TimeInputRow } from "@/components/common/time-picker/components/TimeInputRow";
import { TooltipProvider } from "@/components/ui/tooltip";
import { StudioPromptInput } from "@/features/dashboard/components/AIInsightsStudio/StudioPromptInput";
import { AIHistorySearchModal } from "@/features/investigation/AIHistorySearchModal";
import { SidebarInputBar } from "@/features/investigation/ai-sidebar/components/SidebarInputBar";
import { ExtractionPanel } from "@/features/investigation/custom-parser/ExtractionPanel";
import { TimeShiftModal } from "@/features/orchestrator/TimeShiftModal";
import { AiContextView } from "@/features/orchestrator/components/AiContextView";
import { FusionFormView } from "@/features/orchestrator/components/FusionFormView";
import { WorkspaceEngineSettings } from "@/features/settings/WorkspaceEngineSettings";
import { DrainSettingsSection } from "@/features/settings/sections/DrainSettingsSection";
import { CommandPalette } from "@/features/shell/CommandPalette";
import { useSettingsStore } from "@/store/settingsStore";
import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

vi.mock("@/lib/hooks/useSidecarBridge", () => ({
  callSidecar: vi.fn().mockResolvedValue({}),
}));

const BASE_SETTINGS = {
  ...useSettingsStore.getState().settings,
  drain_similarity_threshold: 0.5,
  drain_max_children: 100,
  drain_max_clusters: 1000,
  drain_masks: [{ label: "USER_ID", pattern: "user_\\d+", enabled: true }],
  timestamp_auto_detect: true,
};

describe("Accessible names across all 15 audited components", () => {
  it("HighlightBuilder exposes accessible names for trigger, color swatches, inputs, and icon buttons", () => {
    render(
      <HighlightBuilder
        highlights={[{ id: "h1", term: "timeout", color: "#FBBF24" }]}
        onChange={vi.fn()}
      />,
    );

    const trigger = screen.getByRole("button", { name: "Highlights (1 active)" });
    fireEvent.click(trigger);

    expect(screen.getByRole("button", { name: "Custom color" })).toBeDefined();
    expect(screen.getByRole("button", { name: "Select color Amber" })).toBeDefined();
    expect(screen.getByLabelText("Term")).toBeDefined();
    expect(screen.getByRole("button", { name: "Add highlight term" })).toBeDefined();
    expect(screen.getByRole("button", { name: "Remove highlight timeout" })).toBeDefined();

    fireEvent.click(screen.getByRole("button", { name: "Custom color" }));
    expect(screen.getByRole("textbox", { name: "Custom hex color" })).toBeDefined();
    expect(screen.getByRole("button", { name: "Confirm custom color" })).toBeDefined();
  });

  it("FilterBuilder exposes accessible names for responsive trigger and value input", () => {
    render(<FilterBuilder filters={[]} onChange={vi.fn()} />);

    const trigger = screen.getByRole("button", { name: "Filters" });
    fireEvent.click(trigger);

    expect(screen.getByLabelText("Filter value")).toBeDefined();
    expect(screen.getByRole("button", { name: "Add filter" })).toBeDefined();
  });

  it("TimeInputRow and TimeSegmentInput expose distinct labels for hours, minutes, seconds, and steppers", () => {
    render(
      <TimeInputRow
        label="Start Time"
        color="green"
        h={9}
        m={30}
        s={15}
        onH={vi.fn()}
        onM={vi.fn()}
        onS={vi.fn()}
      />,
    );

    expect(screen.getByRole("textbox", { name: "Start Time hours" })).toBeDefined();
    expect(screen.getByRole("textbox", { name: "Start Time minutes" })).toBeDefined();
    expect(screen.getByRole("textbox", { name: "Start Time seconds" })).toBeDefined();
    expect(screen.getByRole("button", { name: "Increase start time hours" })).toBeDefined();
    expect(screen.getByRole("button", { name: "Decrease start time hours" })).toBeDefined();
    expect(screen.getByRole("button", { name: "Increase start time minutes" })).toBeDefined();
    expect(screen.getByRole("button", { name: "Decrease start time minutes" })).toBeDefined();
    expect(screen.getByRole("button", { name: "Increase start time seconds" })).toBeDefined();
    expect(screen.getByRole("button", { name: "Decrease start time seconds" })).toBeDefined();
  });

  it("SearchBar exposes default and caller-supplied accessible labels", () => {
    const { rerender } = render(<SearchBar value="" onChange={vi.fn()} />);
    expect(screen.getByRole("textbox", { name: "Search logs" })).toBeDefined();

    rerender(<SearchBar value="" onChange={vi.fn()} ariaLabel="Filter cluster logs" />);
    expect(screen.getByRole("textbox", { name: "Filter cluster logs" })).toBeDefined();
  });

  it("FacetExtractionSettings labels every per-row facet input and control", () => {
    render(
      <TooltipProvider delay={0}>
        <FacetExtractionSettings
          rules={[{ name: "status_code", regex: "\\b([1-5][0-9]{2})\\b", group: 1, enabled: true }]}
          onChange={vi.fn()}
        />
      </TooltipProvider>,
    );

    expect(screen.getByRole("textbox", { name: "Facet name for row 1" })).toBeDefined();
    expect(screen.getByRole("textbox", { name: "Regex pattern for status_code" })).toBeDefined();
    expect(
      screen.getByRole("spinbutton", { name: "Capturing group for status_code" }),
    ).toBeDefined();
    expect(screen.getByRole("switch", { name: "Toggle facet rule status_code" })).toBeDefined();
    expect(screen.getByRole("button", { name: "Remove facet rule status_code" })).toBeDefined();
  });

  it("TimeShiftModal links every Label htmlFor to its paired Input id (WCAG H44)", () => {
    render(
      <TimeShiftModal
        isOpen={true}
        onClose={vi.fn()}
        initialShiftSeconds={3661}
        sourceLabel="app.log"
        onSaved={vi.fn()}
      />,
    );

    for (const unit of ["Days", "Hours", "Mins", "Secs"]) {
      const input = screen.getByLabelText(unit);
      expect(input.id).toBeTruthy();
      expect(document.querySelector(`label[for="${input.id}"]`)).not.toBeNull();
    }

    fireEvent.click(screen.getByRole("tab", { name: "Visual Sync" }));
    for (const labelText of ["Inbound Time", "Target Synchronized Time"]) {
      const input = screen.getByLabelText(labelText);
      expect(input.id).toBeTruthy();
      expect(document.querySelector(`label[for="${input.id}"]`)).not.toBeNull();
    }
  });

  it("FusionFormView and AiContextView label select, source toggle, and architecture constraints textarea", () => {
    const { unmount } = render(
      <FusionFormView
        fusionName="Primary"
        setFusionName={vi.fn()}
        configs={[
          {
            source_id: "/var/log/api.log",
            enabled: true,
            tz_offset: 0,
            custom_format: null,
            parser_config: null,
          },
        ]}
        availableSources={[]}
        templates={[{ id: 1, name: "Nginx", config: "{}", created_at: "" }]}
        isLoadingConfig={false}
        onToggleSource={vi.fn()}
        onApplyTemplate={vi.fn()}
        onOpenParser={vi.fn()}
        onBack={vi.fn()}
      />,
    );

    expect(screen.getByRole("button", { name: "Toggle source api.log" })).toBeDefined();
    expect(screen.getByRole("combobox", { name: "Template for api.log" })).toBeDefined();
    unmount();

    render(<AiContextView tempContext="" setTempContext={vi.fn()} onBack={vi.fn()} />);
    const textarea = screen.getByLabelText("Add architecture constraints for AI to know.");
    expect(textarea.tagName).toBe("TEXTAREA");
  });

  it("DrainSettingsSection and WorkspaceEngineSettings label Drain mask switches and inputs", () => {
    const { unmount } = render(
      <DrainSettingsSection
        settings={BASE_SETTINGS}
        update={vi.fn()}
        onSave={vi.fn()}
        handleResetMasks={vi.fn()}
        setIsResetPatternsModalOpen={vi.fn()}
      />,
    );

    expect(screen.getByRole("slider", { name: "Similarity sensitivity" })).toBeDefined();
    expect(screen.getByRole("switch", { name: "Toggle mask USER_ID" })).toBeDefined();
    expect(screen.getByRole("textbox", { name: "Mask label 1" })).toBeDefined();
    expect(screen.getByRole("textbox", { name: "Mask regex pattern for USER_ID" })).toBeDefined();
    unmount();

    useSettingsStore.setState({ settings: BASE_SETTINGS });
    render(
      <TooltipProvider delay={0}>
        <WorkspaceEngineSettings isOpen={true} onClose={vi.fn()} workspaceId="ws-1" />
      </TooltipProvider>,
    );
    expect(screen.getByRole("switch", { name: "Toggle mask USER_ID" })).toBeDefined();
    expect(screen.getByRole("textbox", { name: "Mask label 1" })).toBeDefined();
    expect(screen.getByRole("textbox", { name: "Mask regex pattern for USER_ID" })).toBeDefined();
  });

  it("CommandPalette and AIHistorySearchModal label their search inputs", () => {
    const { unmount } = render(
      <CommandPalette open={true} onOpenChange={vi.fn()} onNavSelect={vi.fn()} />,
    );
    expect(screen.getByRole("textbox", { name: "Search commands" })).toBeDefined();
    unmount();

    render(<AIHistorySearchModal open={true} onOpenChange={vi.fn()} />);
    expect(screen.getByRole("textbox", { name: "Search investigations" })).toBeDefined();
  });

  it("StudioPromptInput, SidebarInputBar, and ExtractionPanel label textareas and icon controls", () => {
    const { unmount: unmountStudio } = render(
      <StudioPromptInput
        isLoading={false}
        currentProvider="ollama"
        currentModel="llama3"
        isFetchingModels={false}
        verifiedProviders={["ollama"]}
        providerModelsCache={{ ollama: ["llama3"] }}
        providerConfigs={{}}
        isReasoningEnabled={false}
        workspaces={[]}
        currentWorkspaceId="ws-1"
        activeCatalogScopes={[{ id: "s1", name: "api.log" }]}
        onSetCatalogScopes={vi.fn()}
        onSwitchWorkspace={vi.fn()}
        onToggleReasoning={vi.fn()}
        onFetchModels={vi.fn()}
        onProviderChange={vi.fn()}
        onModelChange={vi.fn()}
        onSendMessage={vi.fn()}
        onStopStream={vi.fn()}
      />,
    );
    expect(screen.getByRole("combobox", { name: "AI Studio prompt" })).toBeDefined();
    expect(screen.getByRole("button", { name: "Remove api.log" })).toBeDefined();
    unmountStudio();

    const { unmount: unmountSidebar } = render(
      <SidebarInputBar
        isLoading={false}
        selectedLogIds={[1]}
        currentProvider="ollama"
        currentModel="llama3"
        isFetchingModels={false}
        verifiedProviders={["ollama"]}
        providerModelsCache={{ ollama: ["llama3"] }}
        providerConfigs={{}}
        isReasoningEnabled={false}
        onToggleReasoning={vi.fn()}
        onFetchModels={vi.fn()}
        onProviderChange={vi.fn()}
        onModelChange={vi.fn()}
        onClearSelection={vi.fn()}
        onSendMessage={vi.fn()}
        onStopStream={vi.fn()}
      />,
    );
    expect(screen.getByRole("textbox", { name: "AI investigation prompt" })).toBeDefined();
    expect(screen.getByRole("button", { name: "Send message" })).toBeDefined();
    unmountSidebar();

    render(
      <TooltipProvider delay={0}>
        <ExtractionPanel
          regexPattern=""
          setRegexPattern={vi.fn()}
          activeSelection={{
            text: "ERROR",
            start: 0,
            end: 5,
            rect: {
              x: 0,
              y: 0,
              width: 40,
              height: 16,
              top: 0,
              left: 0,
              right: 40,
              bottom: 16,
              toJSON: () => ({}),
            } as DOMRect,
          }}
          onMapTimestamp={vi.fn()}
          onMapLevel={vi.fn()}
          previewResults={[]}
          onClear={vi.fn()}
          onSave={vi.fn()}
        />
      </TooltipProvider>,
    );
    expect(screen.getByRole("button", { name: "Map as Timestamp" })).toBeDefined();
    expect(screen.getByRole("button", { name: "Map as Severity" })).toBeDefined();
    expect(screen.getByRole("button", { name: "Python regex protocol help" })).toBeDefined();
    expect(screen.getByRole("button", { name: "Clear regex pattern" })).toBeDefined();
  });
});
