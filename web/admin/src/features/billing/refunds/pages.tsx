import { useQuery, useSuspenseQuery } from "@tanstack/react-query";
import { ArrowLeft, CircleAlert } from "lucide-react";

import { GuardedLink } from "@/components/guarded-link";
import { billingRefundInitiatorMeta, billingRefundStatusMeta, listBillingRefundsMeta } from "@/api/meta.gen";
import { DataTable, type DataTableColumn, PagePager } from "@/components/data-table";
import { DateTimeCell, EnumCell, MoneyCell } from "@/components/data-table/cells";
import { DateRangeFilter, EnumFilter, FilterBar, SortSelect, TextFilter } from "@/components/filters";
import { InfoTip, TitleWithTip } from "@/components/info-tip";
import { DescriptionItem, DescriptionList } from "@/components/overlay";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { toast } from "@/components/ui/toast";
import { enumOptions } from "@/lib/enum-options";
import { useCan } from "@/lib/session";

import { billingRefundQuery, billingRefundsQuery, type Refund, type RefundFilters, useSyncRefund } from "../queries";
import { ChannelFilter, UserRef, useChannelTitle } from "../shared/display";
import { BillingPageHeader } from "../shared/guides";
import { ChangesCard } from "../shared/membership";

const refundTips = {
  status:
    "处理中：已提交给支付渠道，等渠道结果。已退款：钱已退回用户。已失败：渠道拒绝了退款，看失败原因处理。异常：渠道退款出了问题（如用户的银行卡已注销），要到渠道的商户平台人工处理。已反转：渠道撤销了这笔退款，钱没有退成，这部分金额重新可退。",
  initiator:
    "员工：在后台手动发起。系统：自动发起（如用户付款时已不满足购买条件、重复付款）。渠道：用户直接向渠道申请（如向 Apple 申请退款）。",
  sync: "向支付渠道查询这笔退款的最新结果。系统也会定时自动查询。",
};

const columns: DataTableColumn<Refund>[] = [
  {
    header: "退款单号",
    cell: ({ row }) => (
      <GuardedLink to="/billing/refunds/$id" params={{ id: row.original.id }} className="font-mono text-xs hover:underline">
        {row.original.number}
      </GuardedLink>
    ),
  },
  {
    header: "订单",
    cell: ({ row }) => (
      <GuardedLink to="/billing/orders/$id" params={{ id: row.original.order_id }} className="whitespace-nowrap hover:underline">
        查看订单
      </GuardedLink>
    ),
  },
  { header: "用户 ID", cell: ({ row }) => <UserRef id={row.original.user_id} /> },
  {
    header: "金额",
    cell: ({ row }) =>
      row.original.amount_known ? (
        <MoneyCell cents={row.original.amount_cents} currency={row.original.currency} />
      ) : (
        <span className="whitespace-nowrap text-muted-foreground">渠道未提供</span>
      ),
  },
  {
    id: "status",
    header: () => <TitleWithTip tip={refundTips.status}>状态</TitleWithTip>,
    cell: ({ row }) => <EnumCell value={row.original.status} labels={billingRefundStatusMeta.labels} />,
  },
  {
    id: "initiator",
    header: () => <TitleWithTip tip={refundTips.initiator}>发起方</TitleWithTip>,
    cell: ({ row }) => <EnumCell value={row.original.initiator} labels={billingRefundInitiatorMeta.labels} />,
  },
  { header: "发起时间", cell: ({ row }) => <DateTimeCell value={row.original.created_at} /> },
];

export function RefundListPage({ filters, onChange }: { filters: RefundFilters; onChange: (filters: RefundFilters) => void }) {
  const { data, isLoading } = useQuery(billingRefundsQuery(filters));
  const filter = (next: Omit<RefundFilters, "page">) => onChange({ ...filters, ...next, page: undefined });
  return (
    <div className="flex flex-col gap-4">
      <BillingPageHeader page="refunds" />
      <FilterBar>
        <TextFilter id="refunds-user_id" label="用户 ID" value={filters.user_id} onChange={(user_id) => filter({ user_id })} />
        <TextFilter id="refunds-order_id" label="订单 ID" value={filters.order_id} onChange={(order_id) => filter({ order_id })} />
        <ChannelFilter value={filters.channel} onChange={(channel) => filter({ channel })} />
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

const bannerText: Record<string, string> = {
  pending: "已提交给支付渠道，正在等渠道的结果。商户在渠道的余额不足时会一直停在这里，补足余额后系统自动重试。",
  failed: "渠道拒绝了这笔退款，没有退钱，也没有收回用户的会员时长。查看下面的失败原因，到渠道商户后台处理，或在订单里重新发起退款。",
  abnormal: "渠道退款异常（如用户的银行卡已注销），需要到渠道的商户平台人工处理，处理后这里会自动更新。",
  reversed: "渠道撤销了这笔退款，钱没有退给用户，这部分金额在订单里重新可退。",
};

function RefundBanner({ r }: { r: Refund }) {
  const t = bannerText[r.status];
  if (!t) return null;
  const warn = r.status === "failed" || r.status === "abnormal";
  return (
    <Alert className={warn ? "border-amber-300 bg-amber-50 text-amber-900" : undefined}>
      <CircleAlert />
      <AlertDescription className={warn ? "text-amber-900" : undefined}>{t}</AlertDescription>
    </Alert>
  );
}

export function RefundDetailPage({ id }: { id: string }) {
  const { data: d } = useSuspenseQuery(billingRefundQuery(id));
  const r = d.refund;
  const sync = useSyncRefund();
  const channelTitle = useChannelTitle();
  const canSync = useCan("billing_refund:write") && (r.status === "pending" || r.status === "abnormal");
  return (
    <div className="flex flex-col gap-4">
      <GuardedLink to="/billing/refunds" className="flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground">
        <ArrowLeft className="size-4" />
        退款
      </GuardedLink>
      <RefundBanner r={r} />
      <Card>
        <CardHeader>
          <div className="flex items-center justify-between gap-4">
            <div>
              <CardTitle className="font-mono">{r.number}</CardTitle>
              <CardDescription>{channelTitle(r.channel)}</CardDescription>
            </div>
            {canSync && (
              <span className="inline-flex items-center gap-1.5">
                <Button
                  variant="outline"
                  disabled={sync.isPending}
                  onClick={() => sync.mutate(id, { onSuccess: () => toast.add({ title: "已提交同步，稍后刷新查看结果" }) })}
                >
                  同步退款
                </Button>
                <InfoTip label="同步退款的说明">{refundTips.sync}</InfoTip>
              </span>
            )}
          </div>
        </CardHeader>
        <CardContent>
          <DescriptionList>
            <DescriptionItem label={<TitleWithTip tip={refundTips.status}>状态</TitleWithTip>}>
              <EnumCell value={r.status} labels={billingRefundStatusMeta.labels} />
            </DescriptionItem>
            <DescriptionItem label="订单">
              <GuardedLink to="/billing/orders/$id" params={{ id: r.order_id }} className="hover:underline">
                查看订单
              </GuardedLink>
            </DescriptionItem>
            <DescriptionItem label="用户 ID">
              <UserRef id={r.user_id} />
            </DescriptionItem>
            <DescriptionItem label="金额">
              {r.amount_known ? <MoneyCell cents={r.amount_cents} currency={r.currency} /> : "渠道未提供"}
            </DescriptionItem>
            <DescriptionItem label={<TitleWithTip tip={refundTips.initiator}>发起方</TitleWithTip>}>
              <EnumCell value={r.initiator} labels={billingRefundInitiatorMeta.labels} />
            </DescriptionItem>
            <DescriptionItem label={<TitleWithTip tip="发给支付渠道，用户在退款通知里能看到。">退款原因</TitleWithTip>}>
              {r.reason || "—"}
            </DescriptionItem>
            <DescriptionItem label={<TitleWithTip tip="只在后台显示，不发给渠道和用户。">内部说明</TitleWithTip>}>
              {r.note || "—"}
            </DescriptionItem>
            <DescriptionItem label={<TitleWithTip tip="支付渠道那边这笔退款的编号，到渠道商户后台查询时用。">渠道退款单号</TitleWithTip>}>
              <span className="font-mono text-xs">{r.channel_refund_id || "—"}</span>
            </DescriptionItem>
            {r.failure && <DescriptionItem label="失败或异常原因">{r.failure}</DescriptionItem>}
            {r.revokes_access && <DescriptionItem label="会员">渠道要求立即收回这笔订单的会员时长</DescriptionItem>}
            <DescriptionItem label="发起时间">
              <DateTimeCell value={r.created_at} />
            </DescriptionItem>
            {r.succeeded_at && (
              <DescriptionItem label="退款成功时间">
                <DateTimeCell value={r.succeeded_at} />
              </DescriptionItem>
            )}
            {r.reversed_at && (
              <DescriptionItem label="反转时间">
                <DateTimeCell value={r.reversed_at} />
              </DescriptionItem>
            )}
          </DescriptionList>
        </CardContent>
      </Card>
      <ChangesCard
        changes={d.changes}
        title="这笔退款收回了什么"
        showCause={false}
        empty={
          r.status === "succeeded"
            ? "这笔退款没有收回会员时长：部分退款只退钱，订阅的退款以 Apple 的状态为准"
            : "全额退款成功后，收回的会员时长会列在这里"
        }
      />
    </div>
  );
}
