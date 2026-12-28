import { StudioPromptInput } from "@/features/dashboard/components/AIInsightsStudio/StudioPromptInput";
import type { Workspace } from "@/store/workspaceStore";
import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

const mockWorkspaces: Workspace[] = [
  {
    id: "ws-1",
    name: "Production",
    activeSourceId: "src-1",
    activeFolderId: null,
    createdAt: "2026-01-01T00:00:00Z",
    sources: [
      { id: "src-1", name: "api.log", path: "/logs/api.log", type: "local" },
      { id: "src-2", name: "auth.log", path: "/logs/auth.log", type: "local" },
      { id: "src-3", name: "billing.log", path: "/logs/billing.log", type: "local" },
    ],
  },
];

function createDefaultProps() {
  return {
    isLoading: false,
    currentProvider: "openai",
    currentModel: "gpt-4o",
    isFetchingModels: false,
    verifiedProviders: ["openai"],
    providerModelsCache: { openai: ["gpt-4o"] },
    providerConfigs: {},
    isReasoningEnabled: false,
    workspaces: mockWorkspaces,
    currentWorkspaceId: "ws-1",
    activeCatalogScopes: [],
    onSetCatalogScopes: vi.fn(),
    onSwitchWorkspace: vi.fn(),
    onToggleReasoning: vi.fn(),
    onFetchModels: vi.fn(),
    onProviderChange: vi.fn(),
    onModelChange: vi.fn(),
    onSendMessage: vi.fn(),
    onStopStream: vi.fn(),
  };
}

describe("StudioPromptInput autocomplete ARIA and keyboard selection", () => {
  it("exposes combobox/listbox semantics and selects the 3rd @-mention suggestion with ArrowDown + Enter", () => {
    const props = createDefaultProps();
    render(<StudioPromptInput {...props} />);

    const combobox = screen.getByRole("combobox", { name: /AI Studio prompt/i });
    expect(combobox.getAttribute("aria-expanded")).toBe("false");

    fireEvent.change(combobox, { target: { value: "@", selectionStart: 1 } });

    expect(combobox.getAttribute("aria-expanded")).toBe("true");
    const listbox = screen.getByRole("listbox", {
      name: /Attach catalog or workspace suggestions/i,
    });
    expect(combobox.getAttribute("aria-controls")).toBe(listbox.id);

    const options = screen.getAllByRole("option");
    expect(options.length).toBeGreaterThanOrEqual(3);
    expect(options[0].getAttribute("aria-selected")).toBe("true");
    expect(combobox.getAttribute("aria-activedescendant")).toBe(options[0].id);

    // Move to the 3rd item (billing.log)
    fireEvent.keyDown(combobox, { key: "ArrowDown" });
    fireEvent.keyDown(combobox, { key: "ArrowDown" });
    expect(options[2].getAttribute("aria-selected")).toBe("true");
    expect(combobox.getAttribute("aria-activedescendant")).toBe(options[2].id);

    // Confirm with Enter
    fireEvent.keyDown(combobox, { key: "Enter" });
    expect(props.onSetCatalogScopes).toHaveBeenCalledWith([
      expect.objectContaining({ id: "src-3", name: "billing.log" }),
    ]);
    expect(combobox.getAttribute("aria-expanded")).toBe("false");
  });

  it("selects the 2nd @-mention suggestion with ArrowDown + Tab", () => {
    const props = createDefaultProps();
    render(<StudioPromptInput {...props} />);

    const combobox = screen.getByRole("combobox", { name: /AI Studio prompt/i });
    fireEvent.change(combobox, { target: { value: "@", selectionStart: 1 } });

    fireEvent.keyDown(combobox, { key: "ArrowDown" });
    fireEvent.keyDown(combobox, { key: "Tab" });

    expect(props.onSetCatalogScopes).toHaveBeenCalledWith([
      expect.objectContaining({ id: "src-2", name: "auth.log" }),
    ]);
  });

  it("exposes combobox/listbox semantics and selects the 3rd slash command with ArrowDown + Enter and Tab", () => {
    const props = createDefaultProps();
    render(<StudioPromptInput {...props} />);

    const combobox = screen.getByRole("combobox", {
      name: /AI Studio prompt/i,
    }) as HTMLTextAreaElement;

    fireEvent.change(combobox, { target: { value: "/", selectionStart: 1 } });

    expect(combobox.getAttribute("aria-expanded")).toBe("true");
    const listbox = screen.getByRole("listbox", { name: /Slash command skills suggestions/i });
    expect(combobox.getAttribute("aria-controls")).toBe(listbox.id);

    const options = screen.getAllByRole("option");
    expect(options.length).toBeGreaterThanOrEqual(3);

    // Move to 3rd slash command (/errors)
    fireEvent.keyDown(combobox, { key: "ArrowDown" });
    fireEvent.keyDown(combobox, { key: "ArrowDown" });
    expect(options[2].getAttribute("aria-selected")).toBe("true");
    expect(combobox.getAttribute("aria-activedescendant")).toBe(options[2].id);

    // Select with Enter -> inserts /errors prompt template
    fireEvent.keyDown(combobox, { key: "Enter" });
    expect(combobox.value).toContain("Analyze top error patterns");
    expect(combobox.getAttribute("aria-expanded")).toBe("false");

    // Re-open with / and select 2nd slash command (/timeline) with Tab
    fireEvent.change(combobox, { target: { value: "/", selectionStart: 1 } });
    fireEvent.keyDown(combobox, { key: "ArrowDown" });
    fireEvent.keyDown(combobox, { key: "Tab" });
    expect(combobox.value).toContain("Trace chronological event timeline");
  });
});
