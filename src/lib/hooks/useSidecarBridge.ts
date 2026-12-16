export interface SidecarRequest {
  method: string;
  params?: Record<string, unknown>;
  /** If true, transport and logic errors will not trigger a toast notification. Use for background polling. */
  silent?: boolean;
}

export interface SidecarResponse<T> {
  jsonrpc: string;
  id: string | number | null;
  result?: T;
  error?: {
    code: number;
    message: string;
    data?: unknown;
  };
}

/**
 * Detects whether the app is running inside a Tauri desktop shell.
 * When false, the app is running as a standalone web app in a browser.
 */
function isTauriRuntime(): boolean {
  return typeof globalThis !== "undefined" && "__TAURI_INTERNALS__" in globalThis;
}

/**
 * The sidecar HTTP endpoint for web mode.
 * Configurable via VITE_SIDECAR_URL env variable, defaults to localhost:4001.
 */
export const SIDECAR_BASE_URL = import.meta.env.VITE_SIDECAR_URL || "http://localhost:5000";

export const SIDECAR_URL = `${SIDECAR_BASE_URL}/rpc`;

import { useDebugStore } from "@/store/debugStore";
import { toast } from "sonner";

/** Global tracking for whether sidecar communication has been proven alive */
let isBridgeInitialized = false;

export function setBridgeInitialized(initialized: boolean) {
  isBridgeInitialized = initialized;
}

/**
 * Resolves the bearer token for authenticating HTTP requests to the sidecar:
 * - Desktop mode (Tauri): retrieves the per-process random token via Tauri IPC.
 * - Standalone web mode: reads VITE_SIDECAR_API_TOKEN from Vite env.
 */
export async function getSidecarApiToken(): Promise<string> {
  const forceWeb = import.meta.env.VITE_APP_MODE === "web";
  if (!forceWeb && isTauriRuntime()) {
    const { invoke } = await import("@tauri-apps/api/core");
    const token = await invoke<string>("get_sidecar_token");
    return token?.trim() ?? "";
  }
  return import.meta.env.VITE_SIDECAR_API_TOKEN?.trim() ?? "";
}

/**
 * Builds HTTP Authorization headers for sidecar requests when a bearer token is available.
 */
export async function getSidecarAuthHeaders(): Promise<Record<string, string>> {
  const token = await getSidecarApiToken();
  if (!token) {
    return {};
  }
  return { Authorization: `Bearer ${token}` };
}

/**
 * Dispatches a JSON-RPC request to the Python sidecar.
 *
 * - **Desktop mode (Tauri)**: Routes via the Rust bridge using `invoke("dispatch_sidecar")`.
 * - **Web mode (Browser)**: Routes directly to the sidecar HTTP endpoint via `fetch()`.
 *
 * The transport is selected automatically at runtime based on the presence of
 * Tauri internals, or can be forced to web mode via `VITE_APP_MODE=web`.
 */
export async function callSidecar<T>(
  methodOrRequest: string | SidecarRequest,
  params?: Record<string, unknown>,
): Promise<T> {
  // Normalize input: could be (requestObject) or (methodName, params)
  const isObj = typeof methodOrRequest !== "string";
  const method = isObj ? methodOrRequest.method : methodOrRequest;
  const rpcParams = isObj ? (methodOrRequest.params ?? {}) : (params ?? {});
  const silent = isObj ? !!methodOrRequest.silent : false;

  const rpcReq = {
    jsonrpc: "2.0",
    id: Math.floor(Math.random() * 10000),
    method,
    params: rpcParams,
  };

  // Explicit override: VITE_APP_MODE=web forces web transport
  const forceWeb = import.meta.env.VITE_APP_MODE === "web";

  try {
    let response: SidecarResponse<T>;

    if (!forceWeb && isTauriRuntime()) {
      // Desktop mode: route through Tauri Rust bridge → HTTP → Python
      const { invoke } = await import("@tauri-apps/api/core");
      const responseStr = await invoke<string>("dispatch_sidecar", {
        request: JSON.stringify(rpcReq),
      });
      response = JSON.parse(responseStr);
    } else {
      // Web mode: call sidecar HTTP endpoint directly
      const authHeaders = await getSidecarAuthHeaders();
      const httpResp = await fetch(SIDECAR_URL, {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
          ...authHeaders,
        },
        body: JSON.stringify(rpcReq),
      });

      if (!httpResp.ok) {
        throw new Error(`Sidecar HTTP Error: ${httpResp.status} ${httpResp.statusText}`);
      }

      response = await httpResp.json();
    }

    if (import.meta.env.VITE_DEBUG_GUI === "true") {
      useDebugStore.getState().addLog({
        level: "info",
        source: "sidecar",
        message: `RPC Call: ${method}`,
        data: { params: rpcParams, result: response.result },
      });
    }

    if (response.error) {
      const detail = response.error.data
        ? `\n\nDetail:\n${typeof response.error.data === "string" ? response.error.data : JSON.stringify(response.error.data, null, 2)}`
        : "";
      const errorMsg = (response.error.message ?? "JSON-RPC Error") + detail;

      if (!silent) {
        toast.error("Sidecar Error", {
          description: response.error.message ?? "An unexpected error occurred",
        });
      }

      useDebugStore.getState().addLog({
        level: "error",
        source: "sidecar",
        message: `RPC Error [${method}]: ${response.error.message}`,
        data: response.error.data,
      });

      throw new Error(errorMsg);
    }

    // Mark that bridge has successfully communicated with the sidecar
    isBridgeInitialized = true;

    return response.result as T;
  } catch (err) {
    const message = err instanceof Error ? err.message : String(err);

    // Suppress connection error toasts during cold-boot / before sidecar is verified alive
    if (!silent && isBridgeInitialized) {
      // Only toast if it's a transport error (JSON-RPC errors are handled above)
      if (!message.includes("JSON-RPC Error") && !message.includes("Sidecar Error")) {
        toast.error("Connection Error", {
          description: "Failed to communicate with the sidecar. Is it running?",
        });
      }
    }

    useDebugStore.getState().addLog({
      level: "error",
      source: isTauriRuntime() ? "tauri" : "system",
      message: `Transport Error [${method}]: ${message}`,
      data: err,
    });

    throw err;
  }
}
