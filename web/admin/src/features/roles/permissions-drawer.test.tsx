import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";

import { PermissionsDrawer } from "./permissions-drawer";
import type { Role } from "./queries";

const { saveMock } = vi.hoisted(() => ({ saveMock: vi.fn() }));
vi.mock("./queries", async (importOriginal) => ({
  ...(await importOriginal()),
  useSetRolePermissions: () => ({ mutateAsync: saveMock }),
}));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root | undefined;

afterEach(() => {
  if (root) act(() => root?.unmount());
  root = undefined;
  document.body.innerHTML = "";
  saveMock.mockReset();
});

const role: Role = {
  id: "01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e5f",
  name: "运营",
  description: "",
  permissions: ["user:read", "user:gone", "user:disable"],
  created_at: "2026-12-01T00:00:00Z",
};

const catalog = [
  { code: "user:read", tag: "users", tag_summary: "用户", operations: ["查看用户"] },
  { code: "user:disable", tag: "users", tag_summary: "用户", operations: ["停用用户"] },
];

async function open() {
  const client = new QueryClient();
  client.setQueryData(["permissions", "catalog"], catalog);
  root = createRoot(document.body.appendChild(document.createElement("div")));
  act(() =>
    root?.render(
      <QueryClientProvider client={client}>
        <PermissionsDrawer role={role} />
      </QueryClientProvider>,
    ),
  );
  const trigger = [...document.querySelectorAll<HTMLButtonElement>("button")].find((v) => v.textContent === "权限")!;
  await act(async () => trigger.click());
}

// 点权限的文字：和管理员一样点整行，Label 把点击交给里面的勾选框。
const checkbox = (text: string) => [...document.querySelectorAll("label")].find((l) => l.textContent?.includes(text))!;
const button = (name: string) => [...document.querySelectorAll<HTMLButtonElement>("button")].find((v) => v.textContent === name)!;

describe("PermissionsDrawer", () => {
  it("取消再勾回同一项不算修改，直接关闭", async () => {
    await open();
    // user:disable 排在已有权限的前面：按勾选先后追加时，勾回后顺序就变了。
    await act(async () => checkbox("停用用户").click());
    await act(async () => checkbox("停用用户").click());
    await act(async () => button("取消").click());
    expect(document.body.textContent).not.toContain("放弃未保存的修改");
    await vi.waitFor(() => expect(document.querySelector("[data-slot=form-drawer]")).toBeNull());
  });

  it("只改了一项也算修改，关闭前确认", async () => {
    await open();
    await act(async () => checkbox("停用用户").click());
    await act(async () => button("取消").click());
    await vi.waitFor(() => expect(document.body.textContent).toContain("放弃未保存的修改"));
  });

  it("保存勾选的权限，去掉已失效的", async () => {
    saveMock.mockResolvedValue(undefined);
    await open();
    await act(async () => checkbox("停用用户").click());
    await act(async () => document.querySelector<HTMLFormElement>("[data-slot=form-drawer] form")?.requestSubmit());
    expect(saveMock).toHaveBeenCalledWith({ id: role.id, permissions: ["user:read"] });
  });
});
