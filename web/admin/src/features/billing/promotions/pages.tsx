import { useQuery, useSuspenseQuery } from "@tanstack/react-query";
import { ArrowLeft } from "lucide-react";

import { GuardedLink } from "@/components/guarded-link";
import { billingDiscountTypeMeta, billingPromotionStatusMeta, listBillingPromotionsMeta } from "@/api/meta.gen";
import { DataTable, PagePager, type DataTableColumn } from "@/components/data-table";
import { DateTimeCell, EnumCell, MoneyCell } from "@/components/data-table/cells";
import { BoolFilter, EnumFilter, FilterBar } from "@/components/filters";
import { DescriptionItem, DescriptionList } from "@/components/overlay";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { enumOptions } from "@/lib/enum-options";
import { useCan } from "@/lib/session";

import { conditionsText } from "../shared/conditions";
import { useDefinitions } from "../shared/definitions";
import { ProductName, useProductTitles } from "../shared/products";
import { BillingPageHeader } from "../shared/guides";
import { PromotionFormDrawer } from "./form";
import { billingPromotionQuery, billingPromotionsQuery, type Promotion, type PromotionFilters } from "../queries";

function Discount({ promotion }: { promotion: Promotion }) {
  if (promotion.discount.type === "percent") return <span>减 {promotion.discount.percent}%</span>;
  return (
    <span>
      {promotion.discount.amounts?.map((v) => (
        <span key={v.currency} className="mr-2">
          <MoneyCell cents={v.amount_cents} currency={v.currency} />
        </span>
      )) ?? "—"}
    </span>
  );
}

const columns = (productTitle: (id: string) => string): DataTableColumn<Promotion>[] => [
  {
    header: "名称",
    cell: ({ row }) => (
      <GuardedLink to="/billing/promotions/$id" params={{ id: row.original.id }} className="font-medium hover:underline">
        {row.original.name}
      </GuardedLink>
    ),
  },
  { header: "优惠码", cell: ({ row }) => row.original.code || "自动适用" },
  {
    header: "适用商品",
    cell: ({ row }) => (
      <span className="block max-w-64 truncate" title={row.original.product_ids.map(productTitle).join("、")}>
        {row.original.product_ids.map(productTitle).join("、")}
      </span>
    ),
  },
  {
    header: "减价方式",
    cell: ({ row }) => <EnumCell value={row.original.discount.type} labels={billingDiscountTypeMeta.labels} />,
  },
  { header: "优惠", cell: ({ row }) => <Discount promotion={row.original} /> },
  { header: "已用 / 名额", cell: ({ row }) => `${row.original.used} / ${row.original.total_limit || "不限"}` },
  {
    header: "状态",
    cell: ({ row }) => (
      <EnumCell
        value={row.original.status}
        labels={billingPromotionStatusMeta.labels}
        variants={{ active: "default", disabled: "secondary" }}
      />
    ),
  },
  { header: "创建时间", cell: ({ row }) => <DateTimeCell value={row.original.created_at} /> },
];

export function PromotionListPage({ filters, onChange }: { filters: PromotionFilters; onChange: (filters: PromotionFilters) => void }) {
  const { data, isLoading } = useQuery(billingPromotionsQuery(filters));
  const productTitle = useProductTitles([
    ...(data?.items.flatMap((v) => v.product_ids) ?? []),
    ...(filters.product_id ? [filters.product_id] : []),
  ]);
  return (
    <div className="flex flex-col gap-4">
      <BillingPageHeader page="promotions">{useCan("billing_promotion:write") && <PromotionFormDrawer />}</BillingPageHeader>
      <FilterBar>
        <EnumFilter
          label="状态"
          options={enumOptions(billingPromotionStatusMeta)}
          value={filters.status}
          onChange={(status) => onChange({ ...filters, status, page: undefined })}
        />
        <BoolFilter
          label="优惠码"
          labels={["有优惠码", "自动适用"]}
          value={filters.has_code}
          onChange={(has_code) => onChange({ ...filters, has_code, page: undefined })}
        />
      </FilterBar>
      {filters.product_id && (
        <p className="flex items-center gap-2 text-sm text-muted-foreground">
          只看适用于 {productTitle(filters.product_id)} 的优惠
          <Button variant="link" size="sm" onClick={() => onChange({ ...filters, product_id: undefined, page: undefined })}>
            看全部
          </Button>
        </p>
      )}
      <DataTable columns={columns(productTitle)} data={data?.items} loading={isLoading} getRowId={(v) => v.id} empty="还没有优惠" />
      <PagePager
        page={filters.page ?? 1}
        size={listBillingPromotionsMeta.pageSize}
        total={data?.total}
        totalCapped={data?.total_capped}
        onChange={(page) => onChange({ ...filters, page })}
      />
    </div>
  );
}

export function PromotionDetailPage({ id }: { id: string }) {
  const { data: v } = useSuspenseQuery(billingPromotionQuery(id));
  const defs = useDefinitions();
  const productTitle = useProductTitles(v.product_ids);
  return (
    <div className="flex flex-col gap-4">
      <GuardedLink to="/billing/promotions" className="flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground">
        <ArrowLeft className="size-4" />
        优惠
      </GuardedLink>
      <Card>
        <CardHeader>
          <div className="flex items-center justify-between gap-4">
            <div>
              <CardTitle>{v.name}</CardTitle>
              <CardDescription>{v.code || "自动适用"}</CardDescription>
            </div>
            {useCan("billing_promotion:write") && (
              <PromotionFormDrawer promotion={v} trigger={<Button variant="outline">编辑优惠</Button>} />
            )}
          </div>
        </CardHeader>
        <CardContent>
          <DescriptionList>
            <DescriptionItem label="状态">
              <EnumCell value={v.status} labels={billingPromotionStatusMeta.labels} />
            </DescriptionItem>
            <DescriptionItem label="减价">
              <Discount promotion={v} />
            </DescriptionItem>
            <DescriptionItem label="适用商品">
              {v.product_ids.map((pid, i) => (
                <span key={pid}>
                  {i > 0 && "、"}
                  <ProductName id={pid} title={productTitle} />
                </span>
              ))}
            </DescriptionItem>
            <DescriptionItem label="谁能用">{conditionsText(v.conditions, defs)}</DescriptionItem>
            <DescriptionItem label="名额">
              已用 {v.used} / {v.total_limit || "不限"}；{v.once_per_user ? "每人一次" : "不限每人次数"}
            </DescriptionItem>
            <DescriptionItem label="有效期">
              <DateTimeCell value={v.starts_at} /> — <DateTimeCell value={v.ends_at} />
            </DescriptionItem>
            <DescriptionItem label="更新时间">
              <DateTimeCell value={v.updated_at} />
            </DescriptionItem>
          </DescriptionList>
        </CardContent>
      </Card>
    </div>
  );
}
