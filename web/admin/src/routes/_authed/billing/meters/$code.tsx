import { createFileRoute } from "@tanstack/react-router";

import { MeterDetailPage } from "@/features/billing/meters/pages";
import { billingMeterQuery } from "@/features/billing/queries";
import { page } from "@/lib/guard";

export const Route = createFileRoute("/_authed/billing/meters/$code")({
  ...page({ permission: "billing_meter:read" }),
  loader: ({ context, params }) => context.queryClient.ensureQueryData(billingMeterQuery(params.code)),
  component: function MeterDetail() {
    const { code } = Route.useParams();
    return <MeterDetailPage code={code} />;
  },
});
