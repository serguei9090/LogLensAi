import { Progress, ProgressLabel } from "@/components/ui/progress";
import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

describe("Progress primitive", () => {
  it("renders a single track and indicator with aria-label and determinate value", () => {
    const { container } = render(
      <Progress
        value={64}
        aria-label="Log ingestion progress"
        trackClassName="custom-track"
        indicatorClassName="custom-indicator"
      />,
    );

    const bar = screen.getByRole("progressbar", { name: "Log ingestion progress" });
    expect(bar.getAttribute("aria-valuenow")).toBe("64");
    expect(bar.getAttribute("aria-valuemin")).toBe("0");
    expect(bar.getAttribute("aria-valuemax")).toBe("100");

    const tracks = container.querySelectorAll('[data-slot="progress-track"]');
    const indicators = container.querySelectorAll('[data-slot="progress-indicator"]');
    expect(tracks.length).toBe(1);
    expect(indicators.length).toBe(1);
    expect(tracks[0].className).toContain("custom-track");
    expect(indicators[0].className).toContain("custom-indicator");
  });

  it("supports aria-labelledby for accessible naming", () => {
    render(
      <div>
        <span id="download-heading">Model weights download</span>
        <Progress value={40} aria-labelledby="download-heading" />
      </div>,
    );

    const bar = screen.getByRole("progressbar", { name: "Model weights download" });
    expect(bar.getAttribute("aria-valuenow")).toBe("40");
  });

  it("supports ProgressLabel child for accessible naming", () => {
    render(
      <Progress value={80}>
        <ProgressLabel>Indexing dataset</ProgressLabel>
      </Progress>,
    );

    const bar = screen.getByRole("progressbar", { name: "Indexing dataset" });
    expect(bar.getAttribute("aria-valuenow")).toBe("80");
  });

  it("omits aria-valuenow when value is null (indeterminate)", () => {
    render(<Progress value={null} aria-label="Queued log ingestion" />);

    const bar = screen.getByRole("progressbar", { name: "Queued log ingestion" });
    expect(bar.hasAttribute("aria-valuenow")).toBe(false);
    expect(bar.hasAttribute("data-indeterminate")).toBe(true);
  });
});
