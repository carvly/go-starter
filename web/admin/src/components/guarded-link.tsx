import { Link, type RegisteredRouter, useRouter, type ValidateLinkOptions } from "@tanstack/react-router";
import type { ReactNode } from "react";

import { canVisit } from "@/lib/permissions";
import type { FileRouteTypes } from "@/routeTree.gen";
import { useMe, usePermissions } from "@/lib/session";

// RoutePath 是链接能指向的页面路径（与 Link 的 to 相同，index 路由不带末尾的 /）。
export type RoutePath = FileRouteTypes["to"];

// useCanVisit 是当前员工能否进入 to 指向的页面：目标路由和它的每一层父路由声明的权限都要满足。
// 指向别的模块的页面时用它决定显示链接还是文字，不在调用方写死对方的权限码。to 是路由表里的路径，写错时编译失败。
export function useCanVisit(to: RoutePath): boolean {
  const router = useRouter();
  const me = useMe();
  const permissions = usePermissions();
  // 运行时 routesByPath 的键是去掉末尾 / 的 fullPath（index 路由优先于同路径的布局），与 to 相同；类型上的键带 /，所以要转换。
  const route = router.routesByPath[to as keyof typeof router.routesByPath];
  return route ? canVisit(route, me, permissions) : false;
}

// GuardedLink 是指向另一个页面的链接：员工进得去时是普通的 Link，进不去时只显示文字，避免点进去看到无权限页。
// 能否进入按目标路由和它每一层父路由声明的权限判断（useCanVisit），调用方不写权限码；参数与 Link 相同，有类型检查。
export function GuardedLink<TRouter extends RegisteredRouter, TOptions>(props: ValidateLinkOptions<TRouter, TOptions>): ReactNode;
export function GuardedLink(props: ValidateLinkOptions): ReactNode {
  const can = useCanVisit(props.to as RoutePath);
  if (!can) return <span className={plainText(props.className)}>{props.children as ReactNode}</span>;
  return <Link {...props} />;
}

// plainText 去掉只属于链接的样式（下划线、悬停效果），退化成文字时不再像能点的样子。
function plainText(className: string | undefined): string | undefined {
  return className
    ?.split(/\s+/)
    .filter((c) => c && !c.startsWith("hover:") && !c.startsWith("underline"))
    .join(" ");
}
