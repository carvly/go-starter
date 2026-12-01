import { createFileRoute } from "@tanstack/react-router";
import { WalletCards as NavIcon } from "lucide-react";

import { UserLookupPage } from "@/features/billing/users/page";
import { page } from "@/lib/guard";

export const Route = createFileRoute("/_authed/billing/users/")({
  ...page({ permission: "billing_quota:read", nav: { title: "用户权益", icon: NavIcon, group: "业务", section: "计费管理", order: 4 } }),
  component: UserLookupPage,
});
