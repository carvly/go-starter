import { createMemoryHistory, createRootRoute, createRoute, createRouter, Outlet, RouterContextProvider } from "@tanstack/react-router";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";

import { GuardedLink } from "./guarded-link";

const session = vi.hoisted(() => ({ permissions: [] as string[] }));
vi.mock("@/lib/session", () => ({
  useMe: () => ({ id: "1", username: "alice", display_name: "Alice", super_admin: false, must_change_password: false }),
  usePermissions: () => session.permissions,
}));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// 与真实路由表同形：/users/$id 是布局（user:read），基本信息是 index 子路由，billing 是要另一个权限的页签。
function router() {
  const root = createRootRoute({ component: Outlet });
  const user = createRoute({ getParentRoute: () => root, path: "/users/$id", staticData: { permission: "user:read" } });
  const profile = createRoute({ getParentRoute: () => user, path: "/", staticData: { permission: "user:read" } });
  const billing = createRoute({ getParentRoute: () => user, path: "/billing", staticData: { permission: "billing_membership:read" } });
  return createRouter({ routeTree: root.addChildren([user.addChildren([profile, billing])]), history: createMemoryHistory() });
}

let root: Root | undefined;
afterEach(() => {
  if (root) act(() => root?.unmount());
  root = undefined;
  document.body.innerHTML = "";
});

// 测试里的路由不是注册的路由表，经一层无类型的包装传给 GuardedLink。
const Guarded = GuardedLink as unknown as (props: { to: string; params: object; className: string; children: string }) => ReactNode;
const Link = ({ to }: { to: string }) => (
  <Guarded to={to} params={{ id: "u1" }} className="font-mono hover:underline">
    用户
  </Guarded>
);

function render(to: string, permissions: string[]) {
  session.permissions = permissions;
  root = createRoot(document.body.appendChild(document.createElement("div")));
  act(() =>
    root?.render(
      <RouterContextProvider router={router()}>
        <Link to={to} />
      </RouterContextProvider>,
    ),
  );
  return document.body.firstElementChild!.firstElementChild!;
}

describe("GuardedLink", () => {
  it("目标路由和每一层父路由的权限都满足时是链接", () => {
    const el = render("/users/$id/billing", ["user:read", "billing_membership:read"]);
    expect(el.tagName).toBe("A");
    expect(el.getAttribute("href")).toBe("/users/u1/billing");
  });

  it("缺父路由或目标路由的权限时退化成文字，去掉链接样式", () => {
    for (const permissions of [["billing_membership:read"], ["user:read"]]) {
      const el = render("/users/$id/billing", permissions);
      expect(el.tagName).toBe("SPAN");
      expect(el.className).toBe("font-mono");
      act(() => root?.unmount());
      root = undefined;
      document.body.innerHTML = "";
    }
  });

  it("指向 index 路由时用不带末尾 / 的路径找到它", () => {
    expect(render("/users/$id", ["user:read"]).tagName).toBe("A");
  });
});
