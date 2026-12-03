import { useQuery, useSuspenseQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { ArrowLeft } from "lucide-react";

import { billingRefundStatusMeta, listBillingRefundsMeta } from "@/api/meta.gen";
import { DataTable, type DataTableColumn, PagePager } from "@/components/data-table";
import { DateTimeCell, EnumCell, MoneyCell } from "@/components/data-table/cells";
import { DateRangeFilter, EnumFilter, FilterBar, SearchInput, SortSelect } from "@/components/filters";
import { DescriptionItem, DescriptionList } from "@/components/overlay";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { toast } from "@/components/ui/toast";
import { enumOptions } from "@/lib/enum-options";
import { useCan } from "@/lib/session";

import { BillingPageHeader } from "../shared/guides";
import { ReclaimLogs } from "../shared/reclaim";
import { billingRefundQuery, billingRefundsQuery, type Refund, type RefundFilters, useSyncRefund } from "../queries";

const columns: DataTableColumn<Refund>[] = [
  {
    header: "退款单号",
    cell: ({ row }) => (
      <Link to="/billing/refunds/$id" params={{ id: row.original.id }} className="font-mono text-xs hover:underline">
        {row.original.number}
      </Link>
    ),
  },
  {
    header: "订单",
    cell: ({ row }) => (
      <Link to="/billing/orders/$id" params={{ id: row.original.order_id }} className="font-mono text-xs hover:underline">
        {row.original.order_id}
      </Link>
    ),
  },
  { header: "用户 ID", cell: ({ row }) => row.original.user_id },
  {
    header: "金额",
    cell: ({ row }) =>
      row.original.amount_known ? (
        <span>
          <MoneyCell cents={row.original.amount_cents} currency={row.original.currency} />
        </span>
      ) : (
        "渠道未提供"
      ),
  },
  { header: "状态", cell: ({ row }) => <EnumCell value={row.original.status} labels={billingRefundStatusMeta.labels} /> },
  { header: "发起方", cell: ({ row }) => row.original.initiator },
  { header: "创建时间", cell: ({ row }) => <DateTimeCell value={row.original.created_at} /> },
];

export function RefundListPage({ filters, onChange }: { filters: RefundFilters; onChange: (filters: RefundFilters) => void }) {
  const { data, isLoading } = useQuery(billingRefundsQuery(filters));
  const filter = (next: Omit<RefundFilters, "page">) => onChange({ ...filters, ...next, page: undefined });
  return (
    <div className="flex flex-col gap-4">
      <BillingPageHeader page="refunds" />
      <FilterBar>
        <SearchInput value={filters.user_id} placeholder="用户 ID" onSearch={(user_id) => filter({ user_id })} />
        <SearchInput value={filters.order_id} placeholder="订单 ID" onSearch={(order_id) => filter({ order_id })} />
        <SearchInput value={filters.channel} placeholder="渠道" onSearch={(channel) => filter({ channel })} />
        <EnumFilter
          label="状态"
          options={enumOptions(billingRefundStatusMeta)}
          value={filters.status}
          onChange={(status) => filter({ status })}
        />
        <DateRangeFilter
          id="refunds-created"
          label="创建时间"
          value={{ from: filters.created_at_from, to: filters.created_at_to }}
          onChange={(r) => filter({ created_at_from: r.from, created_at_to: r.to })}
        />
        <SortSelect
          value={filters.sort}
          defaultValue="-created_at"
          options={[
            { value: "-created_at", label: "最新创建" },
            { value: "created_at", label: "最早创建" },
            { value: "-amount_cents", label: "金额从高到低" },
            { value: "amount_cents", label: "金额从低到高" },
          ]}
          onChange={(sort) => filter({ sort })}
        />
      </FilterBar>
      <DataTable columns={columns} data={data?.items} loading={isLoading} getRowId={(v) => v.id} empty="没有符合条件的退款" />
      <PagePager
        page={filters.page ?? 1}
        size={listBillingRefundsMeta.pageSize}
        total={data?.total}
        totalCapped={data?.total_capped}
        onChange={(page) => onChange({ ...filters, page })}
      />
    </div>
  );
}

export function RefundDetailPage({ id }: { id: string }) {
  const { data: d } = useSuspenseQuery(billingRefundQuery(id));
  const r = d.refund;
  const sync = useSyncRefund();
  return (
    <div className="flex flex-col gap-4">
      <Link to="/billing/refunds" className="flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground">
        <ArrowLeft className="size-4" />
        退款
      </Link>
      <Card>
        <CardHeader>
          <div className="flex items-center justify-between">
            <div>
              <CardTitle>{r.number}</CardTitle>
              <CardDescription>{r.channel}</CardDescription>
            </div>
            {useCan("billing_refund:write") && (r.status === "pending" || r.status === "abnormal") && (
              <Button
                variant="outline"
                disabled={sync.isPending}
                onClick={() => sync.mutate(id, { onSuccess: () => toast.add({ title: "已提交同步，稍后刷新查看结果" }) })}
              >
                同步退款
              </Button>
            )}
          </div>
        </CardHeader>
        <CardContent>
          <DescriptionList>
            <DescriptionItem label="订单">
              <Link to="/billing/orders/$id" params={{ id: r.order_id }} className="font-mono text-xs hover:underline">
                {r.order_id}
              </Link>
            </DescriptionItem>
            <DescriptionItem label="用户 ID">{r.user_id}</DescriptionItem>
            <DescriptionItem label="金额">
              {r.amount_known ? (
                <>
                  <MoneyCell cents={r.amount_cents} currency={r.currency} />
                </>
              ) : (
                "渠道未提供"
              )}
            </DescriptionItem>
            <DescriptionItem label="状态">
              <EnumCell value={r.status} labels={billingRefundStatusMeta.labels} />
            </DescriptionItem>
            <DescriptionItem label="退款原因（用户可见）">{r.reason}</DescriptionItem>
            <DescriptionItem label="内部说明">{r.note || "—"}</DescriptionItem>
            <DescriptionItem label="渠道退款单号">{r.channel_refund_id || "—"}</DescriptionItem>
            <DescriptionItem label="失败或异常原因">{r.failure || "—"}</DescriptionItem>
            <DescriptionItem label="成功时间">
              <DateTimeCell value={r.succeeded_at} />
            </DescriptionItem>
          </DescriptionList>
        </CardContent>
      </Card>
      <ReclaimLogs logs={d.reclaim_logs} title="这笔退款收回了什么" />
    </div>
  );
}
