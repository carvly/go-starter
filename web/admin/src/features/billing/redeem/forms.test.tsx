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
  billingChannelsQuery: () => ({ queryKey: ["channels"], queryFn: async () => ({ items: [], currency: "CNY" }) }),
  billingDefinitionsQuery: () => ({
    queryKey: ["definitions"],
    queryFn: async () => ({ levels: [{ level: 1, title: "专业版" }], eligibility_rules: [], platforms: [], os: [] }),
  }),
}));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root | undefined;

afterEach(() => {
  if (root) act(() => root?.unmount());
  root = undefined;
  document.body.innerHTML = "";
  createMock.mockReset();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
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
  // 渠道（币种）和会员级别取到之前表单显示"加载中"，字段出来再填。
  await vi.waitFor(() => expect(document.getElementById("name")).not.toBeNull());
  await fill("name", "活动批次");
}

async function submit() {
  await act(async () => document.querySelector<HTMLFormElement>('[data-slot="form-drawer"] form')?.requestSubmit());
}

function mount() {
  root = createRoot(document.body.appendChild(document.createElement("div")));
  act(() =>
    root?.render(
      <QueryClientProvider client={new QueryClient()}>
        <CreateRedeemBatchDrawer />
      </QueryClientProvider>,
    ),
  );
}

describe("CreateRedeemBatchDrawer", () => {
  it("只有一个会员级别时直接选上，提交级别和时长", async () => {
    createMock.mockResolvedValue({ codes_unavailable: true });
    mount();
    await open();
    expect(document.getElementById("level")?.querySelector("[data-slot=select-value]")?.textContent).toBe("专业版");
    await submit();
    expect(createMock).toHaveBeenCalledWith(
      expect.objectContaining({ body: expect.objectContaining({ name: "活动批次", level: 1, duration: "P1M", code_count: 10 }) }),
    );
  });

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
    expect(second).not.toBe(first);
  });

  it("后台是明文 HTTP（没有 crypto.randomUUID）时也能打开并提交", async () => {
    vi.stubGlobal("crypto", { getRandomValues: crypto.getRandomValues.bind(crypto) });
    createMock.mockResolvedValue({ codes_unavailable: true });
    mount();

    await open();
    await submit();
    expect(createMock.mock.calls[0][0].key).toMatch(/^[0-9a-f-]{36}$/);
  });
});
