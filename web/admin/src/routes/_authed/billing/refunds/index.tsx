import { createFileRoute } from "@tanstack/react-router";
import { RotateCcw as NavIcon } from "lucide-react";

import { listBillingRefundsMeta } from "@/api/meta.gen";
import { RefundListPage } from "@/features/billing/refunds/pages";
import { page } from "@/lib/guard";

export const Route = createFileRoute("/_authed/billing/refunds/")({
  ...page({ permission: "billing_refund:read", nav: { title: "退款", icon: NavIcon, group: "业务", section: "订单与售后", order: 3 } }),
  validateSearch: listBillingRefundsMeta.search,
  component: function Refunds() {
    const filters = Route.useSearch();
    const navigate = Route.useNavigate();
    return <RefundListPage filters={filters} onChange={(f) => void navigate({ search: f, replace: true })} />;
  },
});
