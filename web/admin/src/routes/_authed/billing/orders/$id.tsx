import { createFileRoute } from "@tanstack/react-router";

import { OrderDetailPage } from "@/features/billing/orders/pages";
import { billingOrderQuery } from "@/features/billing/queries";
import { page } from "@/lib/guard";

export const Route = createFileRoute("/_authed/billing/orders/$id")({
  ...page({ permission: "billing_order:read" }),
  loader: ({ context, params }) => context.queryClient.ensureQueryData(billingOrderQuery(params.id)),
  component: function OrderDetail() {
    const { id } = Route.useParams();
    return <OrderDetailPage id={id} />;
  },
});
