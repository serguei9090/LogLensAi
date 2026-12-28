import type { LogEntry } from "@/types/log";
import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { VirtualLogTable } from "../VirtualLogTable";

// Mock virtualization
vi.mock("@tanstack/react-virtual", () => ({
  useVirtualizer: vi.fn().mockImplementation(({ count }) => ({
    getTotalSize: () => count * 40,
    getVirtualItems: () =>
      Array.from({ length: count }, (_, i) => ({
        index: i,
        start: i * 40,
        key: i,
        size: 40,
      })),
    scrollToIndex: vi.fn(),
    measureElement: vi.fn(),
  })),
}));

// Mock ResizeObserver globally to avoid issues with standard jsdom
globalThis.ResizeObserver = class {
  observe() {
    /* Mock */
  }
  unobserve() {
    /* Mock */
  }
  disconnect() {
    /* Mock */
  }
};

// Mock stores
const mockInvestigationStore = {
  selectedLogIds: [],
  filters: [] as any[],
  searchQuery: "",
  setFilters: vi.fn(),
  setSearchQuery: vi.fn(),
  toggleLogSelection: vi.fn(),
  clearSelection: vi.fn(),
  setSelectedLogIds: vi.fn(),
};

vi.mock("@/store/investigationStore", () => ({
  useInvestigationStore: vi.fn().mockImplementation(() => mockInvestigationStore),
}));

vi.mock("@/store/aiStore", () => ({
  useAiStore: Object.assign(
    vi.fn().mockReturnValue({
      setSidebarOpen: vi.fn(),
      setSession: vi.fn(),
      logSessionMap: {},
      fetchMapping: vi.fn(),
    }),
    {
      getState: () => ({
        setSidebarOpen: vi.fn(),
      }),
    },
  ),
}));

vi.mock("@/store/workspaceStore", () => ({
  useWorkspaceStore: vi.fn().mockReturnValue({ id: "ws1" }),
  selectActiveWorkspace: vi.fn(),
}));

// Mock portal
vi.mock("react-dom", async (importOriginal) => {
  const actual = await importOriginal<typeof import("react-dom")>();
  return {
    ...actual,
    createPortal: (node: any) => node,
  };
});

describe("VirtualLogTable", () => {
  const mockLogs: LogEntry[] = [
    {
      id: 1,
      line_id: 1,
      timestamp: "2023-10-25 10:00:00",
      level: "INFO",
      message: "Test log 1",
      cluster_id: "c1",
      source_id: "s1",
    },
    {
      id: 2,
      line_id: 2,
      timestamp: "2023-10-25 10:01:00",
      level: "ERROR",
      message: "Test log 2",
      cluster_id: "c2",
      source_id: "s1",
    },
  ];

  const defaultProps = {
    logs: mockLogs,
    highlights: [],
    onAddComment: vi.fn(),
    onSort: vi.fn(),
    sortBy: "timestamp",
    sortOrder: "desc" as const,
  };

  it("renders log IDs and messages", () => {
    render(<VirtualLogTable {...defaultProps} />);
    expect(screen.getByText("Test log 1")).toBeDefined();
    expect(screen.getByText("Test log 2")).toBeDefined();
  });

  it("calls onSort when a header is clicked", () => {
    render(<VirtualLogTable {...defaultProps} />);
    const idHeader = screen.getByText(/ID/);
    fireEvent.click(idHeader);
    expect(defaultProps.onSort).toHaveBeenCalledWith("id");
  });

  it("highlights the ERROR level with correct badge", () => {
    render(<VirtualLogTable {...defaultProps} />);
    expect(screen.getByText("ERROR")).toBeDefined();
  });

  it("triggers row selection on click", () => {
    render(<VirtualLogTable {...defaultProps} />);
    const row = screen.getByText("Test log 1").closest("tr");
    if (row) {
      fireEvent.click(row);
    }

    expect(mockInvestigationStore.setSelectedLogIds).toHaveBeenCalledWith([1]);
  });

  it("toggles the note editor when clicking the note icon", () => {
    render(<VirtualLogTable {...defaultProps} />);

    // Find note icons - multiple logs have them
    const noteBtns = screen.getAllByLabelText("Add Note");
    fireEvent.click(noteBtns[0]);

    // Should show the note editor
    expect(screen.getByPlaceholderText(/Add investigation details/i)).toBeDefined();
    expect(screen.getByText(/Log Entry Annotation/i)).toBeDefined();
  });

  it("triggers cluster analysis when clicking a cluster ID", () => {
    const onAnalyzeCluster = vi.fn();
    render(<VirtualLogTable {...defaultProps} onAnalyzeCluster={onAnalyzeCluster} />);

    // Cluster buttons have ID labels
    const clusterBtn = screen.getByText("#c1");
    fireEvent.click(clusterBtn);

    expect(onAnalyzeCluster).toHaveBeenCalledWith("c1");
  });

  it("renders empty workspace state when logs are empty and no filters are active", () => {
    mockInvestigationStore.filters = [];
    mockInvestigationStore.searchQuery = "";
    const onImport = vi.fn();
    render(<VirtualLogTable {...defaultProps} logs={[]} onImport={onImport} />);

    expect(screen.getByText("No logs detected")).toBeDefined();
    const importBtn = screen.getByText("Import First Log");
    expect(importBtn).toBeDefined();
    fireEvent.click(importBtn);
    expect(onImport).toHaveBeenCalledTimes(1);
  });

  it("renders filtered-empty state with Clear Filters button when filters are active", () => {
    mockInvestigationStore.filters = [{ field: "level", operator: "=", value: "ERROR" }];
    mockInvestigationStore.searchQuery = "";
    render(<VirtualLogTable {...defaultProps} logs={[]} />);

    expect(screen.getByText("No logs match active filters")).toBeDefined();
    const clearBtn = screen.getByText("Clear Filters");
    expect(clearBtn).toBeDefined();
    fireEvent.click(clearBtn);
    expect(mockInvestigationStore.setFilters).toHaveBeenCalledWith([]);
    expect(mockInvestigationStore.setSearchQuery).toHaveBeenCalledWith("");
  });

  it("exposes explicit ARIA table roles, row/col counts, 1-based row indices, and aria-sort on sortable headers", () => {
    render(<VirtualLogTable {...defaultProps} total={42} sortBy="timestamp" sortOrder="desc" />);

    const table = screen.getByRole("table", { name: /Log entries/i });
    expect(table.getAttribute("aria-rowcount")).toBe("43");
    const colHeaders = screen.getAllByRole("columnheader");
    expect(table.getAttribute("aria-colcount")).toBe(String(colHeaders.length));

    const rowgroups = screen.getAllByRole("rowgroup");
    expect(rowgroups.length).toBe(2);

    const rows = screen.getAllByRole("row");
    expect(rows[0].getAttribute("aria-rowindex")).toBe("1");
    expect(rows[1].getAttribute("aria-rowindex")).toBe("2");
    expect(rows[2].getAttribute("aria-rowindex")).toBe("3");

    const cells = screen.getAllByRole("cell");
    expect(cells.length).toBeGreaterThan(0);

    const timestampHeader = screen.getByText("Timestamp").closest("th");
    const idHeader = screen.getByText("ID").closest("th");
    const messageHeader = screen.getByText("Message").closest("th");
    expect(timestampHeader?.getAttribute("aria-sort")).toBe("descending");
    expect(idHeader?.getAttribute("aria-sort")).toBe("none");
    expect(messageHeader?.getAttribute("aria-sort")).toBeNull();
  });

  it("associates a programmatic label and focuses the note editor when AnnotationDrawer opens", () => {
    render(<VirtualLogTable {...defaultProps} />);

    const noteBtns = screen.getAllByLabelText("Add Note");
    fireEvent.click(noteBtns[0]);

    const editor = screen.getByLabelText(/Investigation note for line 2/i);
    expect(editor.tagName).toBe("TEXTAREA");
    expect(document.activeElement).toBe(editor);
  });
});
