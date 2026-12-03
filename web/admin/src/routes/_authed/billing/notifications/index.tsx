import { createFileRoute } from "@tanstack/react-router";
import { Inbox as NavIcon } from "lucide-react";

import { listBillingNotificationsMeta } from "@/api/meta.gen";
import { NotificationListPage } from "@/features/billing/notifications/pages";
import { page } from "@/lib/guard";

export const Route = createFileRoute("/_authed/billing/notifications/")({
  ...page({
    permission: "billing_notification:read",
    nav: { title: "渠道通知", icon: NavIcon, group: "业务", section: "订单与售后", order: 6 },
  }),
  validateSearch: listBillingNotificationsMeta.search,
  component: function Notifications() {
    const filters = Route.useSearch();
    const navigate = Route.useNavigate();
    return <NotificationListPage filters={filters} onChange={(f) => void navigate({ search: f, replace: true })} />;
  },
});
