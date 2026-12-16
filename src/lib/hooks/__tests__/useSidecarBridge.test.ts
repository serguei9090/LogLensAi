import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const invokeMock = vi.fn();

vi.mock("@tauri-apps/api/core", () => ({
  invoke: invokeMock,
}));

vi.mock("sonner", () => ({
  toast: {
    error: vi.fn(),
  },
}));

describe("useSidecarBridge HTTP auth headers", () => {
  const originalFetch = globalThis.fetch;

  beforeEach(() => {
    vi.clearAllMocks();
    vi.unstubAllEnvs();
    Reflect.deleteProperty(globalThis, "__TAURI_INTERNALS__");
  });

  afterEach(() => {
    globalThis.fetch = originalFetch;
    vi.unstubAllEnvs();
    Reflect.deleteProperty(globalThis, "__TAURI_INTERNALS__");
  });

  it("attaches Authorization Bearer header from VITE_SIDECAR_API_TOKEN in web mode", async () => {
    vi.stubEnv("VITE_APP_MODE", "web");
    vi.stubEnv("VITE_SIDECAR_API_TOKEN", "web-secret-token");

    const fetchMock = vi.fn(async () => ({
      ok: true,
      status: 200,
      statusText: "OK",
      json: async () => ({ jsonrpc: "2.0", id: 1, result: { status: "ok" } }),
    }));
    globalThis.fetch = fetchMock as unknown as typeof fetch;

    const { callSidecar, SIDECAR_URL } = await import("../useSidecarBridge");
    const result = await callSidecar<{ status: string }>("get_health");

    expect(result).toEqual({ status: "ok" });
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(fetchMock).toHaveBeenCalledWith(
      SIDECAR_URL,
      expect.objectContaining({
        method: "POST",
        headers: expect.objectContaining({
          "Content-Type": "application/json",
          Authorization: "Bearer web-secret-token",
        }),
      }),
    );
  });

  it("retrieves bearer token via Tauri IPC get_sidecar_token in desktop mode", async () => {
    (globalThis as Record<string, unknown>).__TAURI_INTERNALS__ = {};
    invokeMock.mockResolvedValueOnce("tauri-session-token");

    const { getSidecarAuthHeaders } = await import("../useSidecarBridge");
    const headers = await getSidecarAuthHeaders();

    expect(invokeMock).toHaveBeenCalledWith("get_sidecar_token");
    expect(headers).toEqual({ Authorization: "Bearer tauri-session-token" });
  });

  it("attaches Authorization Bearer header on /api/stream_chat requests in aiStore", async () => {
    (globalThis as Record<string, unknown>).__TAURI_INTERNALS__ = {};
    invokeMock.mockImplementation(async (cmd: string) => {
      if (cmd === "get_sidecar_token") {
        return "stream-session-token";
      }
      return JSON.stringify({ jsonrpc: "2.0", id: 1, result: [] });
    });

    const encoder = new TextEncoder();
    const stream = new ReadableStream({
      start(controller) {
        controller.enqueue(encoder.encode("data: [DONE]\n\n"));
        controller.close();
      },
    });

    const fetchMock = vi.fn(async () => ({
      ok: true,
      status: 200,
      statusText: "OK",
      body: stream,
    }));
    globalThis.fetch = fetchMock as unknown as typeof fetch;

    const { useAiStore } = await import("@/store/aiStore");
    await useAiStore.getState().sendMessage({
      workspace_id: "ws1",
      message: "check logs",
    });

    expect(fetchMock).toHaveBeenCalledWith(
      expect.stringMatching(/\/api\/stream_chat$/),
      expect.objectContaining({
        method: "POST",
        headers: expect.objectContaining({
          "Content-Type": "application/json",
          Accept: "text/event-stream",
          Authorization: "Bearer stream-session-token",
        }),
      }),
    );
  });
});
