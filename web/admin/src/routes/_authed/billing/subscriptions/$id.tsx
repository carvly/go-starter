import { createFileRoute } from "@tanstack/react-router";

import { SubscriptionDetailPage } from "@/features/billing/subscriptions/pages";
import { billingSubscriptionQuery } from "@/features/billing/queries";
import { page } from "@/lib/guard";

export const Route = createFileRoute("/_authed/billing/subscriptions/$id")({
  ...page({ permission: "billing_subscription:read" }),
  loader: ({ context, params }) => context.queryClient.ensureQueryData(billingSubscriptionQuery(params.id)),
  component: function SubscriptionDetail() {
    const { id } = Route.useParams();
    return <SubscriptionDetailPage id={id} />;
  },
});
