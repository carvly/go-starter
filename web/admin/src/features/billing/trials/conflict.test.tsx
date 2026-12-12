import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";

import { ApiError } from "@/api/errors";

import { billingTrialQuery, type Trial } from "../queries";
import { TrialFormDrawer } from "./form";

const { saveMock } = vi.hoisted(() => ({ saveMock: vi.fn() }));
vi.mock("../queries", async (importOriginal) => ({
  ...(await importOriginal()),
  useSaveTrial: () => ({ mutateAsync: saveMock }),
}));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root | undefined;

afterEach(() => {
  if (root) act(() => root?.unmount());
  root = undefined;
  document.body.innerHTML = "";
  saveMock.mockReset();
  vi.restoreAllMocks();
});

const old: Trial = { enabled: false, level: 2, duration: "P3D", conditions: {}, version: 1, claimed_count: 0 };
const latest: Trial = { ...old, enabled: true, version: 2 };
const definitions = { levels: [{ level: 2, title: "专业版" }], eligibility_rules: [], platforms: [], os: [] };

// 和设置页一样：表单的内容来自设置查询。
function Page() {
  const { data } = useQuery(billingTrialQuery());
  return data ? <TrialFormDrawer trial={data} /> : null;
}

const submit = () => act(async () => document.querySelector<HTMLFormElement>("[data-slot=form-drawer] form")?.requestSubmit());

describe("免费试用的编辑冲突", () => {
  it("冲突后表单内容的来源换成最新版本，页面重新渲染后再保存带新的 version", async () => {
    const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity } } });
    client.setQueryData(["billing", "definitions"], definitions);
    client.setQueryData(billingTrialQuery().queryKey, old);
    vi.spyOn(client, "fetchQuery").mockImplementation(async () => {
      client.setQueryData(billingTrialQuery().queryKey, latest);
      return latest;
    });
    saveMock.mockRejectedValueOnce(new ApiError(409, "trial_conflict", "版本冲突")).mockResolvedValue(latest);

    root = createRoot(document.body.appendChild(document.createElement("div")));
    act(() =>
      root?.render(
        <QueryClientProvider client={client}>
          <Page />
        </QueryClientProvider>,
      ),
    );
    const trigger = [...document.querySelectorAll<HTMLButtonElement>("button")].find((v) => v.textContent === "编辑设置")!;
    await act(async () => trigger.click());
    await submit();
    await vi.waitFor(() => expect(document.body.textContent).toContain("表单已换成最新内容"));

    // 页面上别的数据刷新，表单所在的组件重新渲染。
    await act(async () => client.setQueryData(["billing", "definitions"], { ...definitions, platforms: [] }));
    await submit();
    expect(saveMock).toHaveBeenLastCalledWith(expect.objectContaining({ version: 2, enabled: true }));
  });
});
