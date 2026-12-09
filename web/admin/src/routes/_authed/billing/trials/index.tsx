import { createFileRoute } from "@tanstack/react-router";
import { Gift as NavIcon } from "lucide-react";

import { TrialListPage } from "@/features/billing/trials/pages";
import { page } from "@/lib/guard";

export const Route = createFileRoute("/_authed/billing/trials/")({
  ...page({
    permission: "billing_catalog:read",
    nav: { title: "免费试用", icon: NavIcon, group: "业务", section: "商品与价格", order: 3 },
  }),
  component: TrialListPage,
});
