import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, describe, expect, it } from "vitest";

import type { Trial } from "../queries";
import { TrialFormDialog } from "./form";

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

const groupText = () => document.getElementById("trial-group")?.querySelector("[data-slot=select-value]")?.textContent;

describe("TrialFormDialog", () => {
  it("只有一种会员时直接选上，能选试用内容；有多种时先选会员", async () => {
    await open(<TrialFormDialog />, ["plan"], "新建免费试用");
    expect(groupText()).toBe("会员");
    expect(document.getElementById("product_id")).not.toBeNull();
    act(() => root?.unmount());
    document.body.innerHTML = "";

    await open(<TrialFormDialog />, ["plan", "team"], "新建免费试用");
    expect(groupText()).toBe("请选择");
    expect(document.getElementById("product_id")).toBeNull();
    expect(document.body.textContent).toContain("先选会员，再选试用内容");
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
    await open(<TrialFormDialog trial={trial} trigger={<button>编辑</button>} />, ["plan", "team"], "编辑");
    expect(groupText()).toBe("团队版");
    expect(
      document.getElementById("trial-group")?.hasAttribute("disabled") ||
        document.getElementById("trial-group")?.dataset.disabled !== undefined,
    ).toBe(true);
  });
});
