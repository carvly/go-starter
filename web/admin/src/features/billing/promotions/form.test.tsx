import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";

import { ApiError } from "@/api/errors";

import { PromotionFormDrawer } from "./form";

// 适用商品的选择框会查商品：给空结果，不发真实请求，记下筛选条件。
const { optionFilters, saveMock } = vi.hoisted(() => ({ optionFilters: [] as unknown[], saveMock: vi.fn() }));
vi.mock("../queries", async (importOriginal) => ({
  ...(await importOriginal()),
  billingProductOptionsQuery: (filter: unknown) => {
    optionFilters.push(filter);
    return { queryKey: ["product-options", filter], queryFn: async () => ({ items: [] }) };
  },
  useSavePromotion: () => ({ mutateAsync: saveMock }),
}));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root | undefined;

afterEach(() => {
  if (root) act(() => root?.unmount());
  root = undefined;
  document.body.innerHTML = "";
  optionFilters.length = 0;
  saveMock.mockReset();
});

const options = () => [...document.querySelectorAll<HTMLElement>("[role=option]")];

async function choose(id: string, option: string) {
  await act(async () => document.getElementById(id)?.click());
  await act(async () =>
    options()
      .find((v) => v.textContent === option)!
      .click(),
  );
}

async function open(productId?: string) {
  const client = new QueryClient();
  client.setQueryData(["billing", "definitions"], {
    levels: [
      { level: 1, title: "基础版" },
      { level: 2, title: "专业版" },
    ],
    eligibility_rules: [],
    platforms: [],
    os: [],
  });
  client.setQueryData(["billing", "channels"], { items: [], currency: "CNY" });
  root = createRoot(document.body.appendChild(document.createElement("div")));
  act(() =>
    root?.render(
      <QueryClientProvider client={client}>
        <PromotionFormDrawer productId={productId} />
      </QueryClientProvider>,
    ),
  );
  const trigger = [...document.querySelectorAll<HTMLButtonElement>("button")].find((v) => v.textContent === "新建优惠")!;
  await act(async () => trigger.click());
}

describe("PromotionFormDrawer", () => {
  it("减价方式只保留对应字段，金额是一个数", async () => {
    await open();
    expect(document.getElementById("discount.amount_cents")).toBeNull();
    await choose("discount.type", "每件减金额");
    expect(document.getElementById("discount.percent")).toBeNull();
    expect(document.getElementById("discount.amount_cents")).not.toBeNull();

    await choose("discount.type", "按百分比减");
    expect((document.getElementById("discount.percent") as HTMLInputElement).value).toBe("");
    expect(document.getElementById("discount.amount_cents")).toBeNull();
  });

  it("会员专享价：限定最低会员级别时先选最低一级，可以改高", async () => {
    await open();
    expect(document.body.textContent).toContain("不限会员级别。");
    const limit = [...document.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent === "限定会员级别")!;
    await act(async () => limit.click());
    const level = () => document.getElementById("conditions-level")?.querySelector("[data-slot=select-value]")?.textContent;
    expect(level()).toBe("基础版及以上");
    await choose("conditions-level", "专业版及以上");
    expect(level()).toBe("专业版及以上");
  });

  it("适用商品只能搜会员卡；保存时后端说选了订阅商品，错误显示在适用商品下", async () => {
    const productId = "01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e5f";
    await open(productId);
    expect(optionFilters).toContainEqual(expect.objectContaining({ kind: ["membership_card"] }));

    const name = document.getElementById("name") as HTMLInputElement;
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(name, "首单 8 折");
    act(() => name.dispatchEvent(new Event("input", { bubbles: true })));
    saveMock.mockRejectedValue(new ApiError(400, "promotion_product_not_card", "优惠只能用于会员卡"));
    await act(async () => document.querySelector<HTMLFormElement>("[data-slot=form-drawer] form")?.requestSubmit());

    expect(saveMock).toHaveBeenCalledWith(expect.objectContaining({ body: expect.objectContaining({ product_ids: [productId] }) }));
    const products = [...document.querySelectorAll<HTMLElement>("[data-slot=field]")].find((el) =>
      el.querySelector("label")?.textContent?.includes("适用商品"),
    );
    expect(products?.textContent).toContain("优惠只能用于会员卡");
  });
});
