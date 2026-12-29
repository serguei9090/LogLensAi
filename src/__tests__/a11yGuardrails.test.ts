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

// Verified UI primitive wrappers that forward `id`, `aria-label`, and `aria-labelledby` via `{...props}`
// and enforce accessible names at their own public TypeScript contract.
const ALLOWED_FORM_CONTROL_WRAPPER_FILES = new Set([
  "src/components/ui/input.tsx",
  "src/components/ui/textarea.tsx",
  "src/components/ui/switch.tsx",
  "src/components/ui/select.tsx",
  "src/features/settings/components/SettingInput.tsx",
]);

// Verified button/trigger wrapper primitives that forward accessible-name props to their root element.
const ALLOWED_BUTTON_WRAPPER_FILES = new Set([
  "src/components/ui/button.tsx",
  "src/components/ui/popover.tsx",
  "src/components/ui/tooltip.tsx",
  "src/components/common/IconButton.tsx",
]);

function findOpeningTagEnd(source: string, startIdx: number, prefixLen: number): number {
  let idx = startIdx + prefixLen;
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
      return idx;
    }
    idx++;
  }
  return source.length - 1;
}

function findMatchingClosingTag(source: string, tagName: string, bodyStartIdx: number): number {
  const tokenRegex = new RegExp(`<(\\/?)${tagName}\\b`, "g");
  tokenRegex.lastIndex = bodyStartIdx;
  let depth = 1;
  for (const match of source.matchAll(tokenRegex)) {
    const idx = match.index ?? 0;
    const isClosing = match[1] === "/";
    if (isClosing) {
      depth--;
      if (depth === 0) {
        return idx;
      }
    } else {
      const endIdx = findOpeningTagEnd(source, idx, match[0].length);
      if (source[endIdx - 1] !== "/") {
        depth++;
      }
    }
  }
  return -1;
}

function normalizeAttrValue(raw: string): string {
  const trimmed = raw.trim();
  if (trimmed.startsWith("{") && trimmed.endsWith("}")) {
    return trimmed.slice(1, -1).trim();
  }
  if (
    (trimmed.startsWith('"') && trimmed.endsWith('"')) ||
    (trimmed.startsWith("'") && trimmed.endsWith("'")) ||
    (trimmed.startsWith("`") && trimmed.endsWith("`"))
  ) {
    return trimmed.slice(1, -1).trim();
  }
  return trimmed;
}

function extractJsxAttrValue(tagSource: string, attrName: string): string | null {
  const regex = new RegExp(`\\b${attrName}\\s*=\\s*`, "g");
  const match = regex.exec(tagSource);
  if (!match) {
    return null;
  }
  const start = match.index + match[0].length;
  const firstChar = tagSource[start];
  if (firstChar === '"' || firstChar === "'") {
    const end = tagSource.indexOf(firstChar, start + 1);
    return end === -1 ? null : tagSource.slice(start, end + 1);
  }
  if (firstChar === "{") {
    let depth = 0;
    let inString: string | null = null;
    for (let i = start; i < tagSource.length; i++) {
      const ch = tagSource[i];
      if (inString) {
        if (ch === "\\" && i + 1 < tagSource.length) {
          i++;
          continue;
        }
        if (ch === inString) {
          inString = null;
        }
      } else if (ch === '"' || ch === "'" || ch === "`") {
        inString = ch;
      } else if (ch === "{") {
        depth++;
      } else if (ch === "}") {
        depth--;
        if (depth === 0) {
          return tagSource.slice(start, i + 1);
        }
      }
    }
  }
  return null;
}

function collectHtmlForValues(source: string): Set<string> {
  const values = new Set<string>();
  const labelTagRegex = /<(?:label|Label|SectionLabel)\b/g;
  for (const match of source.matchAll(labelTagRegex)) {
    const startIdx = match.index ?? 0;
    const endIdx = findOpeningTagEnd(source, startIdx, match[0].length);
    const openingTag = source.slice(startIdx, endIdx + 1);
    const rawHtmlFor = extractJsxAttrValue(openingTag, "htmlFor");
    if (rawHtmlFor) {
      values.add(normalizeAttrValue(rawHtmlFor));
    }
  }
  return values;
}

function isInsideFormField(source: string, tagStartIdx: number): boolean {
  const formFieldRegex = /<FormField\b/g;
  for (const match of source.matchAll(formFieldRegex)) {
    const startIdx = match.index ?? 0;
    if (startIdx >= tagStartIdx) {
      break;
    }
    const endIdx = findOpeningTagEnd(source, startIdx, match[0].length);
    if (source[endIdx - 1] === "/") {
      continue;
    }
    const closeIdx = findMatchingClosingTag(source, "FormField", endIdx + 1);
    if (closeIdx !== -1 && tagStartIdx > endIdx && tagStartIdx < closeIdx) {
      return true;
    }
  }
  return false;
}

function findUnlabeledFormControls(rawSource: string, relPath: string): string[] {
  const violations: string[] = [];
  const controlTagRegex = /<(Input|Textarea|Switch|SelectTrigger|select|input|textarea)\b/g;
  const source = stripComments(rawSource);
  const htmlForValues = collectHtmlForValues(source);

  for (const match of source.matchAll(controlTagRegex)) {
    const tagName = match[1];
    const startIdx = match.index ?? 0;
    const lineNumber = source.slice(0, startIdx).split("\n").length;
    const endIdx = findOpeningTagEnd(source, startIdx, match[0].length);
    const openingTag = source.slice(startIdx, endIdx + 1);

    // Hidden inputs are not user-facing controls
    if (tagName === "input" && /\btype\s*=\s*["']hidden["']/.test(openingTag)) {
      continue;
    }

    const hasExplicitAriaName =
      /\baria-label\s*=/.test(openingTag) ||
      /\baria-labelledby\s*=/.test(openingTag) ||
      /"aria-label"\s*:/.test(openingTag) ||
      /"aria-labelledby"\s*:/.test(openingTag);

    if (hasExplicitAriaName) {
      continue;
    }

    const insideFormField = isInsideFormField(source, startIdx);
    const rawId = extractJsxAttrValue(openingTag, "id");
    const hasMatchingLabelForId = rawId !== null && htmlForValues.has(normalizeAttrValue(rawId));

    if (!insideFormField && !hasMatchingLabelForId) {
      violations.push(`${relPath}:${lineNumber}: <${tagName}> missing accessible name`);
    }
  }

  return violations;
}

function hasVisibleTextContent(jsxBody: string): boolean {
  if (/\bsr-only\b/.test(jsxBody)) {
    return true;
  }
  // Remove inline <svg>...</svg> blocks
  let cleaned = jsxBody.replace(/<svg\b[\s\S]*?<\/svg>/gi, "");
  // Remove self-closing tags (e.g. Lucide icons like <Plus className="..." />)
  cleaned = cleaned.replace(/<[A-Za-z][\w.]*(?:\s[^<>]*?)?\/>/g, "");
  // Remove remaining HTML/JSX open and close tags (e.g. <span>, <div>)
  cleaned = cleaned.replace(/<\/?[A-Za-z][\w.]*(?:\s[^<>]*?)?>/g, "");
  // Check if any non-whitespace characters remain (literal text or JSX expressions like {label})
  return cleaned.trim().length > 0;
}

function hasDisabledExceptionOnLine(line: string): boolean {
  return /\bcursor-not-allowed\b/.test(line) || /\baria-disabled\b/.test(line);
}

function findLowContrastZincTextViolations(lines: string[], relPath: string): string[] {
  const violations: string[] = [];
  const lowContrastZincRegex =
    /(?:^|[\s"'`])((?:[a-z0-9-[\]]+:)*)(?:placeholder:)?text-zinc-(?:500|600|700|800|900|950)(?:\/\d+)?(?![\w-])/g;

  lines.forEach((line, index) => {
    if (hasDisabledExceptionOnLine(line)) {
      return;
    }
    for (const match of line.matchAll(lowContrastZincRegex)) {
      const variants = match[1] ?? "";
      if (/(?:^|:)disabled:$/.test(variants) || variants.includes("disabled:")) {
        continue;
      }
      violations.push(`${relPath}:${index + 1}: ${line.trim()}`);
      break;
    }
  });

  return violations;
}

function findLowOpacityWhiteTextViolations(lines: string[], relPath: string): string[] {
  const violations: string[] = [];
  const whiteOpacityRegex =
    /(?:^|[\s"'`])((?:[a-z0-9-[\]]+:)*)(?:placeholder:)?text-white\/(\d+|\[0?\.\d+\])(?![\w-])/g;

  lines.forEach((line, index) => {
    if (hasDisabledExceptionOnLine(line)) {
      return;
    }
    for (const match of line.matchAll(whiteOpacityRegex)) {
      const variants = match[1] ?? "";
      if (/(?:^|:)disabled:$/.test(variants) || variants.includes("disabled:")) {
        continue;
      }
      const rawOpacity = match[2];
      const opacityPercent = rawOpacity.startsWith("[")
        ? Number.parseFloat(rawOpacity.slice(1, -1)) * 100
        : Number.parseInt(rawOpacity, 10);
      if (!Number.isNaN(opacityPercent) && opacityPercent < 50) {
        violations.push(`${relPath}:${index + 1}: ${line.trim()}`);
        break;
      }
    }
  });

  return violations;
}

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

  it("forbids hardcoded `text-zinc-500`..`950` and `placeholder:text-zinc-500`..`950` on non-disabled elements (WCAG 1.4.3)", () => {
    const violations: string[] = [];

    for (const file of files) {
      const relPath = relative(process.cwd(), file);
      const lines = stripComments(readFileSync(file, "utf8")).split("\n");
      violations.push(...findLowContrastZincTextViolations(lines, relPath));
    }

    expect(
      violations,
      `Found low-contrast text-zinc-500..950 utility — use @theme tokens (text-text-muted, text-text-secondary, or Input default placeholder) instead:\n${violations.join("\n")}`,
    ).toEqual([]);
  });

  it("forbids low-opacity `text-white/` and `placeholder:text-white/` below 50 on non-disabled elements (WCAG 1.4.3)", () => {
    const violations: string[] = [];

    for (const file of files) {
      const relPath = relative(process.cwd(), file);
      const lines = stripComments(readFileSync(file, "utf8")).split("\n");
      violations.push(...findLowOpacityWhiteTextViolations(lines, relPath));
    }

    expect(
      violations,
      `Found low-opacity text-white/<50 utility — use @theme tokens (text-text-muted, placeholder:text-text-muted, or text-text-secondary) instead:\n${violations.join("\n")}`,
    ).toEqual([]);
  });

  it("flags low-contrast zinc and white/<50 fixtures while preserving disabled-state exceptions", () => {
    const failingZincFixture = [
      '<p className="text-xs text-zinc-500">Muted label</p>',
      '<Input className="bg-zinc-800 placeholder:text-zinc-600" />',
      '<span className="text-zinc-950">Too dark</span>',
    ];
    expect(findLowContrastZincTextViolations(failingZincFixture, "fixture.tsx")).toHaveLength(3);

    const passingZincFixture = [
      '<p className="bg-zinc-800 border-zinc-700 text-zinc-400">Allowed</p>',
      '<button className="disabled:text-zinc-600">Disabled variant</button>',
      '<button className="text-zinc-500 cursor-not-allowed">Cursor disabled</button>',
      '<button aria-disabled="true" className="text-zinc-600">Aria disabled</button>',
    ];
    expect(findLowContrastZincTextViolations(passingZincFixture, "fixture.tsx")).toEqual([]);

    const failingWhiteFixture = [
      '<span className="text-xs text-white/30">Format hint</span>',
      '<input className="placeholder:text-white/20" />',
      '<p className="text-white/40">Subtitle</p>',
      '<p className="text-white/[0.25]">Arbitrary alpha</p>',
    ];
    expect(findLowOpacityWhiteTextViolations(failingWhiteFixture, "fixture.tsx")).toHaveLength(4);

    const passingWhiteFixture = [
      '<span className="text-xs text-white/50">Threshold 50</span>',
      '<span className="text-xs text-white/80">High contrast</span>',
      '<button className="disabled:text-white/30">Disabled variant</button>',
      '<button className="text-white/30 cursor-not-allowed">Cursor disabled</button>',
      '<button aria-disabled="true" className="text-white/20">Aria disabled</button>',
    ];
    expect(findLowOpacityWhiteTextViolations(passingWhiteFixture, "fixture.tsx")).toEqual([]);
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

  it("forbids unlabeled <Input>, <Textarea>, <Switch>, <SelectTrigger>, <select>, raw <input>, and raw <textarea> controls (WCAG 4.1.2 / 1.3.1 / 3.3.2)", () => {
    const violations: string[] = [];

    for (const file of files) {
      const relPath = relative(process.cwd(), file);
      if (ALLOWED_FORM_CONTROL_WRAPPER_FILES.has(relPath)) {
        continue;
      }
      violations.push(...findUnlabeledFormControls(readFileSync(file, "utf8"), relPath));
    }

    expect(
      violations,
      `Found unlabeled form control(s) — use <FormField>, provide id + matching <Label htmlFor>, aria-label, or aria-labelledby:\n${violations.join("\n")}`,
    ).toEqual([]);
  });

  it("rejects bare id-only <textarea>/<input> controls and unlabeled <SelectTrigger> in the static checker", () => {
    const bareIdTextarea =
      'export function Bad() { return <textarea id="note-editor-1" placeholder="Notes" />; }';
    const bareIdInput = 'export function Bad() { return <input id="orphan-field" type="text" />; }';
    const unlabeledSelectTrigger =
      "export function Bad() { return <Select><SelectTrigger><SelectValue /></SelectTrigger></Select>; }";
    const validLabelPair =
      'export function Good() { return <><Label htmlFor="my-note">Note</Label><textarea id="my-note" /></>; }';
    const validFormField =
      'export function Good() { return <FormField label="Workspace" hideLabel>{({ id }) => <Select><SelectTrigger id={id}><SelectValue /></SelectTrigger></Select>}</FormField>; }';

    expect(findUnlabeledFormControls(bareIdTextarea, "Bad.tsx")).toHaveLength(1);
    expect(findUnlabeledFormControls(bareIdInput, "Bad.tsx")).toHaveLength(1);
    expect(findUnlabeledFormControls(unlabeledSelectTrigger, "Bad.tsx")).toHaveLength(1);
    expect(findUnlabeledFormControls(validLabelPair, "Good.tsx")).toEqual([]);
    expect(findUnlabeledFormControls(validFormField, "Good.tsx")).toEqual([]);
  });

  it("forbids icon-only buttons and triggers without aria-label, aria-labelledby, or sr-only text (WCAG 4.1.2)", () => {
    const violations: string[] = [];
    const triggerTagRegex = /<(Button|button|PopoverTrigger|TooltipTrigger)\b/g;

    for (const file of files) {
      const relPath = relative(process.cwd(), file);
      if (ALLOWED_BUTTON_WRAPPER_FILES.has(relPath)) {
        continue;
      }
      const source = stripComments(readFileSync(file, "utf8"));
      for (const match of source.matchAll(triggerTagRegex)) {
        const tagName = match[1];
        const startIdx = match.index ?? 0;
        const lineNumber = source.slice(0, startIdx).split("\n").length;
        const endIdx = findOpeningTagEnd(source, startIdx, match[0].length);
        const openingTag = source.slice(startIdx, endIdx + 1);

        const hasAriaLabel =
          /\baria-label\s*=/.test(openingTag) || /\baria-labelledby\s*=/.test(openingTag);
        if (hasAriaLabel) {
          continue;
        }

        const isIconSizedButton =
          tagName === "Button" && /\bsize\s*=\s*["']icon(?:-(?:xs|sm|lg))?["']/.test(openingTag);
        const isSelfClosing = openingTag.endsWith("/>");

        if (isIconSizedButton) {
          violations.push(
            `${relPath}:${lineNumber}: <Button size="icon*"> missing aria-label or aria-labelledby`,
          );
          continue;
        }

        if (isSelfClosing) {
          // Base UI `render={...}` delegates element & accessible name to the rendered element
          // or receives children from a parent wrapper like `DialogPrimitive.Close render={<Button />}`.
          const isBaseUiRenderProp =
            /\brender\s*=/.test(openingTag) ||
            /render\s*=\s*\{\s*$/.test(source.slice(Math.max(0, startIdx - 20), startIdx));
          if (isBaseUiRenderProp) {
            continue;
          }
          // Self-closing button/trigger (e.g. color swatch) has no text children
          violations.push(
            `${relPath}:${lineNumber}: self-closing <${tagName} /> missing aria-label or aria-labelledby`,
          );
          continue;
        }

        const closeIdx = findMatchingClosingTag(source, tagName, endIdx + 1);
        if (closeIdx === -1) {
          continue;
        }
        const body = source.slice(endIdx + 1, closeIdx);
        if (!hasVisibleTextContent(body)) {
          violations.push(
            `${relPath}:${lineNumber}: icon-only <${tagName}> missing aria-label or aria-labelledby`,
          );
        }
      }
    }

    expect(
      violations,
      `Found unlabeled icon-only button/trigger(s) — use <IconButton> or add aria-label / aria-labelledby:\n${violations.join("\n")}`,
    ).toEqual([]);
  });

  it("forbids responsive hidden-label triggers without aria-label or aria-labelledby (WCAG 4.1.2)", () => {
    const violations: string[] = [];
    const triggerTagRegex = /<(Button|button|PopoverTrigger|TooltipTrigger)\b/g;
    const responsiveHiddenRegex =
      /\bhidden\s+(?:sm|md|lg|xl|2xl):(?:inline|inline-block|inline-flex|block|flex)\b/;

    for (const file of files) {
      const relPath = relative(process.cwd(), file);
      if (ALLOWED_BUTTON_WRAPPER_FILES.has(relPath)) {
        continue;
      }
      const source = stripComments(readFileSync(file, "utf8"));
      for (const match of source.matchAll(triggerTagRegex)) {
        const tagName = match[1];
        const startIdx = match.index ?? 0;
        const lineNumber = source.slice(0, startIdx).split("\n").length;
        const endIdx = findOpeningTagEnd(source, startIdx, match[0].length);
        const openingTag = source.slice(startIdx, endIdx + 1);

        if (/\baria-label\s*=/.test(openingTag) || /\baria-labelledby\s*=/.test(openingTag)) {
          continue;
        }
        if (openingTag.endsWith("/>")) {
          continue;
        }

        const closeIdx = findMatchingClosingTag(source, tagName, endIdx + 1);
        if (closeIdx === -1) {
          continue;
        }
        const body = source.slice(endIdx + 1, closeIdx);
        if (responsiveHiddenRegex.test(body)) {
          // Strip elements hidden below a responsive breakpoint; if no visible text remains,
          // the trigger becomes icon-only below that breakpoint and requires aria-label.
          const bodyWithoutResponsiveHidden = body.replace(
            /<([A-Za-z][\w.]*)\b[^>]*\bhidden\s+(?:sm|md|lg|xl|2xl):(?:inline|inline-block|inline-flex|block|flex)\b[^>]*>[\s\S]*?<\/\1>/g,
            "",
          );
          if (!hasVisibleTextContent(bodyWithoutResponsiveHidden)) {
            violations.push(
              `${relPath}:${lineNumber}: responsive <${tagName}> hides label text below breakpoint without aria-label`,
            );
          }
        }
      }
    }

    expect(
      violations,
      `Found responsive trigger(s) hiding text below a breakpoint without aria-label:\n${violations.join("\n")}`,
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

function blendHex(fgHex: string, bgHex: string, alpha: number): string {
  const fg = fgHex.replace("#", "");
  const bg = bgHex.replace("#", "");
  const channels = [0, 2, 4].map((offset) => {
    const f = Number.parseInt(fg.slice(offset, offset + 2), 16);
    const b = Number.parseInt(bg.slice(offset, offset + 2), 16);
    return Math.round(f * alpha + b * (1 - alpha))
      .toString(16)
      .padStart(2, "0");
  });
  return `#${channels.join("")}`;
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

  it("ensures --color-text-muted and --color-text-secondary achieve >= 4.5:1 on popover, zinc-800, and glassmorphic surfaces (WCAG 1.4.3)", () => {
    const mutedHex = tokens["--color-text-muted"];
    const secondaryHex = tokens["--color-text-secondary"];
    const tooltipHex = tokens["--color-bg-tooltip"];
    expect(mutedHex, "Missing token --color-text-muted in @theme").toBeDefined();
    expect(secondaryHex, "Missing token --color-text-secondary in @theme").toBeDefined();
    expect(tooltipHex, "Missing token --color-bg-tooltip in @theme").toBeDefined();

    const migratedSurfaces: ReadonlyArray<readonly [string, string]> = [
      ["bg-zinc-800", "#27272a"],
      ["bg-[#141a17]", "#141a17"],
      ["bg-bg-tooltip", tooltipHex],
      ["bg-white/5 over bg-bg-tooltip", blendHex("#ffffff", tooltipHex, 0.05)],
    ];

    const failures: string[] = [];
    for (const [fgName, fgHex] of [
      ["--color-text-muted", mutedHex],
      ["--color-text-secondary", secondaryHex],
    ] as const) {
      for (const [bgName, bgHex] of migratedSurfaces) {
        const ratio = contrastRatio(fgHex, bgHex);
        if (ratio < 4.5) {
          failures.push(`${fgName} (${fgHex}) on ${bgName} (${bgHex}) = ${ratio.toFixed(2)}:1`);
        }
      }
    }

    expect(failures, `Failing migrated surface contrast pairs:\n${failures.join("\n")}`).toEqual(
      [],
    );
  });
});
