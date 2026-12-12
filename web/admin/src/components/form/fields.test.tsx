import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";
import { z } from "zod";

import { enumInput, moneyInput } from "@/lib/field-schemas";

import { onFormSubmit, useAppForm } from ".";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const schema = z.object({
  price: moneyInput({ title: "单价", required: true, min: 1 }),
  level: z.enum(["low", "high"], { error: "请选择" }),
  day: z.iso.date(),
  at: z.iso.datetime({ offset: true }),
});

function Harness({ onSubmit }: { onSubmit: (v: z.output<typeof schema>) => void }) {
  const form = useAppForm({
    defaultValues: { price: "", level: "", day: "2026-11-09", at: "" },
    validators: { onSubmit: schema },
    onSubmit: ({ value }) => onSubmit(schema.parse(value)),
  });
  return (
    <form onSubmit={onFormSubmit(form)}>
      <form.AppField name="price">{(f) => <f.MoneyField label="单价" />}</form.AppField>
      <form.AppField name="level">
        {(f) => (
          <f.SelectField
            label="级别"
            options={[
              { value: "low", label: "低" },
              { value: "high", label: "高" },
            ]}
          />
        )}
      </form.AppField>
      <form.AppField name="day">{(f) => <f.DateField label="日期" />}</form.AppField>
      <form.AppField name="at">{(f) => <f.DateTimeField label="时间" />}</form.AppField>
    </form>
  );
}

function type(input: HTMLInputElement, value: string) {
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, value);
  input.dispatchEvent(new Event("input", { bubbles: true }));
}

const field = (label: string) =>
  [...document.querySelectorAll<HTMLElement>("[data-slot=field]")].find((el) => el.querySelector("label")?.textContent === label)!;

afterEach(() => {
  document.body.innerHTML = "";
});

describe("字段组件", () => {
  it("没填的字段提交时显示错误；填好后按接口的类型提交", async () => {
    const onSubmit = vi.fn();
    const root = createRoot(document.body.appendChild(document.createElement("div")));
    act(() => root.render(<Harness onSubmit={onSubmit} />));
    const form = document.querySelector("form")!;

    await act(async () => form.requestSubmit());
    expect(onSubmit).not.toHaveBeenCalled();
    expect(field("单价").textContent).toContain("请输入单价");
    expect(field("级别").textContent).toContain("请选择");
    expect(field("日期").textContent).toContain("2026-11-09");

    act(() => type(document.querySelector<HTMLInputElement>('input[name="price"]')!, "12.5"));

    await act(async () => document.querySelector<HTMLElement>("#level")!.click());
    const high = [...document.querySelectorAll<HTMLElement>("[role=option]")].find((el) => el.textContent === "高")!;
    await act(async () => high.click());

    await act(async () => document.querySelector<HTMLElement>("#at")!.click());
    act(() => type(document.querySelector<HTMLInputElement>('input[aria-label="时间"]')!, "08:30"));

    await act(async () => form.requestSubmit());
    expect(onSubmit).toHaveBeenCalledTimes(1);
    const v = onSubmit.mock.calls[0][0];
    expect(v).toMatchObject({ price: 1250, level: "high", day: "2026-11-09" });
    const at = new Date(v.at);
    expect([at.getHours(), at.getMinutes()]).toEqual([8, 30]);
    act(() => root.unmount());
  });

  it("金额输入框后面显示币种的单位：人民币是元，其它币种写代码；JPY 按整数换算", async () => {
    const onSubmit = vi.fn();
    function Money({ currency }: { currency?: string }) {
      const money = z.object({ price: moneyInput({ title: "价格", required: true, currency }) });
      const form = useAppForm({
        defaultValues: { price: "" },
        validators: { onSubmit: money },
        onSubmit: ({ value }) => onSubmit(money.parse(value)),
      });
      return (
        <form onSubmit={onFormSubmit(form)}>
          <form.AppField name="price">{(f) => <f.MoneyField label="价格" currency={currency} />}</form.AppField>
        </form>
      );
    }
    const unit = () => document.querySelector('input[name="price"]')!.nextElementSibling?.textContent;
    const root = createRoot(document.body.appendChild(document.createElement("div")));
    act(() => root.render(<Money currency="CNY" />));
    expect(unit()).toBe("元");
    act(() => root.render(<Money currency="USD" />));
    expect(unit()).toBe("USD");
    act(() => root.render(<Money currency="JPY" />));
    expect(unit()).toBe("JPY");
    act(() => type(document.querySelector<HTMLInputElement>('input[name="price"]')!, "1000"));
    await act(async () => document.querySelector("form")!.requestSubmit());
    expect(onSubmit).toHaveBeenLastCalledWith({ price: 1000 });
    act(() => root.unmount());
  });

  it("clearable 的下拉框选过之后可以清回未选择", async () => {
    const onSubmit = vi.fn();
    const optional = z.object({ color: enumInput(["red", "blue"], { title: "颜色" }) });
    function Optional() {
      const form = useAppForm({
        defaultValues: { color: "red" },
        validators: { onSubmit: optional },
        onSubmit: ({ value }) => onSubmit(optional.parse(value)),
      });
      return (
        <form onSubmit={onFormSubmit(form)}>
          <form.AppField name="color">
            {(f) => (
              <f.SelectField
                label="颜色"
                clearable
                options={[
                  { value: "red", label: "红" },
                  { value: "blue", label: "蓝" },
                ]}
              />
            )}
          </form.AppField>
        </form>
      );
    }
    const root = createRoot(document.body.appendChild(document.createElement("div")));
    act(() => root.render(<Optional />));
    await act(async () => document.querySelector<HTMLElement>('[aria-label="清除"]')!.click());
    expect(document.querySelector('[aria-label="清除"]')).toBeNull();
    await act(async () => document.querySelector("form")!.requestSubmit());
    expect(onSubmit).toHaveBeenCalledWith({ color: undefined });
    act(() => root.unmount());
  });

  it("时长填数字、选单位，提交 ISO 写法；组合写法原样保留", async () => {
    const onSubmit = vi.fn();
    function Period({ initial }: { initial: string }) {
      const form = useAppForm({ defaultValues: { period: initial }, onSubmit: ({ value }) => onSubmit(value) });
      return (
        <form onSubmit={onFormSubmit(form)}>
          <form.AppField name="period">{(f) => <f.PeriodField label="周期" />}</form.AppField>
        </form>
      );
    }
    const root = createRoot(document.body.appendChild(document.createElement("div")));
    act(() => root.render(<Period initial="" />));
    const input = document.getElementById("period") as HTMLInputElement;
    act(() => type(input, "3"));
    await act(async () => document.querySelector("form")!.requestSubmit());
    expect(onSubmit).toHaveBeenLastCalledWith({ period: "P3M" });

    await act(async () => document.querySelector<HTMLElement>('[aria-label="周期的单位"]')!.click());
    const day = [...document.querySelectorAll<HTMLElement>("[role=option]")].find((v) => v.textContent === "天")!;
    await act(async () => day.click());
    await act(async () => document.querySelector("form")!.requestSubmit());
    expect(onSubmit).toHaveBeenLastCalledWith({ period: "P3D" });

    act(() => type(document.getElementById("period") as HTMLInputElement, ""));
    await act(async () => document.querySelector("form")!.requestSubmit());
    expect(onSubmit).toHaveBeenLastCalledWith({ period: "" });
    act(() => root.unmount());

    const again = createRoot(document.body.appendChild(document.createElement("div")));
    act(() => again.render(<Period initial="P1Y6M" />));
    expect((document.getElementById("period") as HTMLInputElement).value).toBe("P1Y6M");
    act(() => again.unmount());
  });

  it("多值字段点常用值或回车加入，可以移除", async () => {
    const onSubmit = vi.fn();
    function Tags() {
      const form = useAppForm({ defaultValues: { regions: [] as string[] }, onSubmit: ({ value }) => onSubmit(value) });
      return (
        <form onSubmit={onFormSubmit(form)}>
          <form.AppField name="regions" mode="array">
            {(f) => (
              <f.TagsField label="地区" suggestions={[{ value: "CN", label: "中国大陆" }]} normalize={(v) => v.trim().toUpperCase()} />
            )}
          </form.AppField>
        </form>
      );
    }
    const root = createRoot(document.body.appendChild(document.createElement("div")));
    act(() => root.render(<Tags />));
    const add = [...document.querySelectorAll("button")].find((b) => b.textContent === "+ 中国大陆")!;
    await act(async () => add.click());
    const input = document.getElementById("regions") as HTMLInputElement;
    act(() => type(input, " hk "));
    await act(async () => input.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true })));
    await act(async () => document.querySelector("form")!.requestSubmit());
    expect(onSubmit).toHaveBeenLastCalledWith({ regions: ["CN", "HK"] });
    await act(async () => document.querySelector<HTMLElement>('[aria-label="移除 CN"]')!.click());
    await act(async () => document.querySelector("form")!.requestSubmit());
    expect(onSubmit).toHaveBeenLastCalledWith({ regions: ["HK"] });
    act(() => root.unmount());
  });

  it("多选只能勾选给定的项，已停用的值仍列出可以取消，没有可选项时显示提示", async () => {
    const onSubmit = vi.fn();
    function Checklist({ options }: { options: { value: string; label: string; description?: string }[] }) {
      const form = useAppForm({ defaultValues: { rules: ["gone"] }, onSubmit: ({ value }) => onSubmit(value) });
      return (
        <form onSubmit={onFormSubmit(form)}>
          <form.AppField name="rules" mode="array">
            {(f) => <f.ChecklistField label="条件" options={options} empty="还没有可选的条件" />}
          </form.AppField>
        </form>
      );
    }
    const root = createRoot(document.body.appendChild(document.createElement("div")));
    act(() => root.render(<Checklist options={[{ value: "new_user", label: "新注册的用户", description: "注册 7 天内" }]} />));
    expect(document.body.textContent).toContain("新注册的用户");
    expect(document.body.textContent).toContain("注册 7 天内");
    expect(document.body.textContent).toContain("已停用（gone）");
    expect(document.querySelector("input:not([type=checkbox]):not([type=hidden])")).toBeNull();
    await act(async () => document.querySelector<HTMLElement>("#rules-new_user")!.click());
    await act(async () => document.querySelector<HTMLElement>("#rules-gone")!.click());
    await act(async () => document.querySelector("form")!.requestSubmit());
    expect(onSubmit).toHaveBeenLastCalledWith({ rules: ["new_user"] });
    act(() => root.unmount());

    const empty = createRoot(document.body.appendChild(document.createElement("div")));
    act(() => empty.render(<Checklist options={[]} />));
    expect(document.body.textContent).toContain("已停用（gone）");
    act(() => empty.unmount());
  });

  it("PickerField 显示名称、提交 ID：搜索结果里选，已选的可以移除，多选不重复", async () => {
    const onSubmit = vi.fn();
    const all = [
      { value: "p1", label: "Pro 会员卡" },
      { value: "p2", label: "基础会员卡" },
    ];
    const useSource = ({ q }: { q: string; selected: readonly string[] }) => ({
      results: all.filter((o) => o.label.includes(q)),
      labelOf: (v: string) => all.find((o) => o.value === v)?.label,
    });
    function Picker() {
      const form = useAppForm({ defaultValues: { ids: ["p1"] }, onSubmit: ({ value }) => onSubmit(value) });
      return (
        <form onSubmit={onFormSubmit(form)}>
          <form.AppField name="ids" mode="array">
            {(f) => <f.PickerField label="商品" multiple useSource={useSource} />}
          </form.AppField>
        </form>
      );
    }
    const root = createRoot(document.body.appendChild(document.createElement("div")));
    act(() => root.render(<Picker />));
    const pick = (label: string) =>
      [...document.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.startsWith(label))!;
    expect(pick("Pro 会员卡").disabled).toBe(true);
    await act(async () => pick("基础会员卡").click());
    await act(async () => document.querySelector<HTMLElement>('button[aria-label="移除 Pro 会员卡"]')!.click());
    await act(async () => document.querySelector("form")!.requestSubmit());
    expect(onSubmit).toHaveBeenLastCalledWith({ ids: ["p2"] });
    act(() => root.unmount());
  });
});
