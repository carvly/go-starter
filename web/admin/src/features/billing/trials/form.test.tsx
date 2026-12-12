import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";

import type { Trial } from "../queries";
import { TrialFormDrawer } from "./form";

const { saveMock } = vi.hoisted(() => ({ saveMock: vi.fn() }));
vi.mock("../queries", async (importOriginal) => ({
  ...(await importOriginal()),
  useSaveTrial: () => ({ mutateAsync: saveMock }),
}));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root | undefined;

afterEach(() => {
  if (root) act(() => root?.unmount());
  root = undefined;
  document.body.innerHTML = "";
  saveMock.mockReset();
});

// 从没保存过的设置：停用、级别 0、版本 0。
const unsaved: Trial = { enabled: false, level: 0, duration: "", conditions: {}, version: 0, claimed_count: 0 };

async function open(levels: { level: number; title: string }[], trial = unsaved) {
  const client = new QueryClient();
  client.setQueryData(["billing", "definitions"], { levels, eligibility_rules: [], platforms: [], os: [] });
  root = createRoot(document.body.appendChild(document.createElement("div")));
  act(() =>
    root?.render(
      <QueryClientProvider client={client}>
        <TrialFormDrawer trial={trial} />
      </QueryClientProvider>,
    ),
  );
  const trigger = [...document.querySelectorAll<HTMLButtonElement>("button")].find((v) => v.textContent === "编辑设置")!;
  await act(async () => trigger.click());
}

const levelText = () => document.getElementById("level")?.querySelector("[data-slot=select-value]")?.textContent;
const submit = () => act(async () => document.querySelector<HTMLFormElement>("[data-slot=form-drawer] form")?.requestSubmit());

describe("TrialFormDrawer", () => {
  it("从没保存过、只有一个级别时直接选上，保存带上版本 0", async () => {
    await open([{ level: 1, title: "专业版" }]);
    expect(levelText()).toBe("专业版");
    await act(async () => document.getElementById("enabled")?.click());
    await submit();
    expect(saveMock).toHaveBeenCalledWith(expect.objectContaining({ enabled: true, level: 1, duration: "P3D", version: 0 }));
  });

  it("有多个级别时留给管理员选，没选就保存时错误显示在级别上并聚焦", async () => {
    await open([
      { level: 1, title: "基础版" },
      { level: 2, title: "专业版" },
    ]);
    expect(levelText()).toBe("请选择");
    await submit();
    expect(saveMock).not.toHaveBeenCalled();
    await vi.waitFor(() => expect(document.activeElement).toBe(document.getElementById("level")));
  });

  it("开发没有登记条件时“谁能领”显示不限，不把可选项当成缺失", async () => {
    await open([{ level: 1, title: "专业版" }]);
    expect(document.body.textContent).toContain("暂无可选的条件，不限。");
    expect(document.body.textContent).not.toContain("暂无可选的条件。产品已有的能力");
  });
});
