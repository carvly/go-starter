import { createFileRoute } from "@tanstack/react-router";

import { PromotionDetailPage } from "@/features/billing/promotions/pages";
import { billingPromotionQuery } from "@/features/billing/queries";
import { page } from "@/lib/guard";

export const Route = createFileRoute("/_authed/billing/promotions/$id")({
  ...page({ permission: "billing_promotion:read" }),
  loader: ({ context, params }) => context.queryClient.ensureQueryData(billingPromotionQuery(params.id)),
  component: function PromotionDetail() {
    const { id } = Route.useParams();
    return <PromotionDetailPage id={id} />;
  },
});
