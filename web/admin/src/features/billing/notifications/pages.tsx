import { useQuery, useSuspenseQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { ArrowLeft } from "lucide-react";
import { useState } from "react";

import { billingNotificationStatusMeta, listBillingNotificationsMeta } from "@/api/meta.gen";
import { DataTable, type DataTableColumn, PagePager } from "@/components/data-table";
import { DateTimeCell, EnumCell, MoneyCell } from "@/components/data-table/cells";
import { BoolFilter, EnumFilter, FilterBar, SearchInput } from "@/components/filters";
import { DescriptionItem, DescriptionList } from "@/components/overlay";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { toast } from "@/components/ui/toast";
import { enumOptions } from "@/lib/enum-options";
import { useCan } from "@/lib/session";

import { BillingPageHeader } from "../shared/guides";
import {
  billingNotificationQuery,
  billingNotificationsQuery,
  type Notification,
  type NotificationFilters,
  useRetryNotification,
} from "../queries";

function RetryButton({ id }: { id: string }) {
  const retry = useRetryNotification();
  return (
    <Button
      variant="outline"
      size="sm"
      disabled={retry.isPending}
      onClick={() => retry.mutate(id, { onSuccess: () => toast.add({ title: "已提交重试，稍后刷新查看结果" }) })}
    >
      重试
    </Button>
  );
}

export function NotificationListPage({
  filters,
  onChange,
}: {
  filters: NotificationFilters;
  onChange: (filters: NotificationFilters) => void;
}) {
  const { data, isLoading } = useQuery(billingNotificationsQuery(filters));
  const [now] = useState(Date.now);
  const canOperate = useCan("billing_order:operate");
  const columns: DataTableColumn<Notification>[] = [
    {
      header: "通知 ID",
      cell: ({ row }) => (
        <Link to="/billing/notifications/$id" params={{ id: row.original.id }} className="font-mono text-xs hover:underline">
          {row.original.notification_id}
        </Link>
      ),
    },
    { header: "渠道", cell: ({ row }) => row.original.channel },
    { header: "通知类型", cell: ({ row }) => row.original.notification_type || "—" },
    { header: "交易号", cell: ({ row }) => row.original.transaction_id || "—" },
    { header: "原交易号", cell: ({ row }) => row.original.original_transaction_id || "—" },
    { header: "订单号", cell: ({ row }) => row.original.order_number || "—" },
    { header: "退款单号", cell: ({ row }) => row.original.refund_number || "—" },
    { header: "状态", cell: ({ row }) => <EnumCell value={row.original.status} labels={billingNotificationStatusMeta.labels} /> },
    { header: "错误", cell: ({ row }) => row.original.error || "—" },
    { header: "接收时间", cell: ({ row }) => <DateTimeCell value={row.original.received_at} /> },
  ];
  if (canOperate)
    columns.push({
      header: "操作",
      cell: ({ row }) => {
        const stuck = row.original.status === "pending" && now - new Date(row.original.received_at).getTime() >= 3600000;
        return row.original.status === "failed" || stuck ? <RetryButton id={row.original.id} /> : null;
      },
    });
  const filter = (next: Omit<NotificationFilters, "page">) => onChange({ ...filters, ...next, page: undefined });
  return (
    <div className="flex flex-col gap-4">
      <BillingPageHeader page="notifications" />
      <FilterBar>
        <SearchInput value={filters.channel} placeholder="渠道" onSearch={(channel) => filter({ channel })} />
        <SearchInput value={filters.order_number} placeholder="完整订单号" onSearch={(order_number) => filter({ order_number })} />
        <EnumFilter
          label="状态"
          options={enumOptions(billingNotificationStatusMeta)}
          value={filters.status}
          onChange={(status) => filter({ status })}
        />
        <BoolFilter label="卡住超过一小时" value={filters.stuck} onChange={(stuck) => filter({ stuck })} />
      </FilterBar>
      <DataTable columns={columns} data={data?.items} loading={isLoading} getRowId={(v) => v.id} empty="没有符合条件的通知" />
      <PagePager
        page={filters.page ?? 1}
        size={listBillingNotificationsMeta.pageSize}
        total={data?.total}
        totalCapped={data?.total_capped}
        onChange={(page) => onChange({ ...filters, page })}
      />
    </div>
  );
}

export function NotificationDetailPage({ id }: { id: string }) {
  const { data: n } = useSuspenseQuery(billingNotificationQuery(id));
  const [now] = useState(Date.now);
  const canRetry =
    useCan("billing_order:operate") &&
    (n.status === "failed" || (n.status === "pending" && now - new Date(n.received_at).getTime() >= 3600000));
  return (
    <div className="flex flex-col gap-4">
      <Link to="/billing/notifications" className="flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground">
        <ArrowLeft className="size-4" />
        渠道通知
      </Link>
      <Card>
        <CardHeader>
          <div className="flex items-center justify-between">
            <div>
              <CardTitle>{n.notification_id}</CardTitle>
              <CardDescription>{n.channel}</CardDescription>
            </div>
            {canRetry && <RetryButton id={id} />}
          </div>
        </CardHeader>
        <CardContent>
          <DescriptionList>
            <DescriptionItem label="状态">
              <EnumCell value={n.status} labels={billingNotificationStatusMeta.labels} />
            </DescriptionItem>
            <DescriptionItem label="通知类型">{n.notification_type || "—"}</DescriptionItem>
            <DescriptionItem label="交易号">{n.transaction_id || "—"}</DescriptionItem>
            <DescriptionItem label="原交易号">{n.original_transaction_id || "—"}</DescriptionItem>
            <DescriptionItem label="订单号">{n.order_number || "—"}</DescriptionItem>
            <DescriptionItem label="退款单号">{n.refund_number || "—"}</DescriptionItem>
            <DescriptionItem label="错误">{n.error || "—"}</DescriptionItem>
            <DescriptionItem label="接收时间">
              <DateTimeCell value={n.received_at} />
            </DescriptionItem>
            <DescriptionItem label="处理时间">
              <DateTimeCell value={n.processed_at} />
            </DescriptionItem>
            {n.store_event && (
              <DescriptionItem label="商店事件">
                <pre className="max-w-full overflow-auto text-xs whitespace-pre-wrap">{JSON.stringify(n.store_event, null, 2)}</pre>
              </DescriptionItem>
            )}
            {n.payment && (
              <>
                <DescriptionItem label="渠道交易号">{n.payment.channel_txn_id}</DescriptionItem>
                <DescriptionItem label="支付金额">
                  <MoneyCell cents={n.payment.amount_cents} currency={n.payment.currency} />
                </DescriptionItem>
                <DescriptionItem label="支付时间">
                  <DateTimeCell value={n.payment.paid_at} />
                </DescriptionItem>
              </>
            )}
            {n.refund && (
              <>
                <DescriptionItem label="渠道退款状态">{n.refund.state}</DescriptionItem>
                <DescriptionItem label="渠道退款单号">{n.refund.channel_refund_id || "—"}</DescriptionItem>
                <DescriptionItem label="退款金额">
                  <MoneyCell cents={n.refund.amount_cents} />
                </DescriptionItem>
                <DescriptionItem label="退款原因">{n.refund.reason || "—"}</DescriptionItem>
              </>
            )}
          </DescriptionList>
        </CardContent>
      </Card>
    </div>
  );
}
