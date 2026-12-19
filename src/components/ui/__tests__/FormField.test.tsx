import { Button } from "@/components/ui/button";
import { FormField } from "@/components/ui/form-field";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

/**
 * Compile-time contract verification: TypeScript must reject unlabeled usages of
 * Input, Textarea, Switch, and icon-sized Button primitives (WCAG 4.1.2).
 */
function _verifyPrimitiveCompileTimeContracts() {
  return (
    <>
      {/* @ts-expect-error Input requires id, aria-label, or aria-labelledby */}
      <Input placeholder="Unlabeled input" />
      {/* @ts-expect-error Textarea requires id, aria-label, or aria-labelledby */}
      <Textarea placeholder="Unlabeled textarea" />
      {/* @ts-expect-error Switch requires id, aria-label, or aria-labelledby */}
      <Switch checked={false} />
      {/* @ts-expect-error Icon-sized Button requires aria-label or aria-labelledby */}
      <Button size="icon">+</Button>
      {/* @ts-expect-error Icon-sm Button requires aria-label or aria-labelledby */}
      <Button size="icon-sm">x</Button>

      {/* Valid usages */}
      <Input aria-label="Search" />
      <Input id="field-input" />
      <Textarea aria-label="Notes" />
      <Switch aria-label="Enable feature" checked={false} />
      <Button size="icon" aria-label="Add item">
        +
      </Button>
      <Button>Visible text button</Button>
    </>
  );
}
void _verifyPrimitiveCompileTimeContracts;

describe("FormField primitive", () => {
  it("links Label htmlFor to child control id via render prop (WCAG H44)", () => {
    render(
      <FormField label="Target Host">
        {({ id }) => <Input id={id} placeholder="localhost" />}
      </FormField>,
    );

    const input = screen.getByLabelText("Target Host");
    expect(input.tagName).toBe("INPUT");
    expect(input.id).toBeTruthy();

    const label = document.querySelector(`label[for="${input.id}"]`);
    expect(label).not.toBeNull();
    expect(label?.textContent).toBe("Target Host");
  });

  it("supports visually hidden sr-only label mode (WCAG ARIA14)", () => {
    render(
      <FormField label="Filter value" hideLabel>
        {({ id }) => <Input id={id} placeholder="Value..." />}
      </FormField>,
    );

    const input = screen.getByLabelText("Filter value");
    expect(input.id).toBeTruthy();

    const label = document.querySelector(`label[for="${input.id}"]`);
    expect(label).not.toBeNull();
    expect(label?.className).toContain("sr-only");
  });

  it("attaches generated id to a direct single React element child", () => {
    render(
      <FormField label="Architecture notes">
        <textarea placeholder="Notes..." />
      </FormField>,
    );

    const textarea = screen.getByLabelText("Architecture notes");
    expect(textarea.tagName).toBe("TEXTAREA");
    expect(textarea.id).toBeTruthy();
  });
});
