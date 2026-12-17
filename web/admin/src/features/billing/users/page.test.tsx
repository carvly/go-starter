import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";

import { UserMembershipPage } from "./page";

const membership = {
  level: 2,
  valid_until: "2026-12-31T00:00:00Z",
  current: [
    {
      id: "s1",
      user_id: "u",
      level: 2,
      source_type: "order",
      source_id: "o1",
      term_id: "t1",
      starts_at: "2026-12-01T00:00:00Z",
      ends_at: "2026-12-31T00:00:00Z",
      created_at: "2026-12-01T00:00:00Z",
    },
  ],
  queued: [
    {
      term: {
        id: "t2",
        user_id: "u",
        level: 1,
        source_type: "award",
        source_id: "a1",
        granted_at: "2026-11-01T00:00:00Z",
        duration: "P1M",
        count: 1,
        remaining_seconds: 3 * 86400 + 4 * 3600,
        created_at: "2026-11-01T00:00:00Z",
      },
      starts_at: "2026-12-31T00:00:00Z",
      ends_at: "2027-01-03T04:00:00Z",
      waiting_for: "membership",
    },
  ],
  subscriptions: [],
};

const { queryKeys, suspenseKeys, lists, mutateMock, can } = vi.hoisted(() => ({
  queryKeys: [] as unknown[][],
  suspenseKeys: [] as unknown[][],
  lists: { loading: false, awards: [] as unknown[] },
  mutateMock: vi.fn(),
  can: { grant: false },
}));
const page = { items: [], total: 1000, total_capped: false };
vi.mock("@tanstack/react-query", async (importOriginal) => ({
  ...(await importOriginal()),
  useSuspenseQuery: (query: { queryKey: readonly unknown[] }) => {
    queryKeys.push([...query.queryKey]);
    suspenseKeys.push([...query.queryKey]);
    if (query.queryKey[3] === "membership") return { data: membership };
    return { data: page };
  },
  useQuery: (query: { queryKey: readonly unknown[] }) => {
    if (query.queryKey[0] === "billing" && query.queryKey[1] === "users") {
      queryKeys.push([...query.queryKey]);
      if (lists.loading) return { data: undefined, isLoading: true };
      return { data: query.queryKey[3] === "awards" ? { ...page, items: lists.awards } : page, isLoading: false };
    }
    return query.queryKey[1] === "definitions"
      ? {
          data: {
            levels: [
              { level: 1, title: "基础版" },
              { level: 2, title: "专业版" },
            ],
            eligibility_rules: [],
            platforms: [],
            os: [],
          },
        }
      : { data: undefined };
  },
  useQueryClient: () => ({ invalidateQueries: vi.fn() }),
  useMutation: () => ({ mutateAsync: mutateMock }),
}));
vi.mock("@/lib/session", () => ({ useCan: (permission: string) => permission === "billing_grant:write" && can.grant }));
vi.mock("@/components/guarded-link", () => ({ GuardedLink: ({ children }: { children: unknown }) => children }));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root | undefined;

afterEach(() => {
  if (root) act(() => root?.unmount());
  root = undefined;
  document.body.innerHTML = "";
  queryKeys.length = 0;
  suspenseKeys.length = 0;
  lists.loading = false;
  lists.awards = [];
  mutateMock.mockReset();
  can.grant = false;
});

const options = () => [...document.querySelectorAll<HTMLElement>("[role=option]")];

async function choose(id: string, option: string) {
  await act(async () => document.getElementById(id)?.click());
  await act(async () =>
    options()
      .find((v) => v.textContent === option)!
      .click(),
  );
}

describe("UserMembershipPage", () => {
  it("显示现在的级别和排队的时长，授予记录按页码翻页", async () => {
    const onChange = vi.fn();
    root = createRoot(document.body.appendChild(document.createElement("div")));
    act(() =>
      root?.render(<UserMembershipPage id="01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e5f" filters={{ award_page: 3 }} onChange={onChange} />),
    );

    const text = document.body.textContent ?? "";
    expect(text).toContain("专业版");
    expect(text).toContain("剩余 3 天 4 小时");
    expect(text).toContain("等前面的会员时长用完");
    expect(text).not.toContain("额度");

    expect(queryKeys.find((key) => key[3] === "awards")?.[4]).toMatchObject({ page: 3 });
    await act(async () => document.querySelector<HTMLButtonElement>('button[aria-label="下一页"]')!.click());
    expect(onChange).toHaveBeenLastCalledWith({ award_page: 4 });
  });

  it("授予记录显示状态：没用完的可以收回，已用完、已收回的不能", () => {
    can.grant = true;
    const award = (id: string, reason: string, extra: object) => ({
      id,
      user_id: "u",
      source: "trial",
      source_ref: "",
      level: 1,
      duration: "P7D",
      reason,
      idempotency_key: "",
      revoke_reason: "",
      used_up: false,
      created_at: "2026-12-01T00:00:00Z",
      ...extra,
    });
    lists.awards = [
      award("a1", "活动赠送", {}),
      award("a2", "新人试用", { used_up: true }),
      award("a3", "发错用户", { revoked_at: "2026-12-02T00:00:00Z", revoke_reason: "发错了" }),
    ];
    root = createRoot(document.body.appendChild(document.createElement("div")));
    act(() => root?.render(<UserMembershipPage id="01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e5f" filters={{}} onChange={vi.fn()} />));

    const row = (reason: string) => [...document.querySelectorAll("tr")].find((tr) => tr.textContent?.includes(reason))!;
    const revocable = (reason: string) => [...row(reason).querySelectorAll("button")].some((b) => b.textContent === "收回授予");
    expect(row("活动赠送").textContent).toContain("未用完");
    expect(revocable("活动赠送")).toBe(true);
    expect(row("新人试用").textContent).toContain("已用完");
    expect(revocable("新人试用")).toBe(false);
    expect(row("发错用户").textContent).toContain("已收回");
    expect(row("发错用户").textContent).toContain("发错了");
    expect(revocable("发错用户")).toBe(false);
  });

  it("翻页列表各自加载，不让整个页签挂起：只有现在的会员由路由预加载", () => {
    lists.loading = true;
    root = createRoot(document.body.appendChild(document.createElement("div")));
    act(() => root?.render(<UserMembershipPage id="01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e5f" filters={{}} onChange={vi.fn()} />));

    expect(suspenseKeys.map((key) => key[3])).toEqual(["membership"]);
    const text = document.body.textContent ?? "";
    expect(text).toContain("专业版");
    expect(text).not.toContain("没有授予记录");
    expect(text).not.toContain("还没有过会员");
    expect(text).not.toContain("没有变动记录");
  });

  it("全部时段和变动记录各自按页码翻页，页码放在各自的参数里", async () => {
    const onChange = vi.fn();
    root = createRoot(document.body.appendChild(document.createElement("div")));
    act(() =>
      root?.render(
        <UserMembershipPage
          id="01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e5f"
          filters={{ award_page: 2, segment_page: 3, change_page: 5 }}
          onChange={onChange}
        />,
      ),
    );

    expect(queryKeys.find((key) => key[3] === "segments")?.[4]).toMatchObject({ page: 3, size: 20 });
    expect(queryKeys.find((key) => key[3] === "changes")?.[4]).toMatchObject({ page: 5, size: 20 });
    const next = [...document.querySelectorAll<HTMLButtonElement>('button[aria-label="下一页"]')];
    expect(next).toHaveLength(3);
    await act(async () => next[1].click());
    expect(onChange).toHaveBeenLastCalledWith({ award_page: 2, segment_page: 4, change_page: 5 });
    await act(async () => next[2].click());
    expect(onChange).toHaveBeenLastCalledWith({ award_page: 2, segment_page: 3, change_page: 6 });
  });

  it("发放会员：提交的级别是数字，带时长，类型只能选运营发放或补偿", async () => {
    can.grant = true;
    const userId = "01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e5f";
    root = createRoot(document.body.appendChild(document.createElement("div")));
    act(() => root?.render(<UserMembershipPage id={userId} filters={{}} onChange={vi.fn()} />));
    const trigger = [...document.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent === "发放会员")!;
    await act(async () => trigger.click());

    await choose("level", "专业版");
    await act(async () => document.getElementById("source")?.click());
    const labels = options().map((o) => o.textContent);
    expect(labels).toEqual(expect.arrayContaining(["运营发放", "补偿"]));
    for (const other of ["免费试用", "兑换码", "业务发放"]) expect(labels).not.toContain(other);
    await act(async () =>
      options()
        .find((o) => o.textContent === "补偿")!
        .click(),
    );
    const reason = document.getElementById("reason") as HTMLTextAreaElement;
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(reason, "工单 1234 服务中断补偿");
    act(() => reason.dispatchEvent(new Event("input", { bubbles: true })));
    const submit = [...document.querySelectorAll<HTMLButtonElement>("button[type=submit]")].find((b) => b.textContent === "发放")!;
    await act(async () => submit.click());

    expect(mutateMock).toHaveBeenCalledTimes(1);
    const { key, body } = mutateMock.mock.calls[0][0];
    expect(key).toMatch(/^[0-9a-f-]{36}$/);
    expect(body).toEqual({ user_id: userId, level: 2, duration: "P7D", source: "compensation", reason: "工单 1234 服务中断补偿" });
  });
});
