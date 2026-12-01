import { createFileRoute } from "@tanstack/react-router";

import { RedeemBatchDetailPage } from "@/features/billing/redeem/pages";
import { billingRedeemBatchQuery } from "@/features/billing/queries";
import { page } from "@/lib/guard";

export const Route = createFileRoute("/_authed/billing/redeem/$id")({
  ...page({ permission: "billing_redeem:read" }),
  loader: ({ context, params }) => context.queryClient.ensureQueryData(billingRedeemBatchQuery(params.id)),
  component: function RedeemBatchDetail() {
    const { id } = Route.useParams();
    return <RedeemBatchDetailPage id={id} />;
  },
});
