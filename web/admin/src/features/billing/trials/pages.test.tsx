import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";

import type { Trial } from "../queries";
import { TrialListPage } from "./pages";

const trials: Trial[] = Array.from({ length: 101 }, (_, i) => ({
  id: `01936f3e-8a2b-7c4d-9e5f-${String(i).padStart(12, "0")}`,
  tier_group: "plan",
  level: 2,
  product_id: "01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e60",
  product_title: "体验月卡",
  product_status: "archived",
  duration: "P3D",
  conditions: {},
  status: i === 0 ? "active" : "inactive",
  claimed_count: i,
  version: 1,
  created_at: "2026-12-01T00:00:00Z",
  updated_at: "2026-12-01T00:00:00Z",
}));

const { queryKeys } = vi.hoisted(() => ({ queryKeys: [] as unknown[][] }));
vi.mock("@tanstack/react-query", async (importOriginal) => ({
  ...(await importOriginal()),
  useQuery: (query: { queryKey: readonly unknown[]; enabled?: boolean }) => {
    if (query.enabled !== false) queryKeys.push([...query.queryKey]);
    if (query.queryKey[1] === "trials") return { data: { items: trials }, isLoading: false };
    if (query.queryKey[1] === "definitions") {
      return { data: { features: [], quotas: [], tier_groups: [], meters: [], eligibility_rules: [], platforms: [], os: [] } };
    }
    return { data: undefined };
  },
}));
vi.mock("@/lib/session", () => ({ useCan: () => false }));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root | undefined;

afterEach(() => {
  if (root) act(() => root?.unmount());
  root = undefined;
  document.body.innerHTML = "";
  queryKeys.length = 0;
});

describe("TrialListPage", () => {
  // 试用不能删除，历史试用会超过商品选项接口一次最多 100 个 ID 的限制：列表只用自己返回的内容商品名称和状态，不再另查。
  it("历史试用很多时只用列表自己返回的内容商品，不按 ID 另查商品", async () => {
    root = createRoot(document.body.appendChild(document.createElement("div")));
    await act(async () => root?.render(<TrialListPage />));
    expect(document.body.textContent).toContain("体验月卡（已停售）");
    expect(queryKeys.filter((key) => key[1] === "product-options")).toEqual([]);
  });
});
