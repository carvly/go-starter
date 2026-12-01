import { useQuery, useSuspenseQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { ArrowLeft } from "lucide-react";

import { billingDiscountTypeMeta, billingPromotionStatusMeta, listBillingPromotionsMeta } from "@/api/meta.gen";
import { DataTable, PagePager, type DataTableColumn } from "@/components/data-table";
import { DateTimeCell, EnumCell, MoneyCell } from "@/components/data-table/cells";
import { BoolFilter, EnumFilter, FilterBar } from "@/components/filters";
import { DescriptionItem, DescriptionList } from "@/components/overlay";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { enumOptions } from "@/lib/enum-options";
import { useCan } from "@/lib/session";

import { PromotionFormDialog } from "./form";
import { billingPromotionQuery, billingPromotionsQuery, type Promotion, type PromotionFilters } from "../queries";

function Discount({ promotion }: { promotion: Promotion }) {
  if (promotion.discount.type === "percent") return <span>减 {promotion.discount.percent}%</span>;
  return (
    <span>
      {promotion.discount.amounts?.map((v) => (
        <span key={v.currency} className="mr-2">
          {v.currency} <MoneyCell cents={v.amount_cents} />
        </span>
      )) ?? "—"}
    </span>
  );
}

const columns: DataTableColumn<Promotion>[] = [
  {
    header: "名称",
    cell: ({ row }) => (
      <Link to="/billing/promotions/$id" params={{ id: row.original.id }} className="font-medium hover:underline">
        {row.original.name}
      </Link>
    ),
  },
  { header: "优惠码", cell: ({ row }) => row.original.code || "自动适用" },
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
  return (
    <div className="flex flex-col gap-4">
      <div className="flex items-center justify-between">
        <h1 className="text-lg font-medium">优惠</h1>
        {useCan("billing_promotion:write") && <PromotionFormDialog />}
      </div>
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
      <DataTable columns={columns} data={data?.items} loading={isLoading} getRowId={(v) => v.id} empty="还没有优惠" />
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
  const conditions = [
    v.conditions.min_tier ? `最低档位 ${v.conditions.min_tier.group} ≥ ${v.conditions.min_tier.min_tier_level}` : "",
    v.conditions.platforms?.length ? `平台 ${v.conditions.platforms.join("、")}` : "",
    v.conditions.regions?.length ? `地区 ${v.conditions.regions.join("、")}` : "",
    v.conditions.user_ids?.length ? `指定 ${v.conditions.user_ids.length} 个用户` : "",
    v.conditions.rules?.length ? `规则 ${v.conditions.rules.join("、")}` : "",
  ].filter(Boolean);
  return (
    <div className="flex flex-col gap-4">
      <Link to="/billing/promotions" className="flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground">
        <ArrowLeft className="size-4" />
        优惠
      </Link>
      <Card>
        <CardHeader>
          <div className="flex items-center justify-between gap-4">
            <div>
              <CardTitle>{v.name}</CardTitle>
              <CardDescription>{v.code || "自动适用"}</CardDescription>
            </div>
            {useCan("billing_promotion:write") && (
              <PromotionFormDialog promotion={v} trigger={<Button variant="outline">编辑优惠</Button>} />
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
              <span className="font-mono text-xs">{v.product_ids.join("、")}</span>
            </DescriptionItem>
            <DescriptionItem label="赠送">
              {v.bonus ? `${v.bonus.key} ${v.bonus.amount}${v.bonus.valid_for ? ` / ${v.bonus.valid_for}` : ""}` : "无"}
            </DescriptionItem>
            <DescriptionItem label="适用条件">{conditions.length ? conditions.join("；") : "无额外条件"}</DescriptionItem>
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
