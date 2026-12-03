import { useQuery, useSuspenseQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { ArrowLeft } from "lucide-react";

import { billingOrderStatusMeta, billingSubscriptionStatusMeta, listBillingSubscriptionsMeta } from "@/api/meta.gen";
import { DataTable, type DataTableColumn, PagePager } from "@/components/data-table";
import { BoolCell, DateTimeCell, EnumCell, MoneyCell } from "@/components/data-table/cells";
import { BoolFilter, DateRangeFilter, EnumFilter, FilterBar, SearchInput } from "@/components/filters";
import { DescriptionItem, DescriptionList } from "@/components/overlay";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { toast } from "@/components/ui/toast";
import { enumOptions } from "@/lib/enum-options";
import { useCan } from "@/lib/session";

import { BillingPageHeader } from "../shared/guides";
import { ReclaimLogs } from "../shared/reclaim";
import {
  billingSubscriptionQuery,
  billingSubscriptionsQuery,
  type Subscription,
  type SubscriptionFilters,
  useSyncSubscription,
} from "../queries";

const columns: DataTableColumn<Subscription>[] = [
  {
    header: "订阅 ID",
    cell: ({ row }) => (
      <Link to="/billing/subscriptions/$id" params={{ id: row.original.id }} className="font-mono text-xs hover:underline">
        {row.original.id}
      </Link>
    ),
  },
  { header: "用户 ID", cell: ({ row }) => <span className="font-mono text-xs">{row.original.user_id}</span> },
  { header: "商品", cell: ({ row }) => row.original.product_code },
  { header: "渠道", cell: ({ row }) => row.original.channel },
  { header: "状态", cell: ({ row }) => <EnumCell value={row.original.status} labels={billingSubscriptionStatusMeta.labels} /> },
  { header: "自动续费", cell: ({ row }) => <BoolCell value={row.original.auto_renew} /> },
  { header: "当前周期结束", cell: ({ row }) => <DateTimeCell value={row.original.current_period_end} /> },
  { header: "最近同步", cell: ({ row }) => <DateTimeCell value={row.original.synced_at} /> },
];

export function SubscriptionListPage({
  filters,
  onChange,
}: {
  filters: SubscriptionFilters;
  onChange: (filters: SubscriptionFilters) => void;
}) {
  const { data, isLoading } = useQuery(billingSubscriptionsQuery(filters));
  const filter = (next: Omit<SubscriptionFilters, "page">) => onChange({ ...filters, ...next, page: undefined });
  return (
    <div className="flex flex-col gap-4">
      <BillingPageHeader page="subscriptions" />
      <FilterBar>
        <SearchInput value={filters.user_id} placeholder="用户 ID" onSearch={(user_id) => filter({ user_id })} />
        <SearchInput value={filters.channel} placeholder="渠道" onSearch={(channel) => filter({ channel })} />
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

export function SubscriptionDetailPage({ id }: { id: string }) {
  const { data: d } = useSuspenseQuery(billingSubscriptionQuery(id));
  const sub = d.subscription;
  const sync = useSyncSubscription();
  return (
    <div className="flex flex-col gap-4">
      <Link to="/billing/subscriptions" className="flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground">
        <ArrowLeft className="size-4" />
        订阅
      </Link>
      <Card>
        <CardHeader>
          <div className="flex items-center justify-between gap-4">
            <div>
              <CardTitle>{sub.product_code}</CardTitle>
              <CardDescription>
                {sub.channel} · {sub.channel_ref}
              </CardDescription>
            </div>
            {useCan("billing_order:operate") && (
              <Button
                variant="outline"
                disabled={sync.isPending}
                onClick={() => sync.mutate(id, { onSuccess: () => toast.add({ title: "已提交同步，稍后刷新查看结果" }) })}
              >
                同步订阅
              </Button>
            )}
          </div>
        </CardHeader>
        <CardContent>
          <DescriptionList>
            <DescriptionItem label="状态">
              <EnumCell value={sub.status} labels={billingSubscriptionStatusMeta.labels} />
            </DescriptionItem>
            <DescriptionItem label="用户 ID">{sub.user_id}</DescriptionItem>
            <DescriptionItem label="自动续费">
              <BoolCell value={sub.auto_renew} />
            </DescriptionItem>
            <DescriptionItem label="归属方式">{sub.ownership}</DescriptionItem>
            <DescriptionItem label="环境">{sub.sandbox ? "Sandbox（不计收入）" : "生产"}</DescriptionItem>
            <DescriptionItem label="当前交易号">{sub.current_transaction_id}</DescriptionItem>
            <DescriptionItem label="当前周期">
              <DateTimeCell value={sub.current_period_start} /> — <DateTimeCell value={sub.current_period_end} />
            </DescriptionItem>
            <DescriptionItem label="宽限期截止">
              <DateTimeCell value={sub.grace_until} />
            </DescriptionItem>
            <DescriptionItem label="下期商品">{sub.pending_product_code || "—"}</DescriptionItem>
            <DescriptionItem label="渠道订阅组">{sub.channel_group}</DescriptionItem>
            <DescriptionItem label="最近同步">
              <DateTimeCell value={sub.synced_at} />
            </DescriptionItem>
            <DescriptionItem label="下次同步">
              <DateTimeCell value={sub.next_sync_at} />
            </DescriptionItem>
            <DescriptionItem label="同步错误">{sub.sync_error || "—"}</DescriptionItem>
          </DescriptionList>
        </CardContent>
      </Card>
      <Card>
        <CardHeader>
          <CardTitle>交易订单</CardTitle>
        </CardHeader>
        <CardContent>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>订单号</TableHead>
                <TableHead>交易号</TableHead>
                <TableHead>类型</TableHead>
                <TableHead>金额</TableHead>
                <TableHead>周期</TableHead>
                <TableHead>状态</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {d.orders.map((o) => (
                <TableRow key={o.id}>
                  <TableCell>
                    <Link to="/billing/orders/$id" params={{ id: o.id }} className="font-mono text-xs hover:underline">
                      {o.number}
                    </Link>
                  </TableCell>
                  <TableCell>{o.channel_txn_id}</TableCell>
                  <TableCell>{o.kind}</TableCell>
                  <TableCell>
                    {o.amount_known ? (
                      <>
                        <MoneyCell cents={o.amount_cents} currency={o.currency} />
                      </>
                    ) : (
                      "渠道未提供"
                    )}
                  </TableCell>
                  <TableCell>
                    <DateTimeCell value={o.period_start} /> — <DateTimeCell value={o.period_end} />
                  </TableCell>
                  <TableCell>
                    <EnumCell value={o.status} labels={billingOrderStatusMeta.labels} />
                  </TableCell>
                </TableRow>
              ))}
              {d.orders.length === 0 && (
                <TableRow>
                  <TableCell colSpan={6}>没有关联订单</TableCell>
                </TableRow>
              )}
            </TableBody>
          </Table>
        </CardContent>
      </Card>
      <Card>
        <CardHeader>
          <CardTitle>发放计划与额度桶</CardTitle>
        </CardHeader>
        <CardContent className="space-y-3 text-sm">
          {d.allowances.map((a) => (
            <div key={a.id}>
              计划 {a.id} · {a.key} · 每 {a.per} 发放 {a.amount} · 已发 {a.issued} 期 · {a.suspended ? "已暂停" : "正常"}
            </div>
          ))}
          {d.buckets.map((b) => (
            <div key={b.id}>
              桶 {b.id} · {b.key} · 发放 {b.granted} · 剩余 {b.remaining} · 到期 <DateTimeCell value={b.expires_at} />
              {b.frozen_at ? " · 已冻结" : ""}
              {b.revoked_at ? " · 已收回" : ""}
            </div>
          ))}
          {d.allowances.length + d.buckets.length === 0 && <span className="text-muted-foreground">没有额度数据</span>}
        </CardContent>
      </Card>
      <Card>
        <CardHeader>
          <CardTitle>通知与待处理</CardTitle>
        </CardHeader>
        <CardContent className="space-y-3 text-sm">
          {d.revocations.map((r) => (
            <div key={r.id}>
              家庭共享撤销 ·{" "}
              <Link to="/billing/orders/$id" params={{ id: r.order_id }} className="hover:underline">
                {r.transaction_id}
              </Link>{" "}
              · 生效 <DateTimeCell value={r.revoked_at} />
            </div>
          ))}
          {d.notifications.map((n) => (
            <div key={n.id}>
              <Link to="/billing/notifications/$id" params={{ id: n.id }} className="hover:underline">
                {n.notification_type || n.notification_id}
              </Link>{" "}
              · {n.status} · {n.transaction_id || "—"}
            </div>
          ))}
          {d.issues.map((issue) => (
            <div key={issue.id}>
              {issue.kind} · {issue.status}：{issue.detail}
            </div>
          ))}
          {d.revocations.length + d.notifications.length + d.issues.length === 0 && (
            <span className="text-muted-foreground">没有撤销、通知或待处理</span>
          )}
        </CardContent>
      </Card>
      <ReclaimLogs logs={d.reclaim_logs} title="收回与恢复记录" />
    </div>
  );
}
