import { Link, useRouter } from "@tanstack/react-router";
import { useMemo } from "react";

import { useMe, usePermissions } from "@/lib/session";
import { visibleTabs } from "@/lib/permissions";

// RouteTabs 是详情页的页签栏：列出 parent 路由下当前员工能进入的子页签（子路由的 staticData.tab）。
// 宿主布局只传自己的路由 ID 和路径参数，不认识挂靠的模块；只有一个页签时不显示页签栏。
export function RouteTabs({ parent, params }: { parent: string; params: Record<string, string> }) {
  const router = useRouter();
  const me = useMe();
  const permissions = usePermissions();
  const tabs = useMemo(
    () => visibleTabs(Object.values(router.routesById), parent, me, permissions),
    [router.routesById, parent, me, permissions],
  );
  if (tabs.length <= 1) return null;
  return (
    <nav className="flex gap-1 border-b" aria-label="页签">
      {tabs.map((tab) => (
        <Link
          key={tab.to}
          to={tab.to}
          params={params}
          activeOptions={{ exact: true, includeSearch: false }}
          className="-mb-px border-b-2 px-3 py-2 text-sm hover:text-foreground"
          activeProps={{ className: "border-primary text-foreground" }}
          inactiveProps={{ className: "border-transparent text-muted-foreground" }}
        >
          {tab.title}
        </Link>
      ))}
    </nav>
  );
}
