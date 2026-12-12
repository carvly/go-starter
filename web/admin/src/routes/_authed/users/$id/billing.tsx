import { createFileRoute } from "@tanstack/react-router";
import { z } from "zod";

import { listBillingUserAwardsMeta, listBillingUserMembershipChangesMeta, listBillingUserSegmentsMeta } from "@/api/meta.gen";
import { billingUserMembershipQuery } from "@/features/billing/queries";
import { UserMembershipPage } from "@/features/billing/users/page";
import { page } from "@/lib/guard";

const userMembershipSearch = z.object({
  award_page: listBillingUserAwardsMeta.search.shape.page,
  segment_page: listBillingUserSegmentsMeta.search.shape.page,
  change_page: listBillingUserMembershipChangesMeta.search.shape.page,
});

export const Route = createFileRoute("/_authed/users/$id/billing")({
  ...page({ permission: "billing_membership:read", tab: { title: "会员", order: 20 } }),
  validateSearch: userMembershipSearch,
  loader: ({ context, params }) => context.queryClient.ensureQueryData(billingUserMembershipQuery(params.id)),
  component: function UserMembership() {
    const { id } = Route.useParams();
    const filters = Route.useSearch();
    const navigate = Route.useNavigate();
    return <UserMembershipPage id={id} filters={filters} onChange={(f) => void navigate({ search: f, replace: true })} />;
  },
});
