import { createFileRoute } from "@tanstack/react-router";

import { ProductDetailPage } from "@/features/billing/products/detail";
import { billingProductQuery } from "@/features/billing/queries";
import { page } from "@/lib/guard";

export const Route = createFileRoute("/_authed/billing/products/$id")({
  ...page({ permission: "billing_catalog:read" }),
  loader: ({ context, params }) => context.queryClient.ensureQueryData(billingProductQuery(params.id)),
  component: function ProductDetail() {
    const { id } = Route.useParams();
    return <ProductDetailPage id={id} />;
  },
});
