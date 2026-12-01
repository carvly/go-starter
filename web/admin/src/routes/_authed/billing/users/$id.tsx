import { createFileRoute } from "@tanstack/react-router";

import { listBillingUserAwardsMeta, listBillingUserBucketsMeta } from "@/api/meta.gen";
import { billingUserEntitlementsQuery } from "@/features/billing/queries";
import { UserEntitlementPage } from "@/features/billing/users/page";
import { page } from "@/lib/guard";

const userEntitlementSearch = listBillingUserBucketsMeta.search.omit({ page: true }).extend({
  bucket_page: listBillingUserBucketsMeta.search.shape.page,
  award_page: listBillingUserAwardsMeta.search.shape.page,
});

export const Route = createFileRoute("/_authed/billing/users/$id")({
  ...page({ permission: "billing_quota:read" }),
  validateSearch: userEntitlementSearch,
  loader: ({ context, params }) => context.queryClient.ensureQueryData(billingUserEntitlementsQuery(params.id)),
  component: function UserEntitlements() {
    const { id } = Route.useParams();
    const filters = Route.useSearch();
    const navigate = Route.useNavigate();
    return <UserEntitlementPage id={id} filters={filters} onChange={(f) => void navigate({ search: f, replace: true })} />;
  },
});
