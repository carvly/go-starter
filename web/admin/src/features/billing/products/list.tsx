import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";

import { billingProductKindMeta, billingProductStatusMeta, listBillingProductsMeta } from "@/api/meta.gen";
import { DataTable, type DataTableColumn, PagePager } from "@/components/data-table";
import { DateTimeCell, EnumCell } from "@/components/data-table/cells";
import { EnumFilter, FilterBar, SearchInput, SortSelect } from "@/components/filters";
import { enumOptions } from "@/lib/enum-options";
import { useCan } from "@/lib/session";

import { ProductFormDialog } from "./form";
import { billingProductsQuery, type Product, type ProductFilters } from "../queries";

const columns: DataTableColumn<Product>[] = [
  {
    header: "编码",
    cell: ({ row }) => (
      <Link to="/billing/products/$id" params={{ id: row.original.id }} className="font-medium underline-offset-4 hover:underline">
        {row.original.code}
      </Link>
    ),
  },
  { header: "名称", cell: ({ row }) => row.original.title },
  { header: "类型", cell: ({ row }) => <EnumCell value={row.original.kind} labels={billingProductKindMeta.labels} /> },
  { header: "状态", cell: ({ row }) => <EnumCell value={row.original.status} labels={billingProductStatusMeta.labels} /> },
  { header: "创建时间", cell: ({ row }) => <DateTimeCell value={row.original.created_at} /> },
];

export function ProductListPage({ filters, onChange }: { filters: ProductFilters; onChange: (filters: ProductFilters) => void }) {
  const { data, isLoading } = useQuery(billingProductsQuery(filters));
  const filter = (next: Omit<ProductFilters, "page">) => onChange({ ...filters, ...next, page: undefined });
  return (
    <div className="flex flex-col gap-4">
      <div className="flex items-center justify-between">
        <h1 className="text-lg font-medium">商品</h1>
        {useCan("billing_catalog:write") && <ProductFormDialog />}
      </div>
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
      <DataTable columns={columns} data={data?.items} loading={isLoading} getRowId={(v) => v.id} empty="还没有商品" />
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
