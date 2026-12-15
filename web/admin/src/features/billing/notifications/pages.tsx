import { useQuery, useSuspenseQuery } from "@tanstack/react-query";
import { ArrowLeft } from "lucide-react";
import { useState } from "react";

import { GuardedLink } from "@/components/guarded-link";
import { billingChannelRefundStateMeta, billingNotificationStatusMeta, listBillingNotificationsMeta } from "@/api/meta.gen";
import { DataTable, type DataTableColumn, PagePager } from "@/components/data-table";
import { DateTimeCell, EnumCell, MoneyCell } from "@/components/data-table/cells";
import { BoolFilter, EnumFilter, FilterBar, TextFilter } from "@/components/filters";
import { InfoTip, TitleWithTip } from "@/components/info-tip";
import { DescriptionItem, DescriptionList } from "@/components/overlay";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { toast } from "@/components/ui/toast";
import { enumOptions } from "@/lib/enum-options";
import { useCan } from "@/lib/session";

import {
  billingNotificationQuery,
  billingNotificationsQuery,
  type Notification,
  type NotificationFilters,
  useRetryNotification,
} from "../queries";
import { ChannelFilter, useChannelTitle } from "../shared/display";
import { BillingPageHeader } from "../shared/guides";

const notificationTips = {
  status:
    "待处理：已收到，系统正在处理。已完成：已据此更新订单、退款或订阅。已失败：没能对上订单（如金额不符、找不到订单），需要人工核对，同时会在待处理里记一条。待认领：Apple 的消息比用户在 App 里提交购买还早到，用户提交后自动处理，一般不用管。",
  retry: "让系统再处理一次这条消息。适用于已失败、或超过一小时还没处理完的消息；处理过的不会重复发放。",
  raw: "Apple 发来的原始内容，供技术人员排查问题时查看。",
};

// Apple 通知类型的白话说法；其它渠道没有类型，不认识的原样显示。
const appleTypes: Record<string, string> = {
  SUBSCRIBED: "新订阅",
  DID_RENEW: "续费成功",
  DID_FAIL_TO_RENEW: "续费扣款失败",
  DID_CHANGE_RENEWAL_STATUS: "开关自动续费",
  DID_CHANGE_RENEWAL_PREF: "更换下期级别",
  EXPIRED: "订阅到期",
  GRACE_PERIOD_EXPIRED: "宽限期结束",
  REFUND: "退款",
  REFUND_DECLINED: "退款申请被拒",
  REFUND_REVERSED: "退款被撤销",
  REVOKE: "家庭共享撤销",
  CONSUMPTION_REQUEST: "Apple 询问使用情况",
  OFFER_REDEEMED: "兑换优惠",
  PRICE_INCREASE: "涨价通知",
  RENEWAL_EXTENDED: "订阅延期",
  RENEWAL_EXTENSION: "批量延期",
  ONE_TIME_CHARGE: "一次性购买",
  EXTERNAL_PURCHASE_TOKEN: "外部购买",
  TEST: "测试通知",
};

function notificationTypeText(type: string | undefined): string {
  if (!type) return "—";
  return appleTypes[type] ?? type;
}

function OrderNumberLink({ number }: { number?: string }) {
  if (!number) return "—";
  return (
    <GuardedLink to="/billing/orders" search={{ order_number: number }} className="font-mono text-xs hover:underline">
      {number}
    </GuardedLink>
  );
}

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
  const channelTitle = useChannelTitle();
  const columns: DataTableColumn<Notification>[] = [
    {
      header: "接收时间",
      cell: ({ row }) => (
        <GuardedLink to="/billing/notifications/$id" params={{ id: row.original.id }} className="whitespace-nowrap hover:underline">
          <DateTimeCell value={row.original.received_at} />
        </GuardedLink>
      ),
    },
    { header: "渠道", cell: ({ row }) => <span className="whitespace-nowrap">{channelTitle(row.original.channel)}</span> },
    { header: "内容", cell: ({ row }) => notificationTypeText(row.original.notification_type) },
    { header: "订单号", cell: ({ row }) => <OrderNumberLink number={row.original.order_number} /> },
    { header: "退款单号", cell: ({ row }) => <span className="font-mono text-xs">{row.original.refund_number || "—"}</span> },
    {
      id: "status",
      header: () => <TitleWithTip tip={notificationTips.status}>状态</TitleWithTip>,
      cell: ({ row }) => <EnumCell value={row.original.status} labels={billingNotificationStatusMeta.labels} />,
    },
    { header: "失败原因", cell: ({ row }) => row.original.error || "—" },
  ];
  if (canOperate)
    columns.push({
      id: "actions",
      header: () => <TitleWithTip tip={notificationTips.retry}>操作</TitleWithTip>,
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
        <ChannelFilter value={filters.channel} onChange={(channel) => filter({ channel })} />
        <TextFilter
          id="notifications-order_number"
          label="订单号"
          placeholder="完整订单号"
          value={filters.order_number}
          onChange={(order_number) => filter({ order_number })}
        />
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
  const channelTitle = useChannelTitle();
  const canRetry =
    useCan("billing_order:operate") &&
    (n.status === "failed" || (n.status === "pending" && now - new Date(n.received_at).getTime() >= 3600000));
  return (
    <div className="flex flex-col gap-4">
      <GuardedLink to="/billing/notifications" className="flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground">
        <ArrowLeft className="size-4" />
        渠道通知
      </GuardedLink>
      <Card>
        <CardHeader>
          <div className="flex items-center justify-between gap-4">
            <div>
              <CardTitle>
                {channelTitle(n.channel)} · {notificationTypeText(n.notification_type)}
              </CardTitle>
              <CardDescription>
                <DateTimeCell value={n.received_at} /> 收到
              </CardDescription>
            </div>
            {canRetry && (
              <span className="inline-flex items-center gap-1.5">
                <RetryButton id={id} />
                <InfoTip label="重试的说明">{notificationTips.retry}</InfoTip>
              </span>
            )}
          </div>
        </CardHeader>
        <CardContent>
          <DescriptionList>
            <DescriptionItem label={<TitleWithTip tip={notificationTips.status}>状态</TitleWithTip>}>
              <EnumCell value={n.status} labels={billingNotificationStatusMeta.labels} />
            </DescriptionItem>
            {n.error && <DescriptionItem label="失败原因">{n.error}</DescriptionItem>}
            <DescriptionItem label="订单号">
              <OrderNumberLink number={n.order_number} />
            </DescriptionItem>
            <DescriptionItem label="退款单号">{n.refund_number || "—"}</DescriptionItem>
            {n.transaction_id && <DescriptionItem label="Apple 交易号">{n.transaction_id}</DescriptionItem>}
            {n.original_transaction_id && (
              <DescriptionItem
                label={<TitleWithTip tip="这个订阅在 Apple 那边的编号，同一个订阅的所有续费都相同。">Apple 订阅编号</TitleWithTip>}
              >
                {n.original_transaction_id}
              </DescriptionItem>
            )}
            <DescriptionItem label="处理完成时间">
              <DateTimeCell value={n.processed_at} />
            </DescriptionItem>
            {n.payment && (
              <>
                <DescriptionItem label="渠道交易号">{n.payment.channel_txn_id}</DescriptionItem>
                <DescriptionItem label="付款金额">
                  <MoneyCell cents={n.payment.amount_cents} currency={n.payment.currency} />
                </DescriptionItem>
                <DescriptionItem label="付款时间">
                  <DateTimeCell value={n.payment.paid_at} />
                </DescriptionItem>
              </>
            )}
            {n.refund && (
              <>
                <DescriptionItem label="渠道退款结果">
                  <EnumCell value={n.refund.state} labels={billingChannelRefundStateMeta.labels} />
                </DescriptionItem>
                <DescriptionItem label="渠道退款单号">{n.refund.channel_refund_id || "—"}</DescriptionItem>
                <DescriptionItem label="退款金额">
                  <MoneyCell cents={n.refund.amount_cents} />
                </DescriptionItem>
                <DescriptionItem label="渠道给的原因">{n.refund.reason || "—"}</DescriptionItem>
              </>
            )}
            <DescriptionItem label="渠道消息编号">
              <span className="font-mono text-xs">{n.notification_id}</span>
            </DescriptionItem>
          </DescriptionList>
          {n.store_event && (
            <details className="mt-4 text-sm">
              <summary className="cursor-pointer text-muted-foreground">
                <TitleWithTip tip={notificationTips.raw}>原始内容</TitleWithTip>
              </summary>
              <pre className="mt-2 max-w-full overflow-auto text-xs whitespace-pre-wrap">{JSON.stringify(n.store_event, null, 2)}</pre>
            </details>
          )}
        </CardContent>
      </Card>
    </div>
  );
}
