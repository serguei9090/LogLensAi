import { readFileSync, readdirSync, statSync } from "node:fs";
import { join, relative } from "node:path";
import { describe, expect, it } from "vitest";

const SRC_ROOT = join(process.cwd(), "src");

function collectSourceFiles(dir: string): string[] {
  const results: string[] = [];
  for (const entry of readdirSync(dir)) {
    const fullPath = join(dir, entry);
    const stat = statSync(fullPath);
    if (stat.isDirectory()) {
      if (entry === "__tests__" || entry === "node_modules") {
        continue;
      }
      results.push(...collectSourceFiles(fullPath));
    } else if (
      (entry.endsWith(".ts") || entry.endsWith(".tsx")) &&
      !entry.endsWith(".test.ts") &&
      !entry.endsWith(".test.tsx") &&
      !entry.endsWith(".spec.ts") &&
      !entry.endsWith(".spec.tsx") &&
      !entry.endsWith(".d.ts")
    ) {
      results.push(fullPath);
    }
  }
  return results;
}

function stripComments(source: string): string {
  // Remove block comments while preserving line count
  const withoutBlock = source.replace(/\/\*[\s\S]*?\*\//g, (match) => match.replace(/[^\n]/g, " "));
  // Remove single-line // comments (not inside URLs like https://)
  return withoutBlock.replace(/(^|[^:])\/\/.*$/gm, "$1");
}

// Non-interactive overlay / panel containers that intentionally suppress container outline
// while inner controls manage their own focus-visible rings.
const ALLOWED_CONTAINER_OUTLINE_NONE_FILES = new Set([
  "src/components/ui/dialog.tsx",
  "src/components/ui/dropdown-menu.tsx",
  "src/components/ui/tabs.tsx",
  "src/features/shell/CommandPalette.tsx",
  "src/features/investigation/AIHistorySearchModal.tsx",
  "src/features/investigation/import-modal/ImportFeedModal.tsx",
  "src/features/orchestrator/TimeShiftModal.tsx",
  "src/features/orchestrator/components/FusionFormView.tsx",
]);

describe("Accessibility static guardrails", () => {
  const files = collectSourceFiles(SRC_ROOT);

  it("forbids `hidden group-hover:` patterns that remove actions from keyboard focus order (WCAG 2.1.1)", () => {
    const violations: string[] = [];

    for (const file of files) {
      const relPath = relative(process.cwd(), file);
      const lines = stripComments(readFileSync(file, "utf8")).split("\n");
      lines.forEach((line, index) => {
        if (/\bhidden\b[^"'`\n]*\bgroup-hover(?:\/[\w-]+)?:/i.test(line)) {
          violations.push(`${relPath}:${index + 1}: ${line.trim()}`);
        }
      });
    }

    expect(
      violations,
      `Found hidden group-hover pattern(s) — use <HoverActionBar mode="compact"> instead:\n${violations.join("\n")}`,
    ).toEqual([]);
  });

  it("forbids `opacity-0` + `group-hover` opacity reveals without keyboard focus reveal (WCAG 2.1.1)", () => {
    const violations: string[] = [];

    for (const file of files) {
      const relPath = relative(process.cwd(), file);
      const lines = stripComments(readFileSync(file, "utf8")).split("\n");
      lines.forEach((line, index) => {
        const hasOpacityZero = /\bopacity-0\b/.test(line);
        const hasGroupHoverReveal = /\bgroup-hover(?:\/[\w-]+)?:opacity-100\b/.test(line);
        if (hasOpacityZero && hasGroupHoverReveal) {
          const hasFocusReveal =
            /\bgroup-focus-within(?:\/[\w-]+)?:opacity-100\b/.test(line) ||
            /\bfocus-within:opacity-100\b/.test(line) ||
            /\bfocus-visible:opacity-100\b/.test(line) ||
            /\bgroup-focus-visible(?:\/[\w-]+)?:opacity-100\b/.test(line);
          if (!hasFocusReveal) {
            violations.push(`${relPath}:${index + 1}: ${line.trim()}`);
          }
        }
      });
    }

    expect(
      violations,
      `Found hover-only opacity-0 control(s) — add focus-within/focus-visible reveal or use <HoverActionBar>:\n${violations.join("\n")}`,
    ).toEqual([]);
  });

  it("forbids bare `outline-none` or `focus:outline-none` without a focus-visible ring replacement (WCAG 2.4.7)", () => {
    const violations: string[] = [];

    for (const file of files) {
      const relPath = relative(process.cwd(), file);
      const lines = stripComments(readFileSync(file, "utf8")).split("\n");
      lines.forEach((line, index) => {
        if (!/\b(?:focus:)?outline-none\b/.test(line)) {
          return;
        }
        const hasFocusReplacement = /\bfocus-visible:/.test(line) || /\bfocus-ring\b/.test(line);
        if (hasFocusReplacement) {
          return;
        }
        if (ALLOWED_CONTAINER_OUTLINE_NONE_FILES.has(relPath)) {
          return;
        }
        violations.push(`${relPath}:${index + 1}: ${line.trim()}`);
      });
    }

    expect(
      violations,
      `Found bare outline-none without focus-visible replacement — use \`.focus-ring\` or explicit \`focus-visible:\` styles:\n${violations.join("\n")}`,
    ).toEqual([]);
  });
});
