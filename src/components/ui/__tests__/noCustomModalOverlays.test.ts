import fs from "node:fs";
import path from "node:path";
import { describe, expect, it } from "vitest";

const SRC_ROOT = path.resolve(__dirname, "../../..");

/**
 * Non-interactive full-screen status overlays explicitly excluded from modal dialog migration.
 * All interactive modal/drawer overlays must go through `src/components/ui/dialog.tsx`.
 */
const ALLOWED_FIXED_INSET_FILES = new Map<string, number>([
  ["src/components/ui/dialog.tsx", 1],
  ["src/features/shell/SidecarStartupGateway.tsx", 1],
  ["src/features/settings/SettingsPanel.tsx", 1],
]);

function collectTsxFiles(dir: string): string[] {
  const entries = fs.readdirSync(dir, { withFileTypes: true });
  const files: string[] = [];

  for (const entry of entries) {
    const fullPath = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      if (entry.name === "__tests__" || entry.name === "node_modules") {
        continue;
      }
      files.push(...collectTsxFiles(fullPath));
    } else if (entry.isFile() && entry.name.endsWith(".tsx")) {
      files.push(fullPath);
    }
  }

  return files;
}

describe("Static guard: no custom fixed inset-0 modal overlays", () => {
  it("flags any new fixed inset-0 overlay outside src/components/ui/dialog.tsx", () => {
    const files = collectTsxFiles(SRC_ROOT);
    const violations: string[] = [];

    for (const filePath of files) {
      const relativePath = path
        .relative(path.resolve(SRC_ROOT, ".."), filePath)
        .replace(/\\/g, "/");
      const content = fs.readFileSync(filePath, "utf8");
      const matches = content.match(/fixed inset-0/g) ?? [];

      if (matches.length === 0) {
        continue;
      }

      const maxAllowed = ALLOWED_FIXED_INSET_FILES.get(relativePath) ?? 0;
      if (matches.length > maxAllowed) {
        violations.push(
          `${relativePath}: found ${matches.length} "fixed inset-0" occurrence(s), max allowed is ${maxAllowed}`,
        );
      }
    }

    expect(violations).toEqual([]);
  });

  it("ensures DiagnosticSidebar has no biome-ignore dialog suppressions", () => {
    const diagnosticPath = path.join(SRC_ROOT, "features/shell/DiagnosticSidebar.tsx");
    const content = fs.readFileSync(diagnosticPath, "utf8");
    expect(content).not.toContain("biome-ignore");
  });
});
