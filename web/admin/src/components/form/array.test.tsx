import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";
import { z } from "zod";

import { onFormSubmit, useAppForm } from ".";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const schema = z.object({
  items: z
    .array(z.object({ name: z.string() }))
    .min(1)
    .max(3),
});

function Harness({ onSubmit }: { onSubmit: (value: z.output<typeof schema>) => void }) {
  const form = useAppForm({
    defaultValues: { items: [{ name: "第一" }] },
    validators: { onSubmit: schema },
    onSubmit: ({ value }) => onSubmit(schema.parse(value)),
  });
  return (
    <form onSubmit={onFormSubmit(form)}>
      <form.AppField name="items" mode="array">
        {(f) => (
          <f.ArrayField label="项目" itemLabel="条目" min={1} max={3} createItem={() => ({ name: "" })}>
            {(index) => (
              <form.AppField name={`items[${index}].name`}>{(child) => <child.TextField label={`名称 ${index + 1}`} />}</form.AppField>
            )}
          </f.ArrayField>
        )}
      </form.AppField>
    </form>
  );
}

afterEach(() => {
  document.body.innerHTML = "";
});

describe("ArrayField", () => {
  it("增行、删行和排序都修改表单值", async () => {
    const onSubmit = vi.fn();
    const root = createRoot(document.body.appendChild(document.createElement("div")));
    act(() => root.render(<Harness onSubmit={onSubmit} />));
    const button = (name: string) =>
      [...document.querySelectorAll<HTMLButtonElement>("button")].find(
        (b) => b.textContent === name || b.getAttribute("aria-label") === name,
      )!;

    await act(async () => button("添加条目").click());
    expect(document.querySelectorAll('input[name^="items["]')).toHaveLength(2);
    await act(async () => button("下移条目 1").click());
    await act(async () => button("删除条目 2").click());
    await act(async () => document.querySelector("form")!.requestSubmit());
    expect(onSubmit).toHaveBeenCalledWith({ items: [{ name: "" }] });

    expect(button("添加条目").disabled).toBe(false);
    await act(async () => button("添加条目").click());
    await act(async () => button("添加条目").click());
    expect(button("添加条目").disabled).toBe(true);
    act(() => root.unmount());
  });
});
