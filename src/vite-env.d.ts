/// <reference types="vite/client" />

interface ImportMetaEnv {
  /** Application mode: "web" for browser-only, undefined for Tauri desktop. */
  readonly VITE_APP_MODE?: "web";
  /** Override sidecar RPC endpoint URL. Defaults to "http://localhost:5000". */
  readonly VITE_SIDECAR_URL?: string;
  /** Bearer token used to authenticate HTTP requests to the sidecar in standalone web mode. */
  readonly VITE_SIDECAR_API_TOKEN?: string;
}

interface ImportMeta {
  readonly env: ImportMetaEnv;
}
