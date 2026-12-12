import { useQuery } from "@tanstack/react-query";

import { GuardedLink } from "@/components/guarded-link";
import { billingProductKindMeta, billingProductStatusMeta } from "@/api/meta.gen";
import type { PickerSource } from "@/components/form/fields";
import { useCan } from "@/lib/session";

import { billingProductOptionsQuery, type ProductOption, type ProductOptionFilter } from "../queries";

const productLabel = (p: ProductOption) => `${p.title}（${p.code}）`;
const kindLabels: Record<string, string> = billingProductKindMeta.labels;
const statusLabels: Record<string, string> = billingProductStatusMeta.labels;

// productSource 是 PickerField 选商品的数据来源：按名称或编码搜，已选的 ID 换成名称。filter 限定能选的商品（状态、类型），
// 由后端先筛再取，符合条件的商品不会因为不在全部商品的最新 20 个里而选不到。
function productSource(filter: ProductOptionFilter): PickerSource {
  return function useProductSource({ q, selected }) {
    const search = useQuery(billingProductOptionsQuery({ q, ...filter }));
    const chosen = useQuery(billingProductOptionsQuery({ ids: selected }));
    const known = [...(chosen.data?.items ?? []), ...(search.data?.items ?? [])];
    return {
      results: (search.data?.items ?? []).map((p) => ({
        value: p.id,
        label: productLabel(p),
        hint: `${kindLabels[p.kind] ?? p.kind} · ${statusLabels[p.status] ?? p.status}`,
      })),
      labelOf: (id) => {
        const p = known.find((v) => v.id === id);
        return p ? productLabel(p) : undefined;
      },
    };
  };
}

// useCardProductSource 能选草稿和已发布的会员卡（优惠只用于会员卡，可以先给还没发布的会员卡配好优惠）。
export const useCardProductSource = productSource({ status: ["draft", "active"], kind: ["membership_card"] });

// useProductTitles 把商品 ID 换成"名称（编码）"，在列表和详情里显示；还没取到时显示 ID。
export function useProductTitles(ids: readonly string[]) {
  const unique = [...new Set(ids)].slice(0, 100);
  const { data } = useQuery(billingProductOptionsQuery({ ids: unique }));
  return (id: string) => {
    const p = data?.items.find((v) => v.id === id);
    return p ? productLabel(p) : id;
  };
}

// ProductName 是商品的名称；有商品页权限时链接到商品详情。列表里一次显示多个商品时，由页面用 useProductTitles
// 一次取完再传 title，不传时自己取。
export function ProductName({ id, title }: { id: string; title?: (id: string) => string }) {
  const canRead = useCan("billing_catalog:read");
  const own = useProductTitles(title ? [] : [id]);
  const text = (title ?? own)(id);
  if (!canRead) return <span>{text}</span>;
  return (
    <GuardedLink to="/billing/products/$id" params={{ id }} className="hover:underline">
      {text}
    </GuardedLink>
  );
}
