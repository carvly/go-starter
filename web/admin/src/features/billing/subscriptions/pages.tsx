import { useQuery, useSuspenseQuery } from "@tanstack/react-query";
import { ArrowLeft, CircleAlert } from "lucide-react";

import {
  billingOrderKindMeta,
  billingOrderStatusMeta,
  billingOwnershipMeta,
  billingSubscriptionStatusMeta,
  listBillingSubscriptionsMeta,
} from "@/api/meta.gen";
import { GuardedLink } from "@/components/guarded-link";
import { DataTable, type DataTableColumn, PagePager } from "@/components/data-table";
import { BoolCell, DateTimeCell, EnumCell, MoneyCell } from "@/components/data-table/cells";
import { BoolFilter, DateRangeFilter, EnumFilter, FilterBar, SearchInput } from "@/components/filters";
import { InfoTip, TitleWithTip } from "@/components/info-tip";
import { DescriptionItem, DescriptionList } from "@/components/overlay";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { toast } from "@/components/ui/toast";
import { enumOptions } from "@/lib/enum-options";
import { useCan } from "@/lib/session";

import {
  billingSubscriptionQuery,
  billingSubscriptionsQuery,
  type Subscription,
  type SubscriptionFilters,
  useSyncSubscription,
} from "../queries";
import { ChannelFilter, ProductRef, RelatedIssues, UserRef, useChannelTitle } from "../shared/display";
import { QuotaCard, SegmentsCard } from "../shared/grants";
import { BillingPageHeader } from "../shared/guides";
import { ReclaimLogs } from "../shared/reclaim";

const subscriptionTips = {
  status:
    "有效：正常使用中。宽限期：自动扣款失败，Apple 还在重试，用户照常使用。账单重试：宽限期过了仍没扣成功，暂停发放每期额度，扣款成功后恢复。已到期：用户取消续费后已付费的时间用完了，或一直没扣款成功。已撤销：Apple 退款或撤销了这个订阅。",
  autoRenew: "关闭表示用户已在 App Store 取消续费，已付费的时间照常使用到当前周期结束。",
  ownership: "本人购买：用户自己付费。家庭共享：家人通过 Apple 家庭共享得到的，没有付费记录，不能退款。",
  channelRef: "这个订阅在 Apple 那边的编号（原始交易号），联系 Apple 或在 App Store Connect 查询时用。",
  group: "App Store 的订阅组：同一组里用户同时只能订一个，换档、升降级都在组内完成。",
  pending: "用户已在 App Store 换了档位，从下个周期开始生效。",
  sync: "立即向 Apple 查询这个订阅的最新状态和交易。系统会定期自动核对，怀疑状态不对时再手动点。",
};

function subscriptionColumns(channelTitle: (name: string) => string): DataTableColumn<Subscription>[] {
  return [
    {
      header: "商品",
      cell: ({ row }) => (
        <GuardedLink to="/billing/subscriptions/$id" params={{ id: row.original.id }} className="hover:underline">
          {row.original.product_code}
        </GuardedLink>
      ),
    },
    { header: "用户 ID", cell: ({ row }) => <UserRef id={row.original.user_id} /> },
    { header: "渠道", cell: ({ row }) => <span className="whitespace-nowrap">{channelTitle(row.original.channel)}</span> },
    {
      id: "status",
      header: () => <TitleWithTip tip={subscriptionTips.status}>状态</TitleWithTip>,
      cell: ({ row }) => <EnumCell value={row.original.status} labels={billingSubscriptionStatusMeta.labels} />,
    },
    {
      id: "auto_renew",
      header: () => <TitleWithTip tip={subscriptionTips.autoRenew}>自动续费</TitleWithTip>,
      cell: ({ row }) => <BoolCell value={row.original.auto_renew} />,
    },
    { header: "当前周期结束", cell: ({ row }) => <DateTimeCell value={row.original.current_period_end} /> },
    { header: "最近核对", cell: ({ row }) => <DateTimeCell value={row.original.synced_at} /> },
  ];
}

export function SubscriptionListPage({
  filters,
  onChange,
}: {
  filters: SubscriptionFilters;
  onChange: (filters: SubscriptionFilters) => void;
}) {
  const { data, isLoading } = useQuery(billingSubscriptionsQuery(filters));
  const columns = subscriptionColumns(useChannelTitle());
  const filter = (next: Omit<SubscriptionFilters, "page">) => onChange({ ...filters, ...next, page: undefined });
  return (
    <div className="flex flex-col gap-4">
      <BillingPageHeader page="subscriptions" />
      <FilterBar>
        <SearchInput value={filters.user_id} placeholder="用户 ID" onSearch={(user_id) => filter({ user_id })} />
        <ChannelFilter value={filters.channel} onChange={(channel) => filter({ channel })} />
        <EnumFilter
          label="状态"
          options={enumOptions(billingSubscriptionStatusMeta)}
          value={filters.status}
          onChange={(status) => filter({ status })}
        />
        <BoolFilter label="自动续费" value={filters.auto_renew} onChange={(auto_renew) => filter({ auto_renew })} />
        <DateRangeFilter
          id="subscriptions-expires"
          label="当前周期结束"
          value={{ from: filters.expires_at_from, to: filters.expires_at_to }}
          onChange={(r) => filter({ expires_at_from: r.from, expires_at_to: r.to })}
        />
      </FilterBar>
      <DataTable columns={columns} data={data?.items} loading={isLoading} getRowId={(v) => v.id} empty="没有符合条件的订阅" />
      <PagePager
        page={filters.page ?? 1}
        size={listBillingSubscriptionsMeta.pageSize}
        total={data?.total}
        totalCapped={data?.total_capped}
        onChange={(page) => onChange({ ...filters, page })}
      />
    </div>
  );
}

function SubscriptionBanner({ sub }: { sub: Subscription }) {
  const notes: string[] = [];
  if (sub.sandbox) notes.push("这是测试环境（沙盒）的订阅，没有真实扣款，不计收入。");
  if (sub.status === "grace") notes.push("自动扣款失败，Apple 正在重试；宽限期内用户照常使用。");
  if (sub.status === "on_hold") notes.push("自动扣款一直没成功，已暂停发放每期额度；用户在 App Store 更新付款方式、扣款成功后自动恢复。");
  if (sub.status === "active" && !sub.auto_renew) notes.push("用户已取消续费，已付费的时间照常使用到当前周期结束。");
  if (notes.length === 0 && !sub.sync_error) return null;
  return (
    <>
      {notes.length > 0 && (
        <Alert>
          <CircleAlert />
          <AlertDescription>
            {notes.map((n) => (
              <p key={n}>{n}</p>
            ))}
          </AlertDescription>
        </Alert>
      )}
      {sub.sync_error && (
        <Alert className="border-amber-300 bg-amber-50 text-amber-900">
          <CircleAlert />
          <AlertDescription className="text-amber-900">
            最近一次向 Apple 核对失败：{sub.sync_error}。系统会自动重试；超过 24 小时仍失败会进入待处理，也可以点“同步订阅”立即再试。
          </AlertDescription>
        </Alert>
      )}
    </>
  );
}

const ownershipLabels: Record<string, string> = billingOwnershipMeta.labels;

export function SubscriptionDetailPage({ id }: { id: string }) {
  const { data: d } = useSuspenseQuery(billingSubscriptionQuery(id));
  const sub = d.subscription;
  const sync = useSyncSubscription();
  const channelTitle = useChannelTitle();
  const canOperate = useCan("billing_order:operate");
  return (
    <div className="flex flex-col gap-4">
      <GuardedLink to="/billing/subscriptions" className="flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground">
        <ArrowLeft className="size-4" />
        订阅
      </GuardedLink>
      <SubscriptionBanner sub={sub} />
      <Card>
        <CardHeader>
          <div className="flex items-center justify-between gap-4">
            <div>
              <CardTitle>
                <ProductRef id={sub.product_id} code={sub.product_code} />
              </CardTitle>
              <CardDescription>{channelTitle(sub.channel)}</CardDescription>
            </div>
            {canOperate && (
              <span className="inline-flex items-center gap-1.5">
                <Button
                  variant="outline"
                  disabled={sync.isPending}
                  onClick={() => sync.mutate(id, { onSuccess: () => toast.add({ title: "已提交同步，稍后刷新查看结果" }) })}
                >
                  同步订阅
                </Button>
                <InfoTip label="同步订阅的说明">{subscriptionTips.sync}</InfoTip>
              </span>
            )}
          </div>
        </CardHeader>
        <CardContent>
          <DescriptionList>
            <DescriptionItem label={<TitleWithTip tip={subscriptionTips.status}>状态</TitleWithTip>}>
              <EnumCell value={sub.status} labels={billingSubscriptionStatusMeta.labels} />
            </DescriptionItem>
            <DescriptionItem label="用户 ID">
              <UserRef id={sub.user_id} />
            </DescriptionItem>
            <DescriptionItem label={<TitleWithTip tip={subscriptionTips.autoRenew}>自动续费</TitleWithTip>}>
              <BoolCell value={sub.auto_renew} />
            </DescriptionItem>
            <DescriptionItem label={<TitleWithTip tip={subscriptionTips.ownership}>归属方式</TitleWithTip>}>
              {ownershipLabels[sub.ownership] ?? sub.ownership}
            </DescriptionItem>
            <DescriptionItem label="当前周期">
              <DateTimeCell value={sub.current_period_start} /> 至 <DateTimeCell value={sub.current_period_end} />
            </DescriptionItem>
            {sub.grace_until && (
              <DescriptionItem label="宽限期截止">
                <DateTimeCell value={sub.grace_until} />
              </DescriptionItem>
            )}
            {sub.pending_product_code && (
              <DescriptionItem label={<TitleWithTip tip={subscriptionTips.pending}>下期商品</TitleWithTip>}>
                {sub.pending_product_code}
              </DescriptionItem>
            )}
            {sub.ended_at && (
              <DescriptionItem label="结束时间">
                <DateTimeCell value={sub.ended_at} />
              </DescriptionItem>
            )}
            <DescriptionItem label={<TitleWithTip tip={subscriptionTips.channelRef}>Apple 订阅编号</TitleWithTip>}>
              <span className="font-mono text-xs">{sub.channel_ref}</span>
            </DescriptionItem>
            <DescriptionItem label={<TitleWithTip tip={subscriptionTips.group}>订阅组</TitleWithTip>}>
              {sub.channel_group || "—"}
            </DescriptionItem>
            <DescriptionItem label="最近核对">
              <DateTimeCell value={sub.synced_at} />
            </DescriptionItem>
            <DescriptionItem label="下次自动核对">
              {sub.next_sync_at ? <DateTimeCell value={sub.next_sync_at} /> : "不再自动核对"}
            </DescriptionItem>
          </DescriptionList>
        </CardContent>
      </Card>
      <Card>
        <CardHeader>
          <CardTitle>每期的订单</CardTitle>
          <CardDescription>首次购买和每次自动续费各是一笔订单。</CardDescription>
        </CardHeader>
        <CardContent>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>订单号</TableHead>
                <TableHead>类型</TableHead>
                <TableHead>
                  <TitleWithTip tip="用户实际付的钱。Apple 有时不告诉我们实付金额，这时显示“渠道未提供”，不代表免费。">实付</TitleWithTip>
                </TableHead>
                <TableHead>这一期的时间</TableHead>
                <TableHead>状态</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {d.orders.map((o) => (
                <TableRow key={o.id}>
                  <TableCell>
                    <GuardedLink to="/billing/orders/$id" params={{ id: o.id }} className="font-mono text-xs hover:underline">
                      {o.number}
                    </GuardedLink>
                  </TableCell>
                  <TableCell>
                    <EnumCell value={o.kind} labels={billingOrderKindMeta.labels} />
                  </TableCell>
                  <TableCell>{o.amount_known ? <MoneyCell cents={o.amount_cents} currency={o.currency} /> : "渠道未提供"}</TableCell>
                  <TableCell>
                    <DateTimeCell value={o.period_start} /> 至 <DateTimeCell value={o.period_end} />
                  </TableCell>
                  <TableCell>
                    <EnumCell value={o.status} labels={billingOrderStatusMeta.labels} />
                  </TableCell>
                </TableRow>
              ))}
              {d.orders.length === 0 && (
                <TableRow>
                  <TableCell colSpan={5} className="text-muted-foreground">
                    还没有订单
                  </TableCell>
                </TableRow>
              )}
            </TableBody>
          </Table>
        </CardContent>
      </Card>
      <SegmentsCard segments={d.segments} />
      <QuotaCard allowances={d.allowances} buckets={d.buckets} />
      {d.revocations.length > 0 && (
        <Card>
          <CardHeader>
            <CardTitle>
              <TitleWithTip tip="家庭组的组织者停止共享，或家人退出家庭组后，Apple 撤销了家人的这个订阅。没有退款，只结束权益。">
                家庭共享撤销
              </TitleWithTip>
            </CardTitle>
          </CardHeader>
          <CardContent className="space-y-2 text-sm">
            {d.revocations.map((r) => (
              <div key={r.id}>
                <GuardedLink to="/billing/orders/$id" params={{ id: r.order_id }} className="hover:underline">
                  查看被撤销的订单
                </GuardedLink>
                ，<DateTimeCell value={r.revoked_at} /> 起生效
              </div>
            ))}
          </CardContent>
        </Card>
      )}
      <Card>
        <CardHeader>
          <CardTitle>待处理与渠道通知</CardTitle>
        </CardHeader>
        <CardContent>
          <RelatedIssues issues={d.issues} notifications={d.notifications} />
        </CardContent>
      </Card>
      {d.reclaim_logs.length > 0 && <ReclaimLogs logs={d.reclaim_logs} title="收回与恢复记录" />}
    </div>
  );
}
