import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";

import type { Trial } from "../queries";
import { TrialFormDrawer } from "./form";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root | undefined;

afterEach(() => {
  if (root) act(() => root?.unmount());
  root = undefined;
  document.body.innerHTML = "";
});

const level = { level: 2, title: "专业版" };
function definitions(groups: string[]) {
  return {
    features: [],
    quotas: [],
    tier_groups: groups.map((name) => ({ name, title: name === "plan" ? "会员" : "团队版", description: "", levels: [level] })),
    meters: [],
    eligibility_rules: [],
    platforms: [],
    os: [],
  };
}

async function open(node: ReactElement, groups: string[], button: string) {
  const client = new QueryClient();
  client.setQueryData(["billing", "definitions"], definitions(groups));
  root = createRoot(document.body.appendChild(document.createElement("div")));
  act(() => root?.render(<QueryClientProvider client={client}>{node}</QueryClientProvider>));
  const trigger = [...document.querySelectorAll<HTMLButtonElement>("button")].find((v) => v.textContent === button)!;
  await act(async () => trigger.click());
}

const groupText = () => document.getElementById("tier_group")?.querySelector("[data-slot=select-value]")?.textContent;

describe("TrialFormDrawer", () => {
  it("只有一种会员时直接选上，能选试用内容；有多种时先选会员", async () => {
    await open(<TrialFormDrawer />, ["plan"], "新建免费试用");
    expect(groupText()).toBe("会员");
    expect(document.getElementById("product_id")).not.toBeNull();
    act(() => root?.unmount());
    document.body.innerHTML = "";

    await open(<TrialFormDrawer />, ["plan", "team"], "新建免费试用");
    expect(groupText()).toBe("请选择");
    expect(document.getElementById("product_id")).toBeNull();
    expect(document.body.textContent).toContain("先选会员，再选试用内容");
  });

  it("开发没有登记条件时“谁能领”显示不限，不把可选项当成缺失", async () => {
    await open(<TrialFormDrawer />, ["plan"], "新建免费试用");
    expect(document.body.textContent).toContain("暂无可选的条件，不限。");
    expect(document.body.textContent).not.toContain("暂无可选的条件。产品已有的能力");
  });

  it("只换了会员也算修改，关闭前确认", async () => {
    await open(<TrialFormDrawer />, ["plan", "team"], "新建免费试用");
    await act(async () => document.getElementById("tier_group")?.click());
    const team = [...document.querySelectorAll<HTMLElement>("[role=option]")].find((v) => v.textContent === "团队版")!;
    await act(async () => team.click());
    expect(groupText()).toBe("团队版");
    const cancel = [...document.querySelectorAll<HTMLButtonElement>("button")].find((v) => v.textContent === "取消")!;
    await act(async () => cancel.click());
    await vi.waitFor(() => expect(document.body.textContent).toContain("放弃未保存的修改"));
  });

  it("没选会员就保存：错误显示在会员上并聚焦，不是落在看不见的试用内容上", async () => {
    await open(<TrialFormDrawer />, ["plan", "team"], "新建免费试用");
    await act(async () => document.querySelector<HTMLFormElement>("[data-slot=form-drawer] form")?.requestSubmit());
    await vi.waitFor(() => expect(document.body.textContent).toContain("请选择会员"));
    await vi.waitFor(() => expect(document.activeElement).toBe(document.getElementById("tier_group")));
  });

  it("编辑时会员不能改", async () => {
    const trial: Trial = {
      id: "01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e5f",
      tier_group: "team",
      level: 2,
      product_title: "团队月卡",
      product_status: "active",
      product_id: "01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e60",
      duration: "P3D",
      conditions: {},
      status: "active",
      claimed_count: 0,
      version: 1,
      created_at: "2026-12-01T00:00:00Z",
      updated_at: "2026-12-01T00:00:00Z",
    };
    await open(<TrialFormDrawer trial={trial} trigger={<button>编辑</button>} />, ["plan", "team"], "编辑");
    expect(groupText()).toBe("团队版");
    expect(
      document.getElementById("tier_group")?.hasAttribute("disabled") ||
        document.getElementById("tier_group")?.dataset.disabled !== undefined,
    ).toBe(true);
  });
});
