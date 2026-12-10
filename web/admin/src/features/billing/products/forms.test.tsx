import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";

import { ApiError } from "@/api/errors";

import { ListingFormDrawer } from "./listing-form";
import { ProductFormDrawer } from "./form";
import type { Product } from "../queries";

const { saveProductMock } = vi.hoisted(() => ({ saveProductMock: vi.fn() }));
vi.mock("../queries", async (importOriginal) => ({
  ...(await importOriginal()),
  useSaveProduct: () => ({ mutate: saveProductMock, mutateAsync: saveProductMock }),
}));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root | undefined;

// 表单要等业务能力和渠道取到才显示字段；测试没准备的，给空清单。
const emptyDefinitions = { features: [], quotas: [], tier_groups: [], meters: [], eligibility_rules: [], platforms: [], os: [] };

function mount(node: ReactElement, client = new QueryClient()) {
  if (!client.getQueryData(["billing", "definitions"])) client.setQueryData(["billing", "definitions"], emptyDefinitions);
  if (!client.getQueryData(["billing", "channels"])) client.setQueryData(["billing", "channels"], { items: [] });
  root = createRoot(document.body.appendChild(document.createElement("div")));
  act(() => root?.render(<QueryClientProvider client={client}>{node}</QueryClientProvider>));
}

function button(name: string) {
  return [...document.querySelectorAll<HTMLButtonElement>("button")].find((v) => v.textContent === name)!;
}

async function choose(id: string, option: string) {
  await act(async () => document.getElementById(id)?.click());
  const item = [...document.querySelectorAll<HTMLElement>("[role=option]")].find((v) => v.textContent === option)!;
  await act(async () => item.click());
}

afterEach(() => {
  if (root) act(() => root?.unmount());
  root = undefined;
  document.body.innerHTML = "";
  saveProductMock.mockReset();
  vi.restoreAllMocks();
});

describe("billing 嵌套表单", () => {
  it("权益按商品类型和权益类型显示对应字段", async () => {
    mount(<ProductFormDrawer />);
    await act(async () => button("新建商品").click());
    expect(document.getElementById("period")).not.toBeNull();
    expect(document.getElementById("grants[0].group")).not.toBeNull();
    expect(document.getElementById("grants[0].amount")).toBeNull();

    await choose("grants[0].type", "功能开关");
    expect(document.getElementById("grants[0].key")).not.toBeNull();
    expect(document.getElementById("grants[0].duration")).toBeNull();

    await choose("grants[0].type", "额度");
    expect(document.getElementById("grants[0].amount")).not.toBeNull();
    expect(document.getElementById("grants[0].per")).not.toBeNull();
    expect(document.getElementById("grants[0].kind")).toBeNull();

    await choose("kind", "消耗型");
    expect(document.getElementById("period")).toBeNull();
    expect(document.getElementById("grants[0].per")).toBeNull();
    expect(document.getElementById("grants[0].kind")).not.toBeNull();
    expect(document.getElementById("grants[0].valid_for")).not.toBeNull();
    await act(async () => document.getElementById("grants[0].type")?.click());
    const types = [...document.querySelectorAll<HTMLElement>("[role=option]")].map((v) => v.textContent);
    expect(types).not.toContain("档位");
  });

  it("没选档位组时不提交，在字段下提示；开发没添加会员级别时打开就说明", async () => {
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
    mount(<ProductFormDrawer />, client);
    await act(async () => button("新建商品").click());
    expect(document.body.textContent).toContain("产品里还没有会员级别");
    const input = (id: string) => document.getElementById(id) as HTMLInputElement;
    const fill = async (id: string, value: string) =>
      act(async () => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input(id), value);
        input(id).dispatchEvent(new Event("input", { bubbles: true }));
      });
    await fill("code", "pro_monthly");
    await fill("title", "Pro 月卡");
    await fill("period", "1");
    await act(async () => document.querySelector<HTMLFormElement>('[data-slot="form-drawer"] form')?.requestSubmit());
    expect(saveProductMock).not.toHaveBeenCalled();
    expect(document.body.textContent).toContain("请选择档位组");
    expect(document.body.textContent).toContain("请选择级别");
  });

  it("档位组、级别、额度只有一个可选时直接选上，有多个时留给管理员选", async () => {
    const definitions = (levels: { level: number; title: string }[]) => ({
      features: [],
      quotas: [{ name: "credits", title: "积分" }],
      tier_groups: [{ name: "plan", title: "会员", levels }],
      meters: [],
      eligibility_rules: [],
      platforms: [],
      os: [],
    });
    const text = (id: string) => document.getElementById(id)?.querySelector("[data-slot=select-value]")?.textContent;
    const client = new QueryClient();
    client.setQueryData(["billing", "definitions"], definitions([{ level: 1, title: "会员" }]));
    mount(<ProductFormDrawer />, client);
    await act(async () => button("新建商品").click());
    expect(text("grants[0].group")).toBe("会员");
    expect(text("grants[0].level")).toBe("会员");
    await choose("grants[0].type", "额度");
    expect(text("grants[0].key")).toBe("积分");
    act(() => root?.unmount());
    document.body.innerHTML = "";

    const multi = new QueryClient();
    multi.setQueryData(
      ["billing", "definitions"],
      definitions([
        { level: 1, title: "基础版" },
        { level: 2, title: "专业版" },
      ]),
    );
    mount(<ProductFormDrawer />, multi);
    await act(async () => button("新建商品").click());
    expect(text("grants[0].group")).toBe("会员");
    expect(text("grants[0].level")).toBe("请选择");
  });

  it("上架项按渠道能力带出要填的字段", async () => {
    const client = new QueryClient();
    client.setQueryData(["billing", "channels"], {
      items: [
        {
          name: "wechatpay",
          title: "微信支付",
          enabled: true,
          price_source: "merchant",
          product_kinds: ["consumable"],
          currencies: ["CNY"],
          requires_app: false,
          ref_keys: [],
          merchant_refund: true,
        },
        {
          name: "apple",
          title: "Apple 应用内购买",
          enabled: false,
          price_source: "channel",
          product_kinds: ["subscription"],
          currencies: [],
          requires_app: true,
          ref_keys: [{ key: "productId", title: "App Store 产品 ID" }],
          merchant_refund: false,
        },
      ],
    });
    mount(<ListingFormDrawer productId="01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e5f" productKind="consumable" />, client);
    await act(async () => button("添加上架项").click());
    expect(document.getElementById("prices[0].amount_cents")).not.toBeNull();
    expect(document.getElementById("channel_app")).toBeNull();
    expect(document.body.textContent).toContain("我方定价");
    act(() => root?.unmount());
    document.body.innerHTML = "";

    mount(<ListingFormDrawer productId="01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e5f" productKind="subscription" />, client);
    await act(async () => button("添加上架项").click());
    expect(document.getElementById("prices[0].amount_cents")).toBeNull();
    expect(document.getElementById("channel_app")).not.toBeNull();
    expect(document.getElementById("external_ref[0].value")).not.toBeNull();
    expect(document.body.textContent).toContain("App Store 产品 ID");
    expect(document.body.textContent).toContain("渠道定价");
  });

  it("只有一个可用渠道时打开就选上，没有操作直接关闭不问是否放弃", async () => {
    const client = new QueryClient();
    client.setQueryData(["billing", "channels"], {
      items: [
        {
          name: "wechatpay",
          title: "微信支付",
          enabled: true,
          price_source: "merchant",
          product_kinds: ["consumable"],
          currencies: ["CNY"],
          requires_app: false,
          ref_keys: [],
          merchant_refund: true,
        },
      ],
    });
    mount(<ListingFormDrawer productId="01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e5f" productKind="consumable" />, client);
    await act(async () => button("添加上架项").click());
    expect(document.getElementById("channel")?.textContent).toContain("微信支付");
    await act(async () => {
      document.activeElement?.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    });
    expect(document.body.textContent).not.toContain("放弃未保存的修改");
    await vi.waitFor(() => expect(document.querySelector("[data-slot=form-drawer]")).toBeNull());
  });

  it("乐观锁冲突后刷新到最新版本", async () => {
    const product: Product = {
      id: "01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e5f",
      code: "pro",
      kind: "non_renewing",
      title: "旧商品",
      grants: [{ type: "feature", key: "pro" }],
      status: "draft",
      version: 1,
      created_at: "2026-12-01T00:00:00Z",
      updated_at: "2026-12-01T00:00:00Z",
    };
    const latest = { ...product, title: "最新商品", version: 2 };
    const client = new QueryClient();
    const fetchQuery = vi.spyOn(client, "fetchQuery").mockResolvedValue(latest);
    saveProductMock.mockRejectedValue(new ApiError(409, "product_conflict", "版本冲突"));
    mount(<ProductFormDrawer product={product} trigger={<button>编辑商品</button>} />, client);
    await act(async () => button("编辑商品").click());

    await act(async () => document.querySelector<HTMLFormElement>('[data-slot="form-drawer"] form')?.requestSubmit());
    await vi.waitFor(() => expect(fetchQuery).toHaveBeenCalledOnce());
    expect((document.getElementById("title") as HTMLInputElement).value).toBe("最新商品");
    expect(document.body.textContent).toContain("表单已换成最新内容");
    expect(saveProductMock).toHaveBeenCalledWith(expect.objectContaining({ body: expect.objectContaining({ version: 1 }) }));
  });
});
