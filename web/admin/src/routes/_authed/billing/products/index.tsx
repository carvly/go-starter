import { createFileRoute } from "@tanstack/react-router";
import { Package as NavIcon } from "lucide-react";

import { listBillingProductsMeta } from "@/api/meta.gen";
import { ProductListPage } from "@/features/billing/products/list";
import { page } from "@/lib/guard";

export const Route = createFileRoute("/_authed/billing/products/")({
  ...page({ permission: "billing_catalog:read", nav: { title: "商品", icon: NavIcon, group: "业务", section: "商品与价格", order: 1 } }),
  validateSearch: listBillingProductsMeta.search,
  component: function Products() {
    const filters = Route.useSearch();
    const navigate = Route.useNavigate();
    return <ProductListPage filters={filters} onChange={(f) => void navigate({ search: f, replace: true })} />;
  },
});
