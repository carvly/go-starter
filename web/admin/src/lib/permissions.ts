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

declare module "@tanstack/react-router" {
  interface StaticDataRouteOption {
    permission?: Permission;
    nav?: NavItem;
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

type RouteLike = { fullPath: string; options: { staticData?: { permission?: Permission; nav?: NavItem } } };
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
