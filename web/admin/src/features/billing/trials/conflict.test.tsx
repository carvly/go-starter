import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";

import { ApiError } from "@/api/errors";

import { billingTrialsQuery, type Trial } from "../queries";
import { TrialFormDrawer } from "./form";

const { saveMock, listMock } = vi.hoisted(() => ({ saveMock: vi.fn(), listMock: vi.fn() }));
vi.mock("../queries", async (importOriginal) => {
  const original = await importOriginal<typeof import("../queries")>();
  return {
    ...original,
    useSaveTrial: () => ({ mutateAsync: saveMock }),
    billingTrialsQuery: () => ({ ...original.billingTrialsQuery(), queryFn: listMock }),
  };
});

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root | undefined;

afterEach(() => {
  if (root) act(() => root?.unmount());
  root = undefined;
  document.body.innerHTML = "";
  saveMock.mockReset();
  listMock.mockReset();
  vi.restoreAllMocks();
});

const old: Trial = {
  id: "01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e5f",
  tier_group: "plan",
  level: 2,
  product_title: "会员月卡",
  product_status: "active",
  product_id: "01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e60",
  duration: "P3D",
  conditions: {},
  status: "inactive",
  claimed_count: 0,
  version: 1,
  created_at: "2026-12-01T00:00:00Z",
  updated_at: "2026-12-01T00:00:00Z",
};
const latest: Trial = { ...old, status: "active", version: 2 };
const definitions = {
  features: [],
  quotas: [],
  tier_groups: [{ name: "plan", title: "会员", description: "", levels: [{ level: 2, title: "专业版" }] }],
  meters: [],
  eligibility_rules: [],
  platforms: [],
  os: [],
};

// 和列表页一样：编辑的是列表里的一行。
function Row() {
  const { data } = useQuery(billingTrialsQuery());
  const trial = data?.items.find((t) => t.id === old.id);
  return trial ? <TrialFormDrawer trial={trial} trigger={<button>编辑</button>} /> : null;
}

const submit = () => act(async () => document.querySelector<HTMLFormElement>("[data-slot=form-drawer] form")?.requestSubmit());

describe("免费试用的编辑冲突", () => {
  it("冲突后表单内容的来源换成最新版本，页面重新渲染后再保存带新的 version", async () => {
    const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity } } });
    client.setQueryData(["billing", "definitions"], definitions);
    client.setQueryData(billingTrialsQuery().queryKey, { items: [old] });
    vi.spyOn(client, "fetchQuery").mockResolvedValue(latest);
    listMock.mockResolvedValue({ items: [latest] });
    saveMock.mockRejectedValueOnce(new ApiError(409, "trial_conflict", "版本冲突")).mockResolvedValue(latest);

    root = createRoot(document.body.appendChild(document.createElement("div")));
    act(() =>
      root?.render(
        <QueryClientProvider client={client}>
          <Row />
        </QueryClientProvider>,
      ),
    );
    const trigger = [...document.querySelectorAll<HTMLButtonElement>("button")].find((v) => v.textContent === "编辑")!;
    await act(async () => trigger.click());
    await submit();
    await vi.waitFor(() => expect(document.body.textContent).toContain("表单已换成最新内容"));
    // 表单内容的来源（列表里的这一行）也换成了最新版本：否则页面一重新渲染，没改过的表单就被换回旧版本。
    // 换不换回还取决于字段此刻是否算"碰过"，时有时无，所以直接检查来源。
    expect(client.getQueryData(billingTrialsQuery().queryKey)?.items[0]?.version).toBe(2);

    // 页面上别的数据刷新，表单所在的组件重新渲染。
    await act(async () =>
      client.setQueryData(["billing", "definitions"], { ...definitions, features: [{ name: "export", title: "导出" }] }),
    );
    await submit();
    expect(saveMock).toHaveBeenLastCalledWith(expect.objectContaining({ body: expect.objectContaining({ version: 2 }) }));
  });
});
