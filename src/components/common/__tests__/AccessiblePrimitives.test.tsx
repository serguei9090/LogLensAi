import { HoverActionBar, IconButton, SidebarNavItem } from "@/components/common";
import { CalendarHeader } from "@/components/common/time-picker/components/CalendarHeader";
import { TooltipProvider } from "@/components/ui/tooltip";
import { ParserHeader } from "@/features/investigation/custom-parser/ParserHeader";
import { DiagnosticSidebar } from "@/features/shell/DiagnosticSidebar";
import { fireEvent, render, screen } from "@testing-library/react";
import { Home, Pencil } from "lucide-react";
import { describe, expect, it, vi } from "vitest";

describe("Accessible UI Primitives", () => {
  describe("IconButton", () => {
    it("renders a single native button with aria-label and no nested button when inside TooltipProvider", () => {
      const onClick = vi.fn();
      const { container } = render(
        <TooltipProvider delay={0}>
          <IconButton
            icon={<Pencil className="h-4 w-4" />}
            label="Rename workspace"
            variant="ghost"
            size="icon-xs"
            side="right"
            onClick={onClick}
          />
        </TooltipProvider>,
      );

      const buttons = container.querySelectorAll("button");
      expect(buttons).toHaveLength(1);
      expect(container.querySelector("button button")).toBeNull();

      const btn = screen.getByRole("button", { name: "Rename workspace" });
      expect(btn).toBeDefined();
      expect(btn.getAttribute("type")).toBe("button");

      fireEvent.click(btn);
      expect(onClick).toHaveBeenCalledTimes(1);
    });

    it("supports disabled state and showTooltip={false}", () => {
      const onClick = vi.fn();
      render(
        <IconButton
          icon={<Pencil className="h-4 w-4" />}
          label="Disabled action"
          disabled
          showTooltip={false}
          onClick={onClick}
        />,
      );

      const btn = screen.getByRole("button", { name: "Disabled action" });
      expect(btn).toHaveProperty("disabled", true);
      fireEvent.click(btn);
      expect(onClick).not.toHaveBeenCalled();
    });
  });

  describe("HoverActionBar", () => {
    it("applies opacity and keyboard focus-reveal classes in opacity mode without hidden", () => {
      const { container } = render(
        <HoverActionBar mode="opacity">
          <button type="button">Action</button>
        </HoverActionBar>,
      );

      const bar = container.firstElementChild as HTMLElement;
      expect(bar.className).toContain("opacity-0");
      expect(bar.className).toContain("group-hover:opacity-100");
      expect(bar.className).toContain("group-focus-within:opacity-100");
      expect(bar.className).toContain("focus-within:opacity-100");
      expect(bar.className).not.toMatch(/\bhidden\b/);
    });

    it("applies sr-only and keyboard focus-reveal classes in compact mode without hidden", () => {
      const { container } = render(
        <HoverActionBar mode="compact">
          <button type="button">Action</button>
        </HoverActionBar>,
      );

      const bar = container.firstElementChild as HTMLElement;
      expect(bar.className).toContain("sr-only");
      expect(bar.className).toContain("group-hover:not-sr-only");
      expect(bar.className).toContain("group-focus-within:not-sr-only");
      expect(bar.className).toContain("focus-within:not-sr-only");
      expect(bar.className).not.toMatch(/\bhidden\b/);
    });

    it("remains visible when alwaysVisible is true", () => {
      const { container } = render(
        <HoverActionBar mode="opacity" alwaysVisible>
          <button type="button">Action</button>
        </HoverActionBar>,
      );

      const bar = container.firstElementChild as HTMLElement;
      expect(bar.className).not.toContain("opacity-0");
      expect(bar.className).not.toContain("sr-only");
    });
  });

  describe("SidebarNavItem", () => {
    it("does not nest a button inside a button when collapsed and exposes aria-label", () => {
      const onClick = vi.fn();
      const { container } = render(
        <TooltipProvider delay={0}>
          <SidebarNavItem
            icon={<Home className="h-4 w-4" />}
            label="Overview"
            active={false}
            collapsed={true}
            onClick={onClick}
          />
        </TooltipProvider>,
      );

      expect(container.querySelector("button button")).toBeNull();
      const btn = screen.getByRole("button", { name: "Overview" });
      expect(btn.className).toContain("focus-visible:ring-ring/50");
      fireEvent.click(btn);
      expect(onClick).toHaveBeenCalledTimes(1);
    });
  });

  describe("DiagnosticSidebar", () => {
    it("sets dialog ARIA attributes and inert when collapsed", () => {
      const { container } = render(
        <TooltipProvider delay={0}>
          <DiagnosticSidebar open={false} onClose={vi.fn()} data={null} loading={false} />
        </TooltipProvider>,
      );

      const dialog = container.querySelector('[role="dialog"]') as HTMLElement;
      expect(dialog).not.toBeNull();
      expect(dialog.getAttribute("aria-label")).toBe("AI Diagnostics");
      expect(dialog.getAttribute("aria-modal")).toBe("false");
      expect(dialog.hasAttribute("inert")).toBe(true);
    });

    it("removes inert and exposes a labeled close button when open", () => {
      const onClose = vi.fn();
      const { container } = render(
        <TooltipProvider delay={0}>
          <DiagnosticSidebar open={true} onClose={onClose} data={null} loading={false} />
        </TooltipProvider>,
      );

      const dialog = container.querySelector('[role="dialog"]') as HTMLElement;
      expect(dialog.getAttribute("aria-modal")).toBe("true");
      expect(dialog.hasAttribute("inert")).toBe(false);

      const closeBtn = screen.getByRole("button", { name: "Close AI Diagnostics" });
      fireEvent.click(closeBtn);
      expect(onClose).toHaveBeenCalledTimes(1);
    });
  });

  describe("CalendarHeader & ParserHeader labels", () => {
    it("labels Previous month and Next month buttons in CalendarHeader", () => {
      const onPrev = vi.fn();
      const onNext = vi.fn();
      render(
        <CalendarHeader
          calendarMonth={{ date: new Date(2026, 2, 1), weeks: [] }}
          view="days"
          onPrev={onPrev}
          onNext={onNext}
          onToggleView={vi.fn()}
        />,
      );

      const prevBtn = screen.getByRole("button", { name: "Previous month" });
      const nextBtn = screen.getByRole("button", { name: "Next month" });
      expect(prevBtn.className).toContain("focus-ring");
      expect(nextBtn.className).toContain("focus-ring");

      fireEvent.click(prevBtn);
      fireEvent.click(nextBtn);
      expect(onPrev).toHaveBeenCalledTimes(1);
      expect(onNext).toHaveBeenCalledTimes(1);
    });

    it("labels close button in ParserHeader", () => {
      const onClose = vi.fn();
      render(
        <TooltipProvider delay={0}>
          <ParserHeader hasTimestampMapping={true} onClose={onClose} />
        </TooltipProvider>,
      );

      const closeBtn = screen.getByRole("button", { name: "Close Parser Architect" });
      fireEvent.click(closeBtn);
      expect(onClose).toHaveBeenCalledTimes(1);
    });
  });
});
