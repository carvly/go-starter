import { useQuery, useSuspenseQuery } from "@tanstack/react-query";
import { ArrowLeft } from "lucide-react";
import { useState } from "react";

import {
  billingRedeemBatchStatusMeta,
  billingRedeemCodeStatusMeta,
  billingRedeemLookupRequestMeta,
  listBillingRedeemBatchesMeta,
} from "@/api/meta.gen";
import { GuardedLink } from "@/components/guarded-link";
import { DataTable, PagePager, type DataTableColumn } from "@/components/data-table";
import { DateTimeCell, EnumCell, MoneyCell } from "@/components/data-table/cells";
import { EnumFilter, FilterBar } from "@/components/filters";
import { SubmitButton, onFormSubmit, useAppForm } from "@/components/form";
import { DescriptionItem, DescriptionList } from "@/components/overlay";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { enumOptions } from "@/lib/enum-options";
import { useCan } from "@/lib/session";

import { BillingPageHeader } from "../shared/guides";
import { CreateRedeemBatchDrawer, VoidRedeemDialog } from "./forms";
import {
  billingRedeemBatchQuery,
  billingRedeemBatchesQuery,
  type RedeemBatchDetail,
  type RedeemBatchFilters,
  type RedeemCode,
  useLookupRedeemCode,
} from "../queries";
import { ProductName, useProductTitles } from "../shared/products";

const columns = (productTitle: (id: string) => string): DataTableColumn<RedeemBatchDetail>[] => [
  {
    header: "批次",
    cell: ({ row }) => (
      <GuardedLink to="/billing/redeem/$id" params={{ id: row.original.batch.id }} className="font-medium hover:underline">
        {row.original.batch.name}
      </GuardedLink>
    ),
  },
  { header: "商品", cell: ({ row }) => productTitle(row.original.batch.product_id) },
  { header: "码数量", cell: ({ row }) => row.original.batch.code_count },
  {
    header: "兑换 / 作废 / 未用",
    cell: ({ row }) => `${row.original.stats.redeemed} / ${row.original.stats.voided} / ${row.original.stats.unused}`,
  },
  {
    header: "收回进度",
    cell: ({ row }) => `${row.original.stats.revoked} / ${row.original.stats.redeemed}`,
  },
  {
    header: "状态",
    cell: ({ row }) => <EnumCell value={row.original.batch.status} labels={billingRedeemBatchStatusMeta.labels} />,
  },
  { header: "创建时间", cell: ({ row }) => <DateTimeCell value={row.original.batch.created_at} /> },
];

function RedeemCodeLookup() {
  const lookup = useLookupRedeemCode();
  const canWrite = useCan("billing_redeem:write");
  const [found, setFound] = useState<RedeemCode>();
  const schema = billingRedeemLookupRequestMeta.form;
  const form = useAppForm({
    defaultValues: { code: "" },
    validators: { onSubmit: schema },
    onSubmit: async ({ value }) => setFound(await lookup.mutateAsync(schema.parse(value))),
  });
  return (
    <Card>
      <CardHeader>
        <CardTitle>按码查询</CardTitle>
        <CardDescription>响应只含哈希和状态，不回显明文。作废操作也只使用哈希。</CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        <form className="flex items-end gap-2" onSubmit={onFormSubmit(form)}>
          <div className="min-w-0 max-w-sm flex-1">
            <form.AppField name="code">{(f) => <f.PasswordField label="兑换码" autoComplete="off" />}</form.AppField>
          </div>
          <form.AppForm>
            <SubmitButton className="shrink-0">查询</SubmitButton>
          </form.AppForm>
        </form>
        {found && (
          <DescriptionList>
            <DescriptionItem label="状态">
              <EnumCell value={found.status} labels={billingRedeemCodeStatusMeta.labels} />
            </DescriptionItem>
            <DescriptionItem label="码哈希">
              <span className="break-all font-mono text-xs">{found.hash}</span>
            </DescriptionItem>
            <DescriptionItem label="批次">
              <GuardedLink to="/billing/redeem/$id" params={{ id: found.batch_id }} className="font-mono text-xs hover:underline">
                {found.batch_id}
              </GuardedLink>
            </DescriptionItem>
            <DescriptionItem label="兑换用户">{found.redeemed_by || "—"}</DescriptionItem>
            <DescriptionItem label="兑换时间">
              <DateTimeCell value={found.redeemed_at} />
            </DescriptionItem>
            <DescriptionItem label="授予 ID">{found.award_id || "—"}</DescriptionItem>
            {found.status !== "voided" && canWrite && (
              <DescriptionItem label="操作">
                <VoidRedeemDialog hash={found.hash} onVoided={() => setFound({ ...found, status: "voided" })} />
              </DescriptionItem>
            )}
          </DescriptionList>
        )}
      </CardContent>
    </Card>
  );
}

export function RedeemBatchListPage({
  filters,
  onChange,
}: {
  filters: RedeemBatchFilters;
  onChange: (filters: RedeemBatchFilters) => void;
}) {
  const { data, isLoading } = useQuery(billingRedeemBatchesQuery(filters));
  const productTitle = useProductTitles([
    ...(data?.items.map((v) => v.batch.product_id) ?? []),
    ...(filters.product_id ? [filters.product_id] : []),
  ]);
  return (
    <div className="flex flex-col gap-4">
      <BillingPageHeader page="redeem">{useCan("billing_redeem:write") && <CreateRedeemBatchDrawer />}</BillingPageHeader>
      <FilterBar>
        <EnumFilter
          label="状态"
          options={enumOptions(billingRedeemBatchStatusMeta)}
          value={filters.status}
          onChange={(status) => onChange({ ...filters, status, page: undefined })}
        />
      </FilterBar>
      {filters.product_id && (
        <p className="flex items-center gap-2 text-sm text-muted-foreground">
          只看兑换 {productTitle(filters.product_id)} 的批次
          <Button variant="link" size="sm" onClick={() => onChange({ ...filters, product_id: undefined, page: undefined })}>
            看全部
          </Button>
        </p>
      )}
      <DataTable
        columns={columns(productTitle)}
        data={data?.items}
        loading={isLoading}
        getRowId={(v) => v.batch.id}
        empty="还没有兑换码批次"
      />
      <PagePager
        page={filters.page ?? 1}
        size={listBillingRedeemBatchesMeta.pageSize}
        total={data?.total}
        totalCapped={data?.total_capped}
        onChange={(page) => onChange({ ...filters, page })}
      />
      <RedeemCodeLookup />
    </div>
  );
}

export function RedeemBatchDetailPage({ id }: { id: string }) {
  const { data: d } = useSuspenseQuery(billingRedeemBatchQuery(id));
  const canWrite = useCan("billing_redeem:write");
  const b = d.batch;
  const productTitle = useProductTitles([b.product_id]);
  return (
    <div className="flex flex-col gap-4">
      <GuardedLink to="/billing/redeem" className="flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground">
        <ArrowLeft className="size-4" />
        兑换码
      </GuardedLink>
      <Card>
        <CardHeader>
          <div className="flex items-center justify-between gap-4">
            <div>
              <CardTitle>{b.name}</CardTitle>
              <CardDescription className="font-mono text-xs">{b.id}</CardDescription>
            </div>
            {b.status !== "voided" && canWrite && <VoidRedeemDialog batchID={id} />}
          </div>
        </CardHeader>
        <CardContent>
          <DescriptionList>
            <DescriptionItem label="状态">
              <EnumCell value={b.status} labels={billingRedeemBatchStatusMeta.labels} />
            </DescriptionItem>
            <DescriptionItem label="商品">
              <ProductName id={b.product_id} title={productTitle} />
            </DescriptionItem>
            <DescriptionItem label="每码件数">{b.quantity}</DescriptionItem>
            <DescriptionItem label="每人限一个">{b.once_per_user ? "是" : "否"}</DescriptionItem>
            <DescriptionItem label="有效期">
              <DateTimeCell value={b.starts_at} /> — <DateTimeCell value={b.expires_at} />
            </DescriptionItem>
            <DescriptionItem label="结算价">
              <MoneyCell cents={b.settle_price_cents} currency={b.settle_currency} />
            </DescriptionItem>
            <DescriptionItem label="创建时间">
              <DateTimeCell value={b.created_at} />
            </DescriptionItem>
            <DescriptionItem label="作废原因">{b.void_reason || "—"}</DescriptionItem>
          </DescriptionList>
        </CardContent>
      </Card>
      <Card>
        <CardHeader>
          <CardTitle>兑换与收回进度</CardTitle>
          <CardDescription>作废并收回后，任务逐个执行；重新打开或刷新页面查看最新进度。</CardDescription>
        </CardHeader>
        <CardContent className="grid gap-4 sm:grid-cols-4">
          <div>已兑换：{d.stats.redeemed}</div>
          <div>已作废：{d.stats.voided}</div>
          <div>未使用：{d.stats.unused}</div>
          <div className="font-medium">
            已收回：{d.stats.revoked} / {d.stats.redeemed}
          </div>
        </CardContent>
      </Card>
      {b.status === "voided" && d.stats.revoked < d.stats.redeemed && (
        <Button variant="outline" className="self-start" onClick={() => window.location.reload()}>
          刷新收回进度
        </Button>
      )}
    </div>
  );
}
