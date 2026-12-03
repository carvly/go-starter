import { createFileRoute } from "@tanstack/react-router";
import { WalletCards as NavIcon } from "lucide-react";

import { UserLookupPage } from "@/features/billing/users/page";
import { page } from "@/lib/guard";

export const Route = createFileRoute("/_authed/billing/users/")({
  ...page({
    permission: "billing_quota:read",
    nav: { title: "用户权益与授予", icon: NavIcon, group: "业务", section: "订单与售后", order: 5 },
  }),
  component: UserLookupPage,
});
