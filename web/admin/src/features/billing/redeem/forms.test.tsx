import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";

import { ApiError } from "@/api/errors";

import { CreateRedeemBatchDrawer } from "./forms";

const { createMock } = vi.hoisted(() => ({ createMock: vi.fn() }));
vi.mock("../queries", async (importOriginal) => ({
  ...(await importOriginal()),
  useCreateRedeemBatch: () => ({ mutate: createMock, mutateAsync: createMock }),
  billingChannelsQuery: () => ({ queryKey: ["channels"], queryFn: async () => ({ items: [] }) }),
  billingProductOptionsQuery: () => ({ queryKey: ["product-options"], queryFn: async () => ({ items: [] }) }),
}));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root | undefined;

afterEach(() => {
  if (root) act(() => root?.unmount());
  root = undefined;
  document.body.innerHTML = "";
  createMock.mockReset();
  vi.restoreAllMocks();
});

function button(name: string) {
  return [...document.querySelectorAll<HTMLButtonElement>("button")].find((v) => v.textContent === name)!;
}

async function fill(name: string, value: string) {
  const input = document.getElementById(name) as HTMLInputElement;
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, value);
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

async function open() {
  await act(async () => button("新建批次").click());
  // 渠道（币种选项）取到之前表单显示"加载中"，字段出来再填。
  await vi.waitFor(() => expect(document.getElementById("name")).not.toBeNull());
  await fill("name", "活动批次");
}

async function submit() {
  await act(async () => document.querySelector<HTMLFormElement>('[data-slot="form-drawer"] form')?.requestSubmit());
}

function mount() {
  root = createRoot(document.body.appendChild(document.createElement("div")));
  // 从商品详情页发起：商品已经带上，不用再选。
  act(() =>
    root?.render(
      <QueryClientProvider client={new QueryClient()}>
        <CreateRedeemBatchDrawer productId="01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e5f" />
      </QueryClientProvider>,
    ),
  );
}

describe("CreateRedeemBatchDrawer", () => {
  it("请求完成前禁止重复提交", async () => {
    let resolve!: (value: { codes_unavailable: boolean }) => void;
    createMock.mockReturnValue(new Promise((r) => (resolve = r)));
    mount();
    await open();

    await submit();
    await submit();
    expect(createMock).toHaveBeenCalledTimes(1);
    expect(button("提交中…").disabled).toBe(true);

    await act(async () => resolve({ codes_unavailable: true }));
    expect(button("关闭")).toBeDefined();
  });

  it("每次打开都换幂等键，同一次打开里重试保留它", async () => {
    vi.spyOn(crypto, "randomUUID")
      .mockReturnValueOnce("01936f3c-2b3c-7d4e-8f5a-6b7c8d9e0f1a")
      .mockReturnValueOnce("01936f3c-2b3c-7d4e-8f5a-6b7c8d9e0f1b");
    createMock.mockRejectedValueOnce(new ApiError(500, "http_error", "失败")).mockResolvedValue({ codes_unavailable: true });
    mount();

    await open();
    await submit();
    await submit();
    const first = createMock.mock.calls[0][0].key;
    expect(createMock).toHaveBeenCalledTimes(2);
    expect(createMock.mock.calls[1][0].key).toBe(first);
    await act(async () => button("关闭").click());

    await open();
    await submit();
    const second = createMock.mock.calls[2][0].key;
    expect(first).toBe("01936f3c-2b3c-7d4e-8f5a-6b7c8d9e0f1a");
    expect(second).toBe("01936f3c-2b3c-7d4e-8f5a-6b7c8d9e0f1b");
    expect(second).not.toBe(first);
  });
});
