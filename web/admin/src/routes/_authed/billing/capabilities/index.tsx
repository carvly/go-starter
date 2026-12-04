import { createFileRoute } from "@tanstack/react-router";
import { Blocks as NavIcon } from "lucide-react";

import { CapabilitiesPage } from "@/features/billing/capabilities/page";
import { page } from "@/lib/guard";

export const Route = createFileRoute("/_authed/billing/capabilities/")({
  ...page({
    permission: "billing_catalog:read",
    nav: { title: "业务能力", icon: NavIcon, group: "系统", order: 4 },
  }),
  component: CapabilitiesPage,
});
