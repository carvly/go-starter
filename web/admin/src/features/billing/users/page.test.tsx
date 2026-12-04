import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";

import { UserEntitlementPage } from "./page";

const { queryKeys } = vi.hoisted(() => ({ queryKeys: [] as unknown[][] }));
vi.mock("@tanstack/react-query", async (importOriginal) => ({
  ...(await importOriginal()),
  useSuspenseQuery: (query: { queryKey: readonly unknown[] }) => {
    queryKeys.push([...query.queryKey]);
    const section = query.queryKey[3];
    if (section === "entitlements") return { data: { segments: [], reclaim_logs: [] } };
    if (section === "quota") return { data: { balances: [], allowances: [], debts: [] } };
    return { data: { items: [], total: 1000, total_capped: false } };
  },
  useQuery: (query: { queryKey: readonly unknown[] }) =>
    query.queryKey[1] === "definitions"
      ? { data: { features: [], quotas: [], tier_groups: [], meters: [], eligibility_rules: [], platforms: [], os: [], regions: [] } }
      : { data: { items: [], next_cursor: undefined } },
  useQueryClient: () => ({ invalidateQueries: vi.fn() }),
  useMutation: () => ({ mutateAsync: vi.fn() }),
}));
vi.mock("@/lib/session", () => ({ useCan: () => false }));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root | undefined;

afterEach(() => {
  if (root) act(() => root?.unmount());
  root = undefined;
  document.body.innerHTML = "";
  queryKeys.length = 0;
});

describe("UserEntitlementPage", () => {
  it("额度桶和授予记录使用独立页码", async () => {
    const onChange = vi.fn();
    root = createRoot(document.body.appendChild(document.createElement("div")));
    act(() =>
      root?.render(
        <UserEntitlementPage
          id="01936f3e-8a2b-7c4d-9e5f-0a1b2c3d4e5f"
          filters={{ remaining_only: true, bucket_page: 2, award_page: 3 }}
          onChange={onChange}
        />,
      ),
    );

    const buckets = queryKeys.find((key) => key[3] === "buckets");
    const awards = queryKeys.find((key) => key[3] === "awards");
    expect(buckets?.[4]).toMatchObject({ page: 2, remaining_only: true });
    expect(awards?.[4]).toMatchObject({ page: 3 });

    const next = document.querySelectorAll<HTMLButtonElement>('button[aria-label="下一页"]');
    await act(async () => next[0].click());
    expect(onChange).toHaveBeenLastCalledWith({ remaining_only: true, bucket_page: 3, award_page: 3 });
    await act(async () => next[1].click());
    expect(onChange).toHaveBeenLastCalledWith({ remaining_only: true, bucket_page: 2, award_page: 4 });
  });
});
