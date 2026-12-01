import { createFileRoute } from "@tanstack/react-router";
import { CircleAlert as NavIcon } from "lucide-react";

import { listBillingIssuesMeta } from "@/api/meta.gen";
import { IssueListPage } from "@/features/billing/issues/page";
import { page } from "@/lib/guard";

export const Route = createFileRoute("/_authed/billing/issues/")({
  ...page({ permission: "billing_issue:read", nav: { title: "待处理", icon: NavIcon, group: "业务", section: "计费管理", order: 3 } }),
  validateSearch: listBillingIssuesMeta.search,
  component: function Issues() {
    const filters = Route.useSearch();
    const navigate = Route.useNavigate();
    return <IssueListPage filters={filters} onChange={(f) => void navigate({ search: f, replace: true })} />;
  },
});
