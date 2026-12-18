import { AlertBanner, StatusRegion } from "@/components/ui/status-region";
import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

describe("StatusRegion and AlertBanner primitives", () => {
  it("renders StatusRegion with polite live region semantics (ARIA22)", () => {
    render(<StatusRegion>Loading records...</StatusRegion>);

    const status = screen.getByRole("status");
    expect(status.getAttribute("aria-live")).toBe("polite");
    expect(status.getAttribute("aria-atomic")).toBe("true");
    expect(status.getAttribute("data-slot")).toBe("status-region");
    expect(status.textContent).toContain("Loading records...");
  });

  it("supports custom render element and CVA variants on StatusRegion", () => {
    render(
      <StatusRegion render={<span />} variant="success" className="custom-status">
        Synced
      </StatusRegion>,
    );

    const status = screen.getByRole("status");
    expect(status.tagName).toBe("SPAN");
    expect(status.getAttribute("data-variant")).toBe("success");
    expect(status.className).toContain("custom-status");
  });

  it("renders AlertBanner with assertive live region semantics (ARIA19)", () => {
    render(<AlertBanner>Engine unreachable</AlertBanner>);

    const alert = screen.getByRole("alert");
    expect(alert.getAttribute("aria-live")).toBe("assertive");
    expect(alert.getAttribute("aria-atomic")).toBe("true");
    expect(alert.getAttribute("data-slot")).toBe("alert-banner");
    expect(alert.textContent).toContain("Engine unreachable");
  });

  it("supports inline and custom render element on AlertBanner", () => {
    render(
      <AlertBanner id="regex-err" render={<p />} variant="inline">
        Invalid regular expression
      </AlertBanner>,
    );

    const alert = screen.getByRole("alert");
    expect(alert.tagName).toBe("P");
    expect(alert.id).toBe("regex-err");
    expect(alert.getAttribute("data-variant")).toBe("inline");
  });
});
