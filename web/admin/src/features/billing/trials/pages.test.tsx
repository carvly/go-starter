import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";

import type { Trial } from "../queries";
import { TrialPage } from "./pages";

const { state } = vi.hoisted(() => ({ state: { trial: undefined as Trial | undefined } }));
vi.mock("@tanstack/react-query", async (importOriginal) => ({
  ...(await importOriginal()),
  useQuery: (query: { queryKey: readonly unknown[] }) => {
    if (query.queryKey[1] === "trial") return { data: state.trial };
    if (query.queryKey[1] === "definitions") {
      return {
        data: {
          levels: [{ level: 1, title: "专业版" }],
          eligibility_rules: [{ name: "new_user", title: "注册 7 天内的新用户", description: "" }],
          platforms: [],
          os: [],
        },
      };
    }
    return { data: undefined };
  },
}));
vi.mock("@/lib/session", () => ({ useCan: () => false }));
vi.mock("@/components/guarded-link", () => ({ GuardedLink: ({ children }: { children: unknown }) => children }));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root | undefined;

afterEach(() => {
  if (root) act(() => root?.unmount());
  root = undefined;
  document.body.innerHTML = "";
});

async function render(trial: Trial) {
  state.trial = trial;
  root = createRoot(document.body.appendChild(document.createElement("div")));
  await act(async () => root?.render(<TrialPage />));
}

describe("TrialPage", () => {
  it("从没设置过时说明用户看不到试用、下一步做什么", async () => {
    await render({ enabled: false, level: 0, duration: "", conditions: {}, version: 0, claimed_count: 0 });
    expect(document.body.textContent).toContain("还没有设置免费试用");
    expect(document.body.textContent).toContain("未设置");
  });

  it("启用的设置显示级别、时长、谁能领和领取人数", async () => {
    await render({
      enabled: true,
      level: 1,
      duration: "P7D",
      conditions: { rules: ["new_user"] },
      version: 3,
      claimed_count: 42,
      updated_at: "2026-12-01T00:00:00Z",
    });
    const text = document.body.textContent ?? "";
    expect(text).not.toContain("还没有设置免费试用");
    expect(text).toContain("专业版");
    expect(text).toContain("7 天");
    expect(text).toContain("注册 7 天内的新用户");
    expect(text).toContain("42");
  });
});
