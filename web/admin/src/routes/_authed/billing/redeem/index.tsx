import { createFileRoute } from "@tanstack/react-router";
import { Ticket as NavIcon } from "lucide-react";

import { listBillingRedeemBatchesMeta } from "@/api/meta.gen";
import { RedeemBatchListPage } from "@/features/billing/redeem/pages";
import { page } from "@/lib/guard";

export const Route = createFileRoute("/_authed/billing/redeem/")({
  ...page({ permission: "billing_redeem:read", nav: { title: "兑换码", icon: NavIcon, group: "业务", section: "商品与价格", order: 4 } }),
  validateSearch: listBillingRedeemBatchesMeta.search,
  component: function RedeemBatches() {
    const filters = Route.useSearch();
    const navigate = Route.useNavigate();
    return <RedeemBatchListPage filters={filters} onChange={(f) => void navigate({ search: f, replace: true })} />;
  },
});
