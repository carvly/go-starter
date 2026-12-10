import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";

import { billingProductKindMeta, billingProductStatusMeta, listBillingProductsMeta } from "@/api/meta.gen";
import { DataTable, type DataTableColumn, PagePager } from "@/components/data-table";
import { DateTimeCell, EnumCell } from "@/components/data-table/cells";
import { EnumFilter, FilterBar, SearchInput, SortSelect } from "@/components/filters";
import { enumOptions } from "@/lib/enum-options";
import { useCan } from "@/lib/session";

import { TitleWithTip } from "@/components/info-tip";

import { BillingPageHeader } from "../shared/guides";
import { ProductFormDrawer } from "./form";
import { listingTips } from "./help";
import { billingProductsQuery, billingTrialsQuery, type ProductFilters, type ProductSummary } from "../queries";

// ListingsCell 是上架情况。没有在售上架项、但被启用的免费试用引用的商品是"只用于试用"：用户买不到，但能领试用。
function ListingsCell({ v, trialOnly }: { v: ProductSummary; trialOnly: boolean }) {
  if (v.on_sale_count === 0 && trialOnly) {
    return (
      <Link to="/billing/trials" className="underline underline-offset-4">
        只用于试用
      </Link>
    );
  }
  if (v.status === "active" && v.on_sale_count === 0) {
    return (
      <Link to="/billing/products/$id" params={{ id: v.id }} className="text-amber-700 underline underline-offset-4">
        {v.listing_count === 0 ? "用户买不到：还没有上架项" : "用户买不到：查看原因"}
      </Link>
    );
  }
  if (v.listing_count === 0) return <span className="text-muted-foreground">未添加</span>;
  return (
    <span>
      在售 {v.on_sale_count} / 共 {v.listing_count}
    </span>
  );
}

const columns = (trialContents: ReadonlySet<string>): DataTableColumn<ProductSummary>[] => [
  {
    header: "名称",
    cell: ({ row }) => (
      <Link to="/billing/products/$id" params={{ id: row.original.id }} className="font-medium underline underline-offset-4">
        {row.original.title}
      </Link>
    ),
  },
  { header: "编码", cell: ({ row }) => <span className="text-muted-foreground">{row.original.code}</span> },
  { header: "类型", cell: ({ row }) => <EnumCell value={row.original.kind} labels={billingProductKindMeta.labels} /> },
  { header: "状态", cell: ({ row }) => <EnumCell value={row.original.status} labels={billingProductStatusMeta.labels} /> },
  {
    id: "listings",
    header: () => <TitleWithTip tip={listingTips.what}>上架项</TitleWithTip>,
    cell: ({ row }) => <ListingsCell v={row.original} trialOnly={trialContents.has(row.original.id)} />,
  },
  { header: "创建时间", cell: ({ row }) => <DateTimeCell value={row.original.created_at} /> },
];

export function ProductListPage({ filters, onChange }: { filters: ProductFilters; onChange: (filters: ProductFilters) => void }) {
  const { data, isLoading } = useQuery(billingProductsQuery(filters));
  const { data: trials } = useQuery(billingTrialsQuery());
  const trialContents = new Set(trials?.items.filter((t) => t.status === "active").map((t) => t.product_id));
  const filter = (next: Omit<ProductFilters, "page">) => onChange({ ...filters, ...next, page: undefined });
  return (
    <div className="flex flex-col gap-4">
      <BillingPageHeader page="products">{useCan("billing_catalog:write") && <ProductFormDrawer />}</BillingPageHeader>
      <FilterBar>
        <SearchInput value={filters.q} placeholder="按编码或名称搜索" onSearch={(q) => filter({ q })} />
        <EnumFilter label="类型" options={enumOptions(billingProductKindMeta)} value={filters.kind} onChange={(kind) => filter({ kind })} />
        <EnumFilter
          label="状态"
          options={enumOptions(billingProductStatusMeta)}
          value={filters.status}
          onChange={(status) => filter({ status })}
        />
        <SortSelect
          value={filters.sort}
          defaultValue="-created_at"
          options={[
            { value: "-created_at", label: "最新创建" },
            { value: "created_at", label: "最早创建" },
            { value: "code", label: "编码升序" },
            { value: "-code", label: "编码降序" },
          ]}
          onChange={(sort) => filter({ sort })}
        />
      </FilterBar>
      <DataTable columns={columns(trialContents)} data={data?.items} loading={isLoading} getRowId={(v) => v.id} empty="还没有商品" />
      <PagePager
        page={filters.page ?? 1}
        size={listBillingProductsMeta.pageSize}
        total={data?.total}
        totalCapped={data?.total_capped}
        onChange={(page) => onChange({ ...filters, page })}
      />
    </div>
  );
}
