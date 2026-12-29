import { ModelSelector } from "@/features/settings/components/ModelSelector";
import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

describe("SettingSelect and ModelSelector accessibility", () => {
  const models = [
    "openai/gpt-4o",
    "anthropic/claude-3.5-sonnet",
    "google/gemini-2.0-flash:free",
    "meta-llama/llama-3.3-70b:free",
    "mistral/mistral-large",
    "deepseek/deepseek-r1:free",
  ];

  it("uses the external Model label from ModelSelector as the combobox accessible name", () => {
    render(
      <ModelSelector
        value="openai/gpt-4o"
        onChange={vi.fn()}
        availableModels={models}
        isFetching={false}
        onRefresh={vi.fn()}
        provider="openrouter"
        isVerified={true}
        onTestConnection={vi.fn()}
        isTestingConnection={false}
      />,
    );

    const combobox = screen.getByRole("combobox", { name: /^Model$/i });
    expect(combobox.id).toBe("ai_model_selector");
    expect(combobox.getAttribute("aria-expanded")).toBe("false");
    expect(combobox.getAttribute("aria-haspopup")).toBe("listbox");
  });

  it("keeps search input and Free only toggle outside role='listbox', tracks aria-activedescendant, and returns focus on Escape", () => {
    const onChange = vi.fn();
    render(
      <ModelSelector
        value="openai/gpt-4o"
        onChange={onChange}
        availableModels={models}
        isFetching={false}
        onRefresh={vi.fn()}
        provider="openrouter"
        isVerified={true}
        onTestConnection={vi.fn()}
        isTestingConnection={false}
      />,
    );

    const combobox = screen.getByRole("combobox", { name: /^Model$/i });
    fireEvent.click(combobox);

    expect(combobox.getAttribute("aria-expanded")).toBe("true");
    const listbox = screen.getByRole("listbox");
    expect(combobox.getAttribute("aria-controls")).toBe(listbox.id);

    // Search input and Free only button must be outside role="listbox"
    const searchInput = screen.getByPlaceholderText(/Search 300\+ models/i);
    const freeToggle = screen.getByRole("button", { name: /Free only/i });
    expect(listbox.contains(searchInput)).toBe(false);
    expect(listbox.contains(freeToggle)).toBe(false);

    // Every direct child of role="listbox" must be role="option"
    const options = screen.getAllByRole("option");
    expect(options).toHaveLength(models.length);
    for (const child of Array.from(listbox.children)) {
      expect(child.getAttribute("role")).toBe("option");
    }

    // Initial active descendant is option 0; ArrowDown moves to option 1
    expect(combobox.getAttribute("aria-activedescendant")).toBe(options[0].id);
    fireEvent.keyDown(searchInput, { key: "ArrowDown" });
    expect(combobox.getAttribute("aria-activedescendant")).toBe(options[1].id);
    expect(searchInput.getAttribute("aria-activedescendant")).toBe(options[1].id);

    // Pressing Escape closes the popup and returns focus to the combobox trigger
    fireEvent.keyDown(searchInput, { key: "Escape" });
    expect(combobox.getAttribute("aria-expanded")).toBe("false");
    expect(document.activeElement).toBe(combobox);
    expect(onChange).not.toHaveBeenCalled();

    // Re-open, navigate down twice, press Enter to select option 2 and return focus
    fireEvent.click(combobox);
    const reopenedSearch = screen.getByPlaceholderText(/Search 300\+ models/i);
    fireEvent.keyDown(reopenedSearch, { key: "ArrowDown" });
    fireEvent.keyDown(reopenedSearch, { key: "ArrowDown" });
    fireEvent.keyDown(reopenedSearch, { key: "Enter" });
    expect(onChange).toHaveBeenCalledWith("google/gemini-2.0-flash:free");
    expect(document.activeElement).toBe(combobox);
  });
});
