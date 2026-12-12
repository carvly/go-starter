import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";

import type { ProductSummary } from "../queries";
import { ProductListPage } from "./list";

const product = (id: string, kind: ProductSummary["kind"], listing_count: number, title: string): ProductSummary => ({
  id,
  code: id,
  kind,
  title,
  level: 2,
  duration: kind === "membership_card" ? "P1M" : undefined,
  status: "active",
  version: 1,
  created_at: "2026-12-01T00:00:00Z",
  updated_at: "2026-12-01T00:00:00Z",
  listing_count,
  on_sale_count: 0,
});

const products = [product("monthly", "membership_card", 1, "专业版会员卡"), product("sub", "subscription", 0, "连续包月")];

vi.mock("@tanstack/react-query", async (importOriginal) => ({
  ...(await importOriginal()),
  useQuery: (query: { queryKey: readonly unknown[] }) => {
    if (query.queryKey[1] === "products") return { data: { items: products, total: products.length }, isLoading: false };
    if (query.queryKey[1] === "definitions") {
      return {
        data: {
          levels: [
            { level: 1, title: "基础版" },
            { level: 2, title: "专业版" },
          ],
          eligibility_rules: [],
          platforms: [],
          os: [],
        },
      };
    }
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
  it("显示级别和时长，标出已发布却买不到的商品", async () => {
    root = createRoot(document.body.appendChild(document.createElement("div")));
    await act(async () => root?.render(<ProductListPage filters={{}} onChange={() => {}} />));
    const row = (title: string) => [...document.querySelectorAll("tr")].find((tr) => tr.textContent?.includes(title))?.textContent ?? "";
    expect(row("专业版会员卡")).toContain("专业版 · 1 个月");
    expect(row("专业版会员卡")).toContain("用户买不到：查看原因");
    expect(row("连续包月")).toContain("专业版 · 自动续费");
    expect(row("连续包月")).toContain("用户买不到：还没有上架项");
  });
});
