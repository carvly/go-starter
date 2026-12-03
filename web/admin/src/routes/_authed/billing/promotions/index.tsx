import { createFileRoute } from "@tanstack/react-router";
import { Percent as NavIcon } from "lucide-react";

import { listBillingPromotionsMeta } from "@/api/meta.gen";
import { PromotionListPage } from "@/features/billing/promotions/pages";
import { page } from "@/lib/guard";

export const Route = createFileRoute("/_authed/billing/promotions/")({
  ...page({ permission: "billing_promotion:read", nav: { title: "优惠", icon: NavIcon, group: "业务", section: "商品与价格", order: 2 } }),
  validateSearch: listBillingPromotionsMeta.search,
  component: function Promotions() {
    const filters = Route.useSearch();
    const navigate = Route.useNavigate();
    return <PromotionListPage filters={filters} onChange={(f) => void navigate({ search: f, replace: true })} />;
  },
});
