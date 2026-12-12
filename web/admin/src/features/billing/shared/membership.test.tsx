import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, describe, expect, it } from "vitest";

import type { Term } from "../queries";
import { formatSeconds, TermCard, termLength } from "./membership";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root | undefined;

afterEach(() => {
  if (root) act(() => root?.unmount());
  root = undefined;
  document.body.innerHTML = "";
});

const term = (extra: Partial<Term>): Term => ({
  id: "t1",
  user_id: "u",
  level: 1,
  source_type: "order",
  source_id: "o1",
  granted_at: "2026-12-01T00:00:00Z",
  duration: "P1M",
  count: 1,
  created_at: "2026-12-01T00:00:00Z",
  ...extra,
});

// remaining 是"剩余"或"已收回"那一项的内容，没有这一项时为 undefined。
function remaining(t: Term) {
  const client = new QueryClient();
  client.setQueryData(["billing", "definitions"], {
    levels: [{ level: 1, title: "专业版" }],
    eligibility_rules: [],
    platforms: [],
    os: [],
  });
  root = createRoot(document.body.appendChild(document.createElement("div")));
  act(() =>
    root?.render(
      <QueryClientProvider client={client}>
        <TermCard term={t} segments={[]} />
      </QueryClientProvider>,
    ),
  );
  const item = [...document.querySelectorAll("dt")].find((dt) => dt.textContent === "剩余" || dt.textContent === "已收回");
  const text = item ? `${item.textContent}：${item.nextElementSibling?.textContent}` : undefined;
  act(() => root?.unmount());
  root = undefined;
  return text;
}

describe("TermCard", () => {
  it("剩余按现在的状态显示：没开始过不显示，用完显示已用完，收回显示收回时间", () => {
    expect(remaining(term({}))).toBeUndefined();
    expect(remaining(term({ remaining_seconds: 3 * 86400 }))).toBe("剩余：3 天");
    expect(remaining(term({ remaining_seconds: 0 }))).toBe("剩余：已用完");
    expect(remaining(term({ remaining_seconds: 0, revoked_at: "2026-12-05T00:00:00Z" }))).toMatch(/^已收回：2026/);
  });
});

describe("会员时长的显示", () => {
  it("剩余秒数最多显示两个单位，不足 1 分钟按 1 分钟", () => {
    expect(formatSeconds(3 * 86400 + 4 * 3600 + 5 * 60)).toBe("3 天 4 小时");
    expect(formatSeconds(86400 + 30 * 60)).toBe("1 天 30 分钟");
    expect(formatSeconds(2 * 3600)).toBe("2 小时");
    expect(formatSeconds(20)).toBe("1 分钟");
    expect(formatSeconds(0)).toBe("0 分钟");
  });

  it("时长写成单位加件数，不显示编码", () => {
    expect(termLength({ duration: "P1M", count: 1 })).toBe("1 个月");
    expect(termLength({ duration: "P1M", count: 3 })).toBe("1 个月 × 3");
  });
});
