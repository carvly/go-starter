import { createFileRoute } from "@tanstack/react-router";
import { ShoppingCart as NavIcon } from "lucide-react";

import { listBillingOrdersMeta } from "@/api/meta.gen";
import { OrderListPage } from "@/features/billing/orders/pages";
import { page } from "@/lib/guard";

export const Route = createFileRoute("/_authed/billing/orders/")({
  ...page({ permission: "billing_order:read", nav: { title: "订单", icon: NavIcon, group: "业务", section: "订单与售后", order: 1 } }),
  validateSearch: listBillingOrdersMeta.search,
  component: function Orders() {
    const filters = Route.useSearch();
    const navigate = Route.useNavigate();
    return <OrderListPage filters={filters} onChange={(f) => void navigate({ search: f, replace: true })} />;
  },
});
