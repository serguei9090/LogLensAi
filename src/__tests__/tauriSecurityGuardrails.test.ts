import fs from "node:fs";
import path from "node:path";
import { describe, expect, it } from "vitest";

const REPO_ROOT = path.resolve(__dirname, "../..");
const TAURI_ROOT = path.join(REPO_ROOT, "src-tauri");

describe("Tauri security guardrails", () => {
  it("marks tauri-plugin-mcp-bridge optional behind a non-default mcp-bridge feature", () => {
    const cargoToml = fs.readFileSync(path.join(TAURI_ROOT, "Cargo.toml"), "utf-8");

    expect(cargoToml).toMatch(/\[features\]\s+default\s*=\s*\[\]/);
    expect(cargoToml).toMatch(/mcp-bridge\s*=\s*\["dep:tauri-plugin-mcp-bridge"\]/);
    expect(cargoToml).toMatch(
      /tauri-plugin-mcp-bridge\s*=\s*\{\s*version\s*=\s*"0\.11",\s*optional\s*=\s*true\s*\}/,
    );
  });

  it("guards tauri_plugin_mcp_bridge::init() behind debug_assertions and mcp-bridge feature", () => {
    const libRs = fs.readFileSync(path.join(TAURI_ROOT, "src/lib.rs"), "utf-8");

    expect(libRs).toMatch(
      /#\[cfg\(all\(debug_assertions,\s*feature\s*=\s*"mcp-bridge"\)\)\][\s\S]*?tauri_plugin_mcp_bridge::init\(\)/,
    );
  });

  it("loads dev-only capabilities in build.rs only for debug mcp-bridge builds", () => {
    const buildRs = fs.readFileSync(path.join(TAURI_ROOT, "build.rs"), "utf-8");

    expect(buildRs).toContain('cfg!(feature = "mcp-bridge")');
    expect(buildRs).toContain('std::env::var("PROFILE").as_deref() == Ok("debug")');
    expect(buildRs).toContain('"./capabilities/**/*.json"');
    expect(buildRs).toContain('"./capabilities/*.json"');
  });

  it("excludes mcp-bridge:default and scopes shell permissions to the sidecar in default capability", () => {
    const defaultCap = JSON.parse(
      fs.readFileSync(path.join(TAURI_ROOT, "capabilities/default.json"), "utf-8"),
    ) as {
      identifier: string;
      windows: string[];
      permissions: Array<string | { identifier: string; allow?: Array<Record<string, unknown>> }>;
    };

    expect(defaultCap.identifier).toBe("default");
    expect(defaultCap.windows).toEqual(["main"]);
    expect(defaultCap.permissions).not.toContain("mcp-bridge:default");
    expect(defaultCap.permissions).not.toContain("shell:default");
    expect(defaultCap.permissions).toContain("core:default");
    expect(defaultCap.permissions).toContain("dialog:default");

    const shellPerm = defaultCap.permissions.find(
      (p) => typeof p === "object" && p.identifier === "shell:allow-execute",
    );
    expect(shellPerm).toEqual({
      identifier: "shell:allow-execute",
      allow: [
        {
          name: "sidecar",
          sidecar: true,
        },
      ],
    });
  });

  it("moves mcp-bridge:default into a dev-only capability file", () => {
    const mcpCap = JSON.parse(
      fs.readFileSync(path.join(TAURI_ROOT, "capabilities/dev/mcp-bridge.json"), "utf-8"),
    ) as {
      identifier: string;
      windows: string[];
      permissions: string[];
    };

    expect(mcpCap.identifier).toBe("mcp-bridge");
    expect(mcpCap.windows).toEqual(["main"]);
    expect(mcpCap.permissions).toEqual(["mcp-bridge:default"]);
  });

  it("disables withGlobalTauri, limits capabilities to default, and enforces a strict CSP in tauri.conf.json", () => {
    const tauriConf = JSON.parse(
      fs.readFileSync(path.join(TAURI_ROOT, "tauri.conf.json"), "utf-8"),
    ) as {
      app: {
        withGlobalTauri: boolean;
        security: {
          capabilities?: string[];
          csp: string | null;
        };
      };
    };

    expect(tauriConf.app.withGlobalTauri).toBe(false);
    expect(tauriConf.app.security.capabilities).toEqual(["default"]);

    const csp = tauriConf.app.security.csp;
    expect(typeof csp).toBe("string");
    expect(csp).toContain("default-src 'self'");
    expect(csp).toContain("script-src 'self'");
    expect(csp).not.toMatch(/script-src[^;]*'unsafe-inline'/);
    expect(csp).not.toMatch(/script-src[^;]*'unsafe-eval'/);
    expect(csp).toContain("object-src 'none'");
    expect(csp).toContain("http://localhost:5000");
    expect(csp).toContain("http://127.0.0.1:5000");
  });

  it("provides a dev-only tauri.mcp.conf.json overlay for opt-in MCP debugging", () => {
    const mcpConf = JSON.parse(
      fs.readFileSync(path.join(TAURI_ROOT, "tauri.mcp.conf.json"), "utf-8"),
    ) as {
      app: {
        withGlobalTauri: boolean;
        security: {
          capabilities: string[];
        };
      };
    };

    expect(mcpConf.app.withGlobalTauri).toBe(true);
    expect(mcpConf.app.security.capabilities).toEqual(["default", "mcp-bridge"]);
  });
});
