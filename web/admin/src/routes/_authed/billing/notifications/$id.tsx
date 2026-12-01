import { createFileRoute } from "@tanstack/react-router";

import { NotificationDetailPage } from "@/features/billing/notifications/pages";
import { billingNotificationQuery } from "@/features/billing/queries";
import { page } from "@/lib/guard";

export const Route = createFileRoute("/_authed/billing/notifications/$id")({
  ...page({ permission: "billing_notification:read" }),
  loader: ({ context, params }) => context.queryClient.ensureQueryData(billingNotificationQuery(params.id)),
  component: function NotificationDetail() {
    const { id } = Route.useParams();
    return <NotificationDetailPage id={id} />;
  },
});
