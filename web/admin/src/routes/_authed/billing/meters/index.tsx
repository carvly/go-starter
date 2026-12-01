import { createFileRoute } from "@tanstack/react-router";
import { Gauge as NavIcon } from "lucide-react";

import { MeterListPage } from "@/features/billing/meters/pages";
import { page } from "@/lib/guard";

export const Route = createFileRoute("/_authed/billing/meters/")({
  ...page({ permission: "billing_meter:read", nav: { title: "计量项", icon: NavIcon, group: "业务", section: "计费管理", order: 6 } }),
  component: MeterListPage,
});
