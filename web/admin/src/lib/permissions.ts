import type { LucideIcon } from "lucide-react";

import type { components } from "@/api/schema";

type Me = components["schemas"]["Me"];

// 页面声明的权限，取值同 api/admin.yaml 的 x-permission（public 只用于登录页，不在这里出现）：
// 不写或 authenticated 表示登录即可，superadmin 只有超级管理员，其余是 <资源>:<动作> 权限码。
export type Permission = string;

export type NavItem = {
  title: string;
  icon: LucideIcon;
  // 侧边栏分组名，不写归入"常用"；分组的先后见 groupOrder。
  group?: string;
  // 组内的二级目录，不写则直接显示在分组下。
  section?: string;
  // 同组或同目录内的顺序，小的在前；目录按其中第一项的顺序排列。
  order?: number;
};

// RouteTab 是详情页的一个子页签：写在宿主详情页的子路由上，宿主布局用 visibleTabs 收集，宿主不认识挂靠的模块。
// order 由宿主约定（写在宿主模块的文档里），小的在前。
export type RouteTab = { title: string; order: number };

declare module "@tanstack/react-router" {
  interface StaticDataRouteOption {
    permission?: Permission;
    nav?: NavItem;
    tab?: RouteTab;
  }
}

// hasPermission 只决定界面上显不显示；真正的拦截在后端。
export function hasPermission(me: Me, permissions: readonly string[], required: Permission | undefined): boolean {
  if (!required || required === "authenticated") return true;
  if (me.super_admin) return true;
  if (required === "superadmin") return false;
  return permissions.includes(required);
}

export type NavEntry = NavItem & { to: string };

// 侧边栏分组的顺序；不在这里的分组按名称排在后面。
const groupOrder = ["常用", "业务", "系统"];
const groupRank = (title: string) => {
  const i = groupOrder.indexOf(title);
  return i < 0 ? groupOrder.length : i;
};

export type NavSection = { title: string; items: NavEntry[] };
export type NavGroup = { title: string; items: NavEntry[]; sections: NavSection[] };

type RouteLike = {
  id?: string;
  fullPath: string;
  parentRoute?: unknown;
  options: { staticData?: { permission?: Permission; nav?: NavItem; tab?: RouteTab } };
};
type NavGroupBuilder = { items: NavEntry[]; sections: Map<string, NavEntry[]> };

const byOrder = (a: NavEntry, b: NavEntry) => (a.order ?? 0) - (b.order ?? 0) || a.title.localeCompare(b.title, "zh-CN");

// visibleNav 从路由树收集带 nav 的路由，按权限过滤后分组：新增页面只需在路由上写 nav，
// 不改共享的菜单数据。
export function visibleNav(routes: readonly RouteLike[], me: Me, permissions: readonly string[]): NavGroup[] {
  const groups = new Map<string, NavGroupBuilder>();
  for (const route of routes) {
    const meta = route.options.staticData;
    if (!meta?.nav || !hasPermission(me, permissions, meta.permission)) continue;
    const group = meta.nav.group ?? "常用";
    const builder = groups.get(group) ?? { items: [], sections: new Map<string, NavEntry[]>() };
    const entry = { ...meta.nav, to: route.fullPath.replace(/\/$/, "") || "/" };
    if (meta.nav.section) {
      const items = builder.sections.get(meta.nav.section) ?? [];
      items.push(entry);
      builder.sections.set(meta.nav.section, items);
    } else {
      builder.items.push(entry);
    }
    groups.set(group, builder);
  }
  return [...groups]
    .map(([title, builder]) => ({
      title,
      items: builder.items.sort(byOrder),
      sections: [...builder.sections]
        .map(([section, items]) => ({ title: section, items: items.sort(byOrder) }))
        .sort((a, b) => byOrder(a.items[0], b.items[0]) || a.title.localeCompare(b.title, "zh-CN")),
    }))
    .sort((a, b) => groupRank(a.title) - groupRank(b.title) || a.title.localeCompare(b.title, "zh-CN"));
}

// isNavActive 按路径段匹配：/roles 不能把 /roles-audit 也标成当前项。
export function isNavActive(pathname: string, to: string): boolean {
  if (to === "/") return pathname === "/";
  return pathname === to || pathname.startsWith(to + "/");
}

export type TabEntry = RouteTab & { to: string };

const parentOf = (route: RouteLike) => route.parentRoute as RouteLike | undefined;

// canVisit 是员工能否进入这个路由：它和每一层父路由声明的权限都要满足（守卫逐层生效）。
export function canVisit(route: RouteLike, me: Me, permissions: readonly string[]): boolean {
  for (let r: RouteLike | undefined = route; r; r = parentOf(r)) {
    if (!hasPermission(me, permissions, r.options.staticData?.permission)) return false;
  }
  return true;
}

// visibleTabs 是 parentId 路由下带 tab 的子路由，按权限过滤，按 order 再按标题排序。to 是路由的 fullPath（index 子路由去掉末尾的 /）。
export function visibleTabs(routes: readonly RouteLike[], parentId: string, me: Me, permissions: readonly string[]): TabEntry[] {
  return routes
    .filter((r) => parentOf(r)?.id === parentId && r.options.staticData?.tab && canVisit(r, me, permissions))
    .map((r) => ({ ...r.options.staticData!.tab!, to: r.fullPath.replace(/\/$/, "") }))
    .sort((a, b) => a.order - b.order || a.title.localeCompare(b.title, "zh-CN"));
}
