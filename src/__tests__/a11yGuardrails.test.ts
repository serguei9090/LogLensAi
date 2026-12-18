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

  it("forbids solid `bg-primary` or `bg-error` paired with `text-white` (WCAG 1.4.3)", () => {
    const violations: string[] = [];

    for (const file of files) {
      const relPath = relative(process.cwd(), file);
      const lines = stripComments(readFileSync(file, "utf8")).split("\n");
      lines.forEach((line, index) => {
        const hasSolidAccentBg = /(?:^|[\s"'`])bg-(?:primary|error)(?![/\w-])/.test(line);
        const hasTextWhite = /(?:^|[\s"'`])text-white(?![/\w-])/.test(line);
        if (hasSolidAccentBg && hasTextWhite) {
          violations.push(`${relPath}:${index + 1}: ${line.trim()}`);
        }
      });
    }

    expect(
      violations,
      `Found solid bg-primary/bg-error paired with text-white — use Button default/destructive variants or text-text-inverse instead:\n${violations.join("\n")}`,
    ).toEqual([]);
  });

  it("forbids opacity modifiers on `text-text-muted` or `placeholder:text-text-muted` on non-disabled elements (WCAG 1.4.3)", () => {
    const violations: string[] = [];

    for (const file of files) {
      const relPath = relative(process.cwd(), file);
      const lines = stripComments(readFileSync(file, "utf8")).split("\n");
      lines.forEach((line, index) => {
        if (!/(?:^|[\s"'`])(?:placeholder:)?text-text-muted\/\d+\b/.test(line)) {
          return;
        }
        const isDisabledState =
          /\bdisabled:(?:placeholder:)?text-text-muted\/\d+\b/.test(line) ||
          /\bcursor-not-allowed\b/.test(line) ||
          /\baria-disabled\b/.test(line);
        if (isDisabledState) {
          return;
        }
        violations.push(`${relPath}:${index + 1}: ${line.trim()}`);
      });
    }

    expect(
      violations,
      `Found contrast-reducing opacity modifier on text-text-muted — use full-opacity text-text-muted or placeholder:text-text-muted instead:\n${violations.join("\n")}`,
    ).toEqual([]);
  });

  it("forbids `<Progress` usages that omit `aria-label`, `aria-labelledby`, or `ProgressLabel` (WCAG 4.1.2)", () => {
    const violations: string[] = [];

    for (const file of files) {
      const relPath = relative(process.cwd(), file);
      if (relPath === "src/components/ui/progress.tsx") {
        continue;
      }
      const source = stripComments(readFileSync(file, "utf8"));
      const progressTagRegex = /<Progress\b/g;
      for (const match of source.matchAll(progressTagRegex)) {
        const startIdx = match.index ?? 0;
        const lineNumber = source.slice(0, startIdx).split("\n").length;

        // Scan forward to find the end of the opening tag, respecting JSX brace expressions
        let idx = startIdx + match[0].length;
        let braceDepth = 0;
        let inString: string | null = null;
        while (idx < source.length) {
          const ch = source[idx];
          if (inString) {
            if (ch === "\\" && idx + 1 < source.length) {
              idx += 2;
              continue;
            }
            if (ch === inString) {
              inString = null;
            }
          } else if (ch === '"' || ch === "'" || ch === "`") {
            inString = ch;
          } else if (ch === "{") {
            braceDepth++;
          } else if (ch === "}") {
            braceDepth = Math.max(0, braceDepth - 1);
          } else if (ch === ">" && braceDepth === 0) {
            break;
          }
          idx++;
        }

        const openingTag = source.slice(startIdx, idx + 1);
        const hasAriaLabel =
          /\baria-label\s*=/.test(openingTag) || /\baria-labelledby\s*=/.test(openingTag);

        if (hasAriaLabel) {
          continue;
        }

        const isSelfClosing = openingTag.endsWith("/>");
        let hasProgressLabel = false;
        if (!isSelfClosing) {
          const closeIdx = source.indexOf("</Progress>", idx + 1);
          const body = closeIdx !== -1 ? source.slice(idx + 1, closeIdx) : "";
          hasProgressLabel = /<ProgressLabel\b/.test(body);
        }

        if (!hasProgressLabel) {
          violations.push(`${relPath}:${lineNumber}: <Progress> missing accessible name`);
        }
      }
    }

    expect(
      violations,
      `Found unlabeled <Progress> usage(s) — provide aria-label, aria-labelledby, or a <ProgressLabel> child:\n${violations.join("\n")}`,
    ).toEqual([]);
  });
});

function parseThemeHexTokens(cssSource: string): Record<string, string> {
  const themeMatch = cssSource.match(/@theme\s*\{([\s\S]*?)\}/);
  if (!themeMatch) {
    throw new Error("Could not find @theme block in src/styles/globals.css");
  }
  const tokens: Record<string, string> = {};
  const tokenRegex = /(--color-[a-z0-9-]+)\s*:\s*(#[0-9a-fA-F]{6})\s*;/g;
  for (const match of themeMatch[1].matchAll(tokenRegex)) {
    tokens[match[1]] = match[2].toLowerCase();
  }
  return tokens;
}

function relativeLuminance(hex: string): number {
  const clean = hex.replace("#", "");
  const r = Number.parseInt(clean.slice(0, 2), 16) / 255;
  const g = Number.parseInt(clean.slice(2, 4), 16) / 255;
  const b = Number.parseInt(clean.slice(4, 6), 16) / 255;
  const toLinear = (c: number) => (c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4);
  return 0.2126 * toLinear(r) + 0.7152 * toLinear(g) + 0.0722 * toLinear(b);
}

function contrastRatio(hexA: string, hexB: string): number {
  const l1 = relativeLuminance(hexA);
  const l2 = relativeLuminance(hexB);
  const lighter = Math.max(l1, l2);
  const darker = Math.min(l1, l2);
  return (lighter + 0.05) / (darker + 0.05);
}

describe("WCAG 2.2 dark-theme contrast matrix (src/styles/globals.css)", () => {
  const cssSource = readFileSync(join(SRC_ROOT, "styles", "globals.css"), "utf8");
  const tokens = parseThemeHexTokens(cssSource);

  const darkSurfaces = [
    "--color-bg-app",
    "--color-bg-sidebar",
    "--color-bg-base",
    "--color-bg-tooltip",
    "--color-bg-surface",
    "--color-bg-surface-bright",
    "--color-bg-hover",
  ] as const;

  const textAndSemanticTokens = [
    "--color-text-primary",
    "--color-text-secondary",
    "--color-text-muted",
    "--color-primary",
    "--color-primary-hover",
    "--color-error",
    "--color-warning",
    "--color-info",
    "--color-debug",
  ] as const;

  it("ensures all text and semantic foreground tokens achieve >= 4.5:1 on every dark surface (WCAG 1.4.3)", () => {
    const failures: string[] = [];

    for (const fg of textAndSemanticTokens) {
      const fgHex = tokens[fg];
      expect(fgHex, `Missing token ${fg} in @theme`).toBeDefined();

      for (const bg of darkSurfaces) {
        const bgHex = tokens[bg];
        expect(bgHex, `Missing token ${bg} in @theme`).toBeDefined();

        const ratio = contrastRatio(fgHex, bgHex);
        if (ratio < 4.5) {
          failures.push(`${fg} (${fgHex}) on ${bg} (${bgHex}) = ${ratio.toFixed(2)}:1 (< 4.5:1)`);
        }
      }
    }

    expect(failures, `Failing text/surface contrast pairs:\n${failures.join("\n")}`).toEqual([]);
  });

  it("ensures inverse button text and semantic badge pairings achieve >= 4.5:1 (WCAG 1.4.3)", () => {
    const semanticPairs: ReadonlyArray<readonly [string, string]> = [
      ["--color-text-inverse", "--color-primary"],
      ["--color-text-inverse", "--color-primary-hover"],
      ["--color-text-inverse", "--color-error"],
      ["--color-primary", "--color-primary-muted"],
      ["--color-error", "--color-error-bg"],
    ];

    const failures: string[] = [];
    for (const [fg, bg] of semanticPairs) {
      const fgHex = tokens[fg];
      const bgHex = tokens[bg];
      expect(fgHex, `Missing token ${fg} in @theme`).toBeDefined();
      expect(bgHex, `Missing token ${bg} in @theme`).toBeDefined();

      const ratio = contrastRatio(fgHex, bgHex);
      if (ratio < 4.5) {
        failures.push(`${fg} (${fgHex}) on ${bg} (${bgHex}) = ${ratio.toFixed(2)}:1 (< 4.5:1)`);
      }
    }

    expect(failures, `Failing semantic contrast pairs:\n${failures.join("\n")}`).toEqual([]);
  });

  it("ensures --color-border achieves >= 3.0:1 on every dark surface (WCAG 1.4.11)", () => {
    const borderHex = tokens["--color-border"];
    expect(borderHex, "Missing token --color-border in @theme").toBeDefined();

    const failures: string[] = [];
    for (const bg of darkSurfaces) {
      const bgHex = tokens[bg];
      expect(bgHex, `Missing token ${bg} in @theme`).toBeDefined();

      const ratio = contrastRatio(borderHex, bgHex);
      if (ratio < 3.0) {
        failures.push(
          `--color-border (${borderHex}) on ${bg} (${bgHex}) = ${ratio.toFixed(2)}:1 (< 3.0:1)`,
        );
      }
    }

    expect(failures, `Failing border/surface contrast pairs:\n${failures.join("\n")}`).toEqual([]);
  });
});
