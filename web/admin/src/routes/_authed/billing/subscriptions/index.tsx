import { createFileRoute } from "@tanstack/react-router";
import { RefreshCw as NavIcon } from "lucide-react";

import { listBillingSubscriptionsMeta } from "@/api/meta.gen";
import { SubscriptionListPage } from "@/features/billing/subscriptions/pages";
import { page } from "@/lib/guard";

export const Route = createFileRoute("/_authed/billing/subscriptions/")({
  ...page({
    permission: "billing_subscription:read",
    nav: { title: "订阅", icon: NavIcon, group: "业务", section: "订单与售后", order: 2 },
  }),
  validateSearch: listBillingSubscriptionsMeta.search,
  component: function Subscriptions() {
    const filters = Route.useSearch();
    const navigate = Route.useNavigate();
    return <SubscriptionListPage filters={filters} onChange={(f) => void navigate({ search: f, replace: true })} />;
  },
});
