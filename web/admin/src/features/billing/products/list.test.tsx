import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";

import type { ProductSummary, Trial } from "../queries";
import { ProductListPage } from "./list";

const product = (id: string, listing_count: number, title: string): ProductSummary => ({
  id,
  code: id,
  kind: "non_renewing",
  title,
  period: "P1M",
  grants: [{ type: "tier", group: "plan", level: 1 }],
  status: "active",
  version: 1,
  created_at: "2026-12-01T00:00:00Z",
  updated_at: "2026-12-01T00:00:00Z",
  listing_count,
  on_sale_count: 0,
});

const trial = (product_id: string): Trial => ({
  id: `trial-${product_id}`,
  tier_group: "plan",
  level: 1,
  product_id,
  product_title: product_id,
  product_status: "active",
  duration: "P3D",
  conditions: {},
  status: "active",
  claimed_count: 0,
  version: 1,
  created_at: "2026-12-01T00:00:00Z",
  updated_at: "2026-12-01T00:00:00Z",
});

const products = [product("monthly", 1, "月卡"), product("trial", 0, "体验卡")];

vi.mock("@tanstack/react-query", async (importOriginal) => ({
  ...(await importOriginal()),
  useQuery: (query: { queryKey: readonly unknown[] }) => {
    if (query.queryKey[1] === "trials") return { data: { items: [trial("monthly"), trial("trial")] }, isLoading: false };
    if (query.queryKey[1] === "products") return { data: { items: products, total: products.length }, isLoading: false };
    return { data: undefined };
  },
}));
vi.mock("@/components/guarded-link", () => ({
  GuardedLink: ({ children }: { children: ReactNode }) => <a>{children}</a>,
}));
vi.mock("@/lib/session", () => ({ useCan: () => false }));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root | undefined;

afterEach(() => {
  if (root) act(() => root?.unmount());
  root = undefined;
  document.body.innerHTML = "";
});

describe("ProductListPage", () => {
  // 有上架项但渠道没开通、被启用的试用引用的商品，不能标成"只用于试用"盖住买不到的原因。
  it("只有没有上架项的试用内容才标为只用于试用", async () => {
    root = createRoot(document.body.appendChild(document.createElement("div")));
    await act(async () => root?.render(<ProductListPage filters={{}} onChange={() => {}} />));
    const cell = (title: string) => [...document.querySelectorAll("tr")].find((tr) => tr.textContent?.includes(title))?.textContent ?? "";
    expect(cell("月卡")).toContain("用户买不到：查看原因");
    expect(cell("月卡")).not.toContain("只用于试用");
    expect(cell("体验卡")).toContain("只用于试用");
  });
});
