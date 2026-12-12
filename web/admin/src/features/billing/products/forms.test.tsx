import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";

import { ApiError } from "@/api/errors";

import { ListingFormDrawer } from "./listing-form";
import { ProductFormDrawer } from "./form";
import type { Product } from "../queries";

const { saveProductMock, navigateMock } = vi.hoisted(() => ({ saveProductMock: vi.fn(), navigateMock: vi.fn() }));
vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal()),
  useNavigate: () => navigateMock,
}));
vi.mock("../queries", async (importOriginal) => ({
  ...(await importOriginal()),
  useSaveProduct: () => ({ mutate: saveProductMock, mutateAsync: saveProductMock }),
}));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root | undefined;

// 表单要等业务能力和渠道取到才显示字段；测试没准备的，给空清单。
const definitions = (levels: { level: number; title: string }[]) => ({ levels, eligibility_rules: [], platforms: [], os: [] });
const emptyDefinitions = definitions([]);

function mount(node: ReactElement, client = new QueryClient()) {
  if (!client.getQueryData(["billing", "definitions"])) client.setQueryData(["billing", "definitions"], emptyDefinitions);
  if (!client.getQueryData(["billing", "channels"])) client.setQueryData(["billing", "channels"], { items: [], currency: "CNY" });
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
  navigateMock.mockReset();
  vi.restoreAllMocks();
});

async function fill(id: string, value: string) {
  const input = document.getElementById(id) as HTMLInputElement;
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, value);
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

const submit = () => act(async () => document.querySelector<HTMLFormElement>('[data-slot="form-drawer"] form')?.requestSubmit());
const selected = (id: string) => document.getElementById(id)?.querySelector("[data-slot=select-value]")?.textContent;

describe("billing 商品与上架项表单", () => {
  it("会员卡填级别和时长，订阅只选级别", async () => {
    const client = new QueryClient();
    client.setQueryData(["billing", "definitions"], definitions([{ level: 1, title: "专业版" }]));
    mount(<ProductFormDrawer />, client);
    await act(async () => button("新建商品").click());
    expect(selected("level")).toBe("专业版");
    expect(document.getElementById("duration")).not.toBeNull();

    await choose("kind", "订阅");
    expect(document.getElementById("duration")).toBeNull();
    expect(selected("level")).toBe("专业版");
  });

  it("有多个级别时留给管理员选；会员卡没填时长不提交，在字段下提示", async () => {
    const client = new QueryClient();
    client.setQueryData(
      ["billing", "definitions"],
      definitions([
        { level: 1, title: "基础版" },
        { level: 2, title: "专业版" },
      ]),
    );
    mount(<ProductFormDrawer />, client);
    await act(async () => button("新建商品").click());
    expect(selected("level")).toBe("请选择");
    await fill("code", "pro_monthly");
    await fill("title", "Pro 会员卡");
    await choose("level", "专业版");
    await submit();
    expect(saveProductMock).not.toHaveBeenCalled();
    expect(document.body.textContent).toContain("请填写每件时长");

    saveProductMock.mockResolvedValue({ id: "01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e5f" });
    await fill("duration", "1");
    await submit();
    expect(saveProductMock).toHaveBeenCalledWith(
      expect.objectContaining({ body: expect.objectContaining({ kind: "membership_card", level: 2, duration: "P1M" }) }),
    );
    // 新建后进入商品详情，接着添加上架项。
    expect(navigateMock).toHaveBeenCalledWith({ to: "/billing/products/$id", params: { id: "01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e5f" } });
  });

  it("开发还没登记会员级别时，打开就说明", async () => {
    mount(<ProductFormDrawer />);
    await act(async () => button("新建商品").click());
    expect(document.body.textContent).toContain("暂无可选的会员级别");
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
          product_kinds: ["membership_card"],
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
          requires_app: true,
          ref_keys: [{ key: "productId", title: "App Store 产品 ID" }],
          merchant_refund: false,
        },
      ],
      currency: "CNY",
    });
    mount(<ListingFormDrawer productId="01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e5f" productKind="membership_card" />, client);
    await act(async () => button("添加上架项").click());
    expect(document.getElementById("amount_cents")).not.toBeNull();
    expect(document.body.textContent).not.toContain("订阅组内的级别顺序");
    expect(document.getElementById("channel_app")).toBeNull();
    expect(document.body.textContent).toContain("我方定价");
    act(() => root?.unmount());
    document.body.innerHTML = "";

    mount(<ListingFormDrawer productId="01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e5f" productKind="subscription" />, client);
    await act(async () => button("添加上架项").click());
    expect(document.getElementById("amount_cents")).toBeNull();
    expect(document.getElementById("channel_app")).not.toBeNull();
    expect(document.body.textContent).toContain("订阅组内的级别顺序");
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
          product_kinds: ["membership_card"],
          requires_app: false,
          ref_keys: [],
          merchant_refund: true,
        },
      ],
      currency: "CNY",
    });
    mount(<ListingFormDrawer productId="01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e5f" productKind="membership_card" />, client);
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
      kind: "membership_card",
      title: "旧商品",
      level: 1,
      duration: "P1M",
      status: "draft",
      version: 1,
      created_at: "2026-12-01T00:00:00Z",
      updated_at: "2026-12-01T00:00:00Z",
    };
    const latest = { ...product, title: "最新商品", version: 2 };
    const client = new QueryClient();
    client.setQueryData(["billing", "definitions"], definitions([{ level: 1, title: "专业版" }]));
    const fetchQuery = vi.spyOn(client, "fetchQuery").mockResolvedValue(latest);
    saveProductMock.mockRejectedValue(new ApiError(409, "product_conflict", "版本冲突"));
    mount(<ProductFormDrawer product={product} trigger={<button>编辑商品</button>} />, client);
    await act(async () => button("编辑商品").click());

    await submit();
    await vi.waitFor(() => expect(fetchQuery).toHaveBeenCalledOnce());
    expect((document.getElementById("title") as HTMLInputElement).value).toBe("最新商品");
    expect(document.body.textContent).toContain("表单已换成最新内容");
    expect(saveProductMock).toHaveBeenCalledWith(expect.objectContaining({ body: expect.objectContaining({ version: 1 }) }));
  });
});
