import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";

import { onFormSubmit, useAppForm } from "@/components/form";

import { type ConditionPart, ConditionsField, conditionsText, type ConditionsValue, conditionsValue } from "./conditions";
import type { DefinitionsView } from "./definitions";

const definitions = {
  features: [],
  quotas: [],
  meters: [],
  tier_groups: [{ name: "plan", title: "会员", description: "", levels: [{ level: 1, title: "基础版" }] }],
  eligibility_rules: [{ name: "new_user", title: "注册 7 天内的新用户", description: "" }],
  platforms: [{ name: "web", title: "网页", description: "" }],
  os: [{ name: "ios", title: "iOS", description: "" }],
};
vi.mock("../queries", async (importOriginal) => ({
  ...(await importOriginal()),
  billingDefinitionsQuery: () => ({ queryKey: ["definitions"], queryFn: async () => definitions }),
}));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

function Harness({ parts, onSubmit }: { parts: ConditionPart[]; onSubmit: (v: ConditionsValue) => void }) {
  const form = useAppForm({ defaultValues: { c: conditionsValue({ rules: ["gone"] }) }, onSubmit: ({ value }) => onSubmit(value.c) });
  return (
    <form onSubmit={onFormSubmit(form)}>
      <form.AppField name="c">{() => <ConditionsField label="谁能用" parts={parts} />}</form.AppField>
    </form>
  );
}

let root: ReturnType<typeof createRoot> | undefined;

afterEach(() => {
  if (root) act(() => root?.unmount());
  root = undefined;
  document.body.innerHTML = "";
});

async function mount(parts: ConditionPart[], onSubmit = vi.fn()) {
  root = createRoot(document.body.appendChild(document.createElement("div")));
  await act(async () =>
    root?.render(
      <QueryClientProvider client={new QueryClient()}>
        <Harness parts={parts} onSubmit={onSubmit} />
      </QueryClientProvider>,
    ),
  );
  // 等登记的名字取回来。
  await act(async () => new Promise((resolve) => setTimeout(resolve, 0)));
}

describe("ConditionsField", () => {
  it("只显示这处用途允许的条件；勾选写回条件，停用的条件仍列出、可以取消", async () => {
    const onSubmit = vi.fn();
    await mount(["rules"], onSubmit);
    expect(document.body.textContent).toContain("注册 7 天内的新用户");
    expect(document.body.textContent).toContain("已停用（gone）");
    expect(document.body.textContent).not.toContain("网页");
    expect(document.body.textContent).not.toContain("最低会员级别");
    await act(async () => document.querySelector<HTMLElement>("#c-rules-new_user")!.click());
    await act(async () => document.querySelector<HTMLElement>("#c-rules-gone")!.click());
    await act(async () => document.querySelector("form")!.requestSubmit());
    expect(onSubmit).toHaveBeenLastCalledWith(expect.objectContaining({ rules: ["new_user"] }));
  });

  it("客户端条件和会员级别；只有一个档位组和级别时直接选上", async () => {
    const onSubmit = vi.fn();
    await mount(["client", "tier"], onSubmit);
    expect(document.body.textContent).toContain("网页");
    expect(document.body.textContent).not.toContain("注册 7 天内的新用户");
    await act(async () => document.querySelector<HTMLElement>("#c-platforms-web")!.click());
    const limit = [...document.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent === "限定会员级别")!;
    await act(async () => limit.click());
    expect(document.getElementById("c-group")).not.toBeNull();
    await act(async () => document.querySelector("form")!.requestSubmit());
    expect(onSubmit).toHaveBeenLastCalledWith(
      expect.objectContaining({ platforms: ["web"], min_tier: { group: "plan", min_tier_level: "1" } }),
    );
  });
});

describe("conditionsText", () => {
  it("把条件说成白话，空的是 none", () => {
    const defs = {
      platformTitle: (v: string) => (v === "web" ? "网页" : v),
      osTitle: (v: string) => v,
      tierText: () => "会员 · 基础版",
      ruleTitle: (v: string) => (v === "new_user" ? "新用户" : v),
    } as unknown as DefinitionsView;
    expect(conditionsText(undefined, defs)).toBe("所有用户");
    expect(conditionsText({}, defs, "不限")).toBe("不限");
    expect(
      conditionsText({ platforms: ["web"], min_version: "2.0", min_tier: { group: "plan", min_tier_level: 1 }, rules: ["new_user"] }, defs),
    ).toBe("网页；版本 ≥ 2.0；会员 · 基础版及以上；新用户");
  });
});
