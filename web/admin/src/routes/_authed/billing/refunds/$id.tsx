import { createFileRoute } from "@tanstack/react-router";

import { billingRefundQuery } from "@/features/billing/queries";
import { RefundDetailPage } from "@/features/billing/refunds/pages";
import { page } from "@/lib/guard";

export const Route = createFileRoute("/_authed/billing/refunds/$id")({
  ...page({ permission: "billing_refund:read" }),
  loader: ({ context, params }) => context.queryClient.ensureQueryData(billingRefundQuery(params.id)),
  component: function RefundDetail() {
    const { id } = Route.useParams();
    return <RefundDetailPage id={id} />;
  },
});
