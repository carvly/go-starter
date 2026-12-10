import { createFileRoute } from "@tanstack/react-router";

import { page } from "@/lib/guard";
import { UserProfileTab } from "@/features/users/detail";
import { userIdentitiesQuery, userSessionsQuery } from "@/features/users/queries";

export const Route = createFileRoute("/_authed/users/$id/")({
  ...page({ permission: "user:read", tab: { title: "基本信息", order: 10 } }),
  loader: ({ context, params }) =>
    Promise.all([
      context.queryClient.ensureQueryData(userIdentitiesQuery(params.id)),
      context.queryClient.ensureQueryData(userSessionsQuery(params.id)),
    ]),
  component: function UserProfile() {
    const { id } = Route.useParams();
    return <UserProfileTab id={id} />;
  },
});
