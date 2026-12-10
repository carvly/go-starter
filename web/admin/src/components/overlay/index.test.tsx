import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";
import { z } from "zod";

import { ApiError } from "@/api/errors";
import { useAppForm } from "@/components/form";
import { textInput } from "@/lib/field-schemas";

import { FormDialog, FormDrawer, useFormOpen } from ".";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const schema = z.object({ name: textInput({ title: "名称", required: true }), note: textInput({ title: "备注" }) });
type Value = z.input<typeof schema>;

type HarnessProps = {
  initial: Value;
  save: (v: Value) => Promise<void>;
  latest?: Value;
  loading?: boolean;
  container?: typeof FormDrawer;
};

function Harness({ initial, save, latest, loading, container: Container = FormDrawer }: HarnessProps) {
  const dialog = useFormOpen();
  const form = useAppForm({
    defaultValues: initial,
    validators: { onSubmit: schema },
    onSubmit: async ({ value }) => {
      await save(value);
      dialog.close();
    },
  });
  return (
    <Container
      trigger={<button>打开</button>}
      title="编辑"
      submitText="保存"
      form={form}
      open={dialog.open}
      onOpenChange={dialog.onOpenChange}
      onOpen={() => form.reset(initial)}
      onConflict={latest && (async () => form.reset(latest))}
      loading={loading}
    >
      <form.AppField name="name">{(f) => <f.TextField label="名称" tip="名称的说明" />}</form.AppField>
      <form.AppField name="note">{(f) => <f.TextField label="备注" />}</form.AppField>
    </Container>
  );
}

let root: Root | undefined;

afterEach(() => {
  if (root) act(() => root?.unmount());
  root = undefined;
  document.body.innerHTML = "";
});

function mount(props: Partial<HarnessProps> = {}) {
  root ??= createRoot(document.body.appendChild(document.createElement("div")));
  act(() => root?.render(<Harness initial={{ name: "原名", note: "" }} save={async () => {}} {...props} />));
}

const button = (name: string) => [...document.querySelectorAll<HTMLButtonElement>("button")].find((v) => v.textContent === name)!;
const input = (id: string) => document.getElementById(id) as HTMLInputElement;
const drawerOpen = () => document.querySelector("[data-slot=form-drawer]") !== null;
const dialogOpen = () => document.querySelector("[data-slot=dialog-content]") !== null;
const confirming = () => document.body.textContent?.includes("放弃未保存的修改？") ?? false;

async function open() {
  await act(async () => button("打开").click());
}

async function type(id: string, value: string) {
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input(id), value);
    input(id).dispatchEvent(new Event("input", { bubbles: true }));
  });
}

async function escape() {
  await act(async () => {
    document.activeElement?.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
  });
}

async function submit() {
  await act(async () => document.querySelector<HTMLFormElement>("[data-slot=form-drawer] form")?.requestSubmit());
}

describe("FormDrawer", () => {
  it("没有修改时直接关闭", async () => {
    mount();
    await open();
    expect(drawerOpen()).toBe(true);
    await escape();
    expect(confirming()).toBe(false);
    await vi.waitFor(() => expect(drawerOpen()).toBe(false));
  });

  it("有修改时 Esc、关闭、取消都先确认；继续编辑保留内容，放弃后下次打开是原来的内容", async () => {
    mount();
    await open();
    await type("name", "新名");

    await escape();
    expect(confirming()).toBe(true);
    await act(async () => button("继续编辑").click());
    await vi.waitFor(() => expect(confirming()).toBe(false));
    expect(input("name").value).toBe("新名");

    await act(async () => button("关闭").click());
    expect(confirming()).toBe(true);
    await act(async () => button("继续编辑").click());
    await vi.waitFor(() => expect(confirming()).toBe(false));

    await act(async () => button("取消").click());
    expect(confirming()).toBe(true);
    await act(async () => button("放弃修改").click());
    await vi.waitFor(() => expect(drawerOpen()).toBe(false));

    await open();
    expect(input("name").value).toBe("原名");
  });

  it("改了又改回原值，按没有修改处理", async () => {
    mount();
    await open();
    await type("name", "新名");
    await type("name", "原名");
    await act(async () => button("取消").click());
    expect(confirming()).toBe(false);
    await vi.waitFor(() => expect(drawerOpen()).toBe(false));
  });

  it("保存成功后关闭，不问是否放弃", async () => {
    const save = vi.fn(async () => {});
    mount({ save });
    await open();
    await type("name", "新名");
    await submit();
    expect(save).toHaveBeenCalledOnce();
    expect(confirming()).toBe(false);
    await vi.waitFor(() => expect(drawerOpen()).toBe(false));
  });

  it("保存时发现被别人改过：换成最新内容，提示在固定头部，此时关闭不再确认", async () => {
    const save = vi.fn(async () => {
      throw new ApiError(409, "thing_conflict", "版本冲突");
    });
    mount({ save, latest: { name: "别人改的", note: "" } });
    await open();
    await type("name", "新名");
    await submit();
    await vi.waitFor(() => expect(input("name").value).toBe("别人改的"));
    const notice = [...document.querySelectorAll("[role=alert]")].find((el) => el.textContent?.includes("表单已换成最新内容"));
    expect(notice).toBeDefined();
    expect(notice?.closest("[data-slot=form-body]")).toBeNull();

    await escape();
    expect(confirming()).toBe(false);
    await vi.waitFor(() => expect(drawerOpen()).toBe(false));
  });

  it("提交后有字段出错，聚焦第一个出错的字段", async () => {
    mount({ initial: { name: "", note: "" } });
    await open();
    await type("note", "只填了备注");
    input("note").focus();
    await submit();
    await vi.waitFor(() => expect(document.activeElement).toBe(input("name")));
  });

  it("提交进行中不接受关闭；保存成功后关闭，再打开时没有残留的确认框", async () => {
    let resolve!: () => void;
    const save = vi.fn(() => new Promise<void>((r) => (resolve = r)));
    mount({ save });
    await open();
    await type("name", "新名");
    await submit();
    expect(button("取消").disabled).toBe(true);
    await escape();
    expect(confirming()).toBe(false);
    expect(drawerOpen()).toBe(true);

    await act(async () => resolve());
    await vi.waitFor(() => expect(drawerOpen()).toBe(false));
    expect(confirming()).toBe(false);
    await open();
    expect(confirming()).toBe(false);
  });

  it("数据还没取到时不显示字段、不能保存；取到后换成预填的内容，没动过就直接关闭", async () => {
    mount({ initial: { name: "", note: "" }, loading: true });
    await open();
    expect(input("name")).toBeNull();
    expect(document.body.textContent).toContain("加载中");
    expect(button("保存").disabled).toBe(true);

    mount({ initial: { name: "预填", note: "" }, loading: false });
    expect(input("name").value).toBe("预填");
    expect(button("保存").disabled).toBe(false);
    await escape();
    expect(confirming()).toBe(false);
    await vi.waitFor(() => expect(drawerOpen()).toBe(false));
  });
});

describe("FormDialog", () => {
  it("和抽屉一样：有修改时 Esc、关闭先确认，没修改直接关闭", async () => {
    mount({ container: FormDialog });
    await open();
    await escape();
    await vi.waitFor(() => expect(dialogOpen()).toBe(false));

    await open();
    await type("name", "新名");
    await escape();
    expect(confirming()).toBe(true);
    await act(async () => button("继续编辑").click());
    await vi.waitFor(() => expect(confirming()).toBe(false));
    await act(async () => button("关闭").click());
    expect(confirming()).toBe(true);
    await act(async () => button("放弃修改").click());
    await vi.waitFor(() => expect(dialogOpen()).toBe(false));
  });
});
