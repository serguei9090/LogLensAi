import { LiveAnnouncerProvider, useAnnounce } from "@/components/ui/live-announcer";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

function AnnouncerHarness() {
  const { announce } = useAnnounce();
  return (
    <div>
      <button
        type="button"
        onClick={() => announce("Ingestion started.", { politeness: "polite", force: true })}
      >
        Polite
      </button>
      <button
        type="button"
        onClick={() => announce("Engine unreachable.", { politeness: "assertive", force: true })}
      >
        Assertive
      </button>
      <button
        type="button"
        onClick={() =>
          announce("10% complete", {
            politeness: "polite",
            throttleKey: "ingest",
            milestone: 10,
            milestoneStep: 25,
          })
        }
      >
        Tick 10
      </button>
      <button
        type="button"
        onClick={() =>
          announce("15% complete", {
            politeness: "polite",
            throttleKey: "ingest",
            milestone: 15,
            milestoneStep: 25,
          })
        }
      >
        Tick 15
      </button>
      <button
        type="button"
        onClick={() =>
          announce("25% complete", {
            politeness: "polite",
            throttleKey: "ingest",
            milestone: 25,
            milestoneStep: 25,
          })
        }
      >
        Tick 25
      </button>
      <button
        type="button"
        onClick={() =>
          announce("50% complete", {
            politeness: "polite",
            throttleKey: "ingest",
            milestone: 50,
            milestoneStep: 25,
          })
        }
      >
        Tick 50
      </button>
    </div>
  );
}

describe("LiveAnnouncerProvider", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("permanently mounts polite and assertive sr-only live regions", () => {
    render(
      <LiveAnnouncerProvider>
        <div>Workspace</div>
      </LiveAnnouncerProvider>,
    );

    const polite = screen.getByTestId("live-announcer-polite");
    const assertive = screen.getByTestId("live-announcer-assertive");

    expect(polite.getAttribute("role")).toBe("status");
    expect(polite.getAttribute("aria-live")).toBe("polite");
    expect(polite.getAttribute("aria-atomic")).toBe("true");
    expect(polite.className).toContain("sr-only");

    expect(assertive.getAttribute("role")).toBe("alert");
    expect(assertive.getAttribute("aria-live")).toBe("assertive");
    expect(assertive.getAttribute("aria-atomic")).toBe("true");
    expect(assertive.className).toContain("sr-only");
  });

  it("announces polite and assertive messages into the respective live regions", () => {
    render(
      <LiveAnnouncerProvider>
        <AnnouncerHarness />
      </LiveAnnouncerProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "Polite" }));
    act(() => {
      vi.advanceTimersByTime(20);
    });
    expect(screen.getByTestId("live-announcer-polite").textContent).toBe("Ingestion started.");

    fireEvent.click(screen.getByRole("button", { name: "Assertive" }));
    act(() => {
      vi.advanceTimersByTime(20);
    });
    expect(screen.getByTestId("live-announcer-assertive").textContent).toBe("Engine unreachable.");
  });

  it("throttles rapid progress announcements to 25% milestones", () => {
    render(
      <LiveAnnouncerProvider>
        <AnnouncerHarness />
      </LiveAnnouncerProvider>,
    );

    const polite = screen.getByTestId("live-announcer-polite");

    // First bucket (0%) announces
    fireEvent.click(screen.getByRole("button", { name: "Tick 10" }));
    act(() => {
      vi.advanceTimersByTime(20);
    });
    expect(polite.textContent).toBe("10% complete");

    // Same bucket (15% is still in 0-24%) is throttled
    fireEvent.click(screen.getByRole("button", { name: "Tick 15" }));
    act(() => {
      vi.advanceTimersByTime(20);
    });
    expect(polite.textContent).toBe("10% complete");

    // Crossing 25% milestone announces
    fireEvent.click(screen.getByRole("button", { name: "Tick 25" }));
    act(() => {
      vi.advanceTimersByTime(20);
    });
    expect(polite.textContent).toBe("25% complete");

    // Crossing 50% milestone announces
    fireEvent.click(screen.getByRole("button", { name: "Tick 50" }));
    act(() => {
      vi.advanceTimersByTime(20);
    });
    expect(polite.textContent).toBe("50% complete");
  });

  it("falls back safely to a no-op when useAnnounce is called outside a provider", () => {
    expect(() => render(<AnnouncerHarness />)).not.toThrow();
    expect(() => fireEvent.click(screen.getByRole("button", { name: "Polite" }))).not.toThrow();
  });
});
