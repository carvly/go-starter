import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, describe, expect, it } from "vitest";

import { PromotionFormDrawer } from "./form";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root | undefined;

afterEach(() => {
  if (root) act(() => root?.unmount());
  root = undefined;
  document.body.innerHTML = "";
});

describe("PromotionFormDrawer", () => {
  it("减价方式只保留对应字段，金额从空行开始", async () => {
    const client = new QueryClient();
    client.setQueryData(["billing", "definitions"], {
      features: [],
      quotas: [],
      tier_groups: [],
      meters: [],
      eligibility_rules: [],
      platforms: [],
      os: [],
    });
    client.setQueryData(["billing", "channels"], { items: [] });
    root = createRoot(document.body.appendChild(document.createElement("div")));
    act(() =>
      root?.render(
        <QueryClientProvider client={client}>
          <PromotionFormDrawer />
        </QueryClientProvider>,
      ),
    );
    const trigger = [...document.querySelectorAll<HTMLButtonElement>("button")].find((v) => v.textContent === "新建优惠")!;
    await act(async () => trigger.click());
    await act(async () => document.getElementById("discount.type")?.click());
    const amount = [...document.querySelectorAll<HTMLElement>("[role=option]")].find((v) => v.textContent === "每件减金额")!;
    await act(async () => amount.click());

    expect(document.getElementById("discount.amounts[0].currency")).toBeNull();
    const add = [...document.querySelectorAll<HTMLButtonElement>("button")].find((v) => v.textContent === "添加金额")!;
    await act(async () => add.click());
    expect(document.getElementById("discount.amounts[0].currency")).not.toBeNull();

    await act(async () => document.getElementById("discount.type")?.click());
    const percent = [...document.querySelectorAll<HTMLElement>("[role=option]")].find((v) => v.textContent === "按百分比减")!;
    await act(async () => percent.click());
    expect((document.getElementById("discount.percent") as HTMLInputElement).value).toBe("");
  });
});
