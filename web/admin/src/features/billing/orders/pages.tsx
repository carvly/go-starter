import { useQuery, useSuspenseQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { ArrowLeft, CircleAlert } from "lucide-react";
import { useRef } from "react";

import {
  billingOrderKindMeta,
  billingOrderOriginMeta,
  billingOrderStatusMeta,
  billingRefundCreateRequestMeta,
  billingRefundStatusMeta,
  listBillingOrdersMeta,
  userSessionClientMeta,
} from "@/api/meta.gen";
import { DataTable, type DataTableColumn, PagePager } from "@/components/data-table";
import { DateTimeCell, EnumCell, MoneyCell } from "@/components/data-table/cells";
import { DateRangeFilter, EnumFilter, FilterBar, SearchInput, SortSelect } from "@/components/filters";
import { useAppForm } from "@/components/form";
import { InfoTip, TitleWithTip } from "@/components/info-tip";
import { DescriptionItem, DescriptionList, FormDialog, useDialog } from "@/components/overlay";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { toast } from "@/components/ui/toast";
import { enumOptions } from "@/lib/enum-options";
import { useCan } from "@/lib/session";

import { billingOrderQuery, billingOrdersQuery, type Order, type OrderFilters, useCreateRefund, useSyncOrder } from "../queries";
import { ChannelFilter, paymentSceneText, ProductRef, RelatedIssues, UserRef, useChannelTitle } from "../shared/display";
import { QuotaCard, SegmentsCard } from "../shared/grants";
import { BillingPageHeader } from "../shared/guides";
import { ReclaimLogs } from "../shared/reclaim";

const orderTips = {
  kind: "购买：用户下单购买；升级：月卡补差价换到更高档位；续费：订阅到期后渠道自动扣款产生的订单。",
  amount: "用户实际付的钱。Apple 等渠道有时不告诉我们实付金额，这时显示“渠道未提供”，不代表免费。",
  origin: "客户端：用户在 App 或网页里下的单；渠道补录：用户直接在渠道（如 App Store）完成的交易，系统收到渠道消息后自动补的订单。",
  txn: "支付渠道那边这笔付款的编号，到渠道商户后台查账、退款时用它搜索。",
  sync: "向支付渠道重新查询这笔订单的付款状态。用户说已付款但这里还显示待支付时用。",
  sandbox: "测试环境（沙盒）产生的订单，没有真实扣款，不计收入。",
};

function orderColumns(channelTitle: (name: string) => string): DataTableColumn<Order>[] {
  return [
    {
      header: "订单号",
      cell: ({ row }) => (
        <Link to="/billing/orders/$id" params={{ id: row.original.id }} className="font-mono text-xs hover:underline">
          {row.original.number}
        </Link>
      ),
    },
    { header: "用户 ID", cell: ({ row }) => <UserRef id={row.original.user_id} /> },
    { header: "商品", cell: ({ row }) => <ProductRef id={row.original.product_id} code={row.original.product_code} /> },
    {
      id: "kind",
      header: () => <TitleWithTip tip={orderTips.kind}>类型</TitleWithTip>,
      cell: ({ row }) => <EnumCell value={row.original.kind} labels={billingOrderKindMeta.labels} />,
    },
    { header: "渠道", cell: ({ row }) => <span className="whitespace-nowrap">{channelTitle(row.original.channel)}</span> },
    {
      id: "amount",
      header: () => <TitleWithTip tip={orderTips.amount}>实付</TitleWithTip>,
      cell: ({ row }) =>
        row.original.amount_known ? (
          <MoneyCell cents={row.original.amount_cents} currency={row.original.currency} />
        ) : (
          <span className="whitespace-nowrap text-muted-foreground">渠道未提供</span>
        ),
    },
    { header: "状态", cell: ({ row }) => <EnumCell value={row.original.status} labels={billingOrderStatusMeta.labels} /> },
    { header: "创建时间", cell: ({ row }) => <DateTimeCell value={row.original.created_at} /> },
  ];
}

export function OrderListPage({ filters, onChange }: { filters: OrderFilters; onChange: (filters: OrderFilters) => void }) {
  const { data, isLoading } = useQuery(billingOrdersQuery(filters));
  const columns = orderColumns(useChannelTitle());
  const filter = (next: Omit<OrderFilters, "page">) => onChange({ ...filters, ...next, page: undefined });
  return (
    <div className="flex flex-col gap-4">
      <BillingPageHeader page="orders" />
      <FilterBar>
        <SearchInput value={filters.order_number} placeholder="完整订单号" onSearch={(order_number) => filter({ order_number })} />
        <SearchInput value={filters.user_id} placeholder="用户 ID" onSearch={(user_id) => filter({ user_id })} />
        <SearchInput
          value={filters.channel_txn_id}
          placeholder="完整渠道交易号"
          onSearch={(channel_txn_id) => filter({ channel_txn_id })}
        />
        <SearchInput value={filters.product_id} placeholder="商品 ID" onSearch={(product_id) => filter({ product_id })} />
        <ChannelFilter value={filters.channel} onChange={(channel) => filter({ channel })} />
        <EnumFilter
          label="状态"
          options={enumOptions(billingOrderStatusMeta)}
          value={filters.status}
          onChange={(status) => filter({ status })}
        />
        <EnumFilter label="类型" options={enumOptions(billingOrderKindMeta)} value={filters.kind} onChange={(kind) => filter({ kind })} />
        <DateRangeFilter
          id="orders-created"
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
      <DataTable columns={columns} data={data?.items} loading={isLoading} getRowId={(v) => v.id} empty="没有符合条件的订单" />
      <PagePager
        page={filters.page ?? 1}
        size={listBillingOrdersMeta.pageSize}
        total={data?.total}
        totalCapped={data?.total_capped}
        onChange={(page) => onChange({ ...filters, page })}
      />
    </div>
  );
}

function RefundFormDialog({ orderId, refundable, currency }: { orderId: string; refundable: number; currency: string }) {
  const dialog = useDialog();
  const create = useCreateRefund();
  const key = useRef("");
  const schema = billingRefundCreateRequestMeta.form;
  const form = useAppForm({
    defaultValues: { amount_cents: "", reason: "", note: "" },
    validators: { onSubmit: schema },
    onSubmit: async ({ value }) => {
      await create.mutateAsync({ id: orderId, key: key.current, body: schema.parse(value) });
      dialog.close();
      toast.add({ title: "退款已提交给支付渠道，到账结果稍后刷新查看" });
    },
  });
  return (
    <FormDialog
      trigger={<Button disabled={refundable <= 0}>发起退款</Button>}
      title="发起退款"
      description={
        <>
          最多可退 <MoneyCell cents={refundable} currency={currency} />
          （实付减去已退和正在退的）。退款成功后，按商品设置的“退款后”处理收回用户得到的档位、功能和额度，已经用掉的额度不追回。
        </>
      }
      submitText="确认退款"
      form={form}
      open={dialog.open}
      onOpenChange={dialog.onOpenChange}
      onOpen={() => {
        key.current = crypto.randomUUID();
        form.reset();
      }}
    >
      <form.AppField name="amount_cents">
        {(f) => (
          <f.MoneyField
            label="退款金额（元）"
            placeholder="留空退全部可退金额"
            tip="只退一部分时填写金额；部分退款时，档位和功能默认保留，额度按商品设置处理。"
          />
        )}
      </form.AppField>
      <form.AppField name="reason">
        {(f) => <f.TextField label="退款原因" tip="会发给支付渠道，用户在退款通知里能看到。" placeholder="如：用户误购" />}
      </form.AppField>
      <form.AppField name="note">
        {(f) => <f.TextareaField label="内部说明" tip="只在后台显示，不发给渠道和用户。可以记录工单号、沟通情况。" />}
      </form.AppField>
    </FormDialog>
  );
}

const occupying = new Set(["pending", "succeeded", "abnormal"]);

function OrderBanner({ o }: { o: Order }) {
  if (o.status === "pending")
    return (
      <Alert>
        <CircleAlert />
        <AlertDescription>
          <span>
            等待用户付款，{o.expires_at ? <DateTimeCell value={o.expires_at} /> : "支付截止时间"}
            前没有付款会自动关闭。用户说已经付款但这里还是待支付时，点“同步订单”向支付渠道核实。
          </span>
        </AlertDescription>
      </Alert>
    );
  if (o.status === "closed")
    return (
      <Alert>
        <CircleAlert />
        <AlertDescription>订单已关闭：用户没有在支付截止前付款，没有发放任何权益。</AlertDescription>
      </Alert>
    );
  return null;
}

const platformLabels: Record<string, string> = userSessionClientMeta.labels;

export function OrderDetailPage({ id }: { id: string }) {
  const { data: d } = useSuspenseQuery(billingOrderQuery(id));
  const o = d.order;
  const sync = useSyncOrder();
  const channelTitle = useChannelTitle();
  const canOperate = useCan("billing_order:operate");
  const canRefund = useCan("billing_refund:write");
  const refundable = o.amount_cents - d.refunds.filter((r) => occupying.has(r.status)).reduce((sum, r) => sum + r.amount_cents, 0);
  const merchantRefund = o.channel !== "apple";
  return (
    <div className="flex flex-col gap-4">
      <Link to="/billing/orders" className="flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground">
        <ArrowLeft className="size-4" />
        订单
      </Link>
      <OrderBanner o={o} />
      {o.sandbox && (
        <Alert>
          <CircleAlert />
          <AlertDescription>{orderTips.sandbox}</AlertDescription>
        </Alert>
      )}
      <Card>
        <CardHeader>
          <div className="flex items-center justify-between gap-4">
            <div>
              <CardTitle className="font-mono">{o.number}</CardTitle>
              <CardDescription>
                <ProductRef id={o.product_id} code={o.product_code} /> · {channelTitle(o.channel)}
              </CardDescription>
            </div>
            <div className="flex items-center gap-2">
              {canOperate && (
                <span className="inline-flex items-center gap-1.5">
                  <Button
                    variant="outline"
                    disabled={sync.isPending}
                    onClick={() => sync.mutate(id, { onSuccess: () => toast.add({ title: "已提交同步，稍后刷新查看结果" }) })}
                  >
                    同步订单
                  </Button>
                  <InfoTip label="同步订单的说明">{orderTips.sync}</InfoTip>
                </span>
              )}
              {canRefund && o.status === "paid" && merchantRefund && o.amount_known && (
                <RefundFormDialog orderId={id} refundable={refundable} currency={o.currency} />
              )}
            </div>
          </div>
          {canRefund && o.status === "paid" && !merchantRefund && (
            <p className="text-sm text-muted-foreground">{channelTitle(o.channel)}的订单不能在后台退款，用户需要自己向 Apple 申请。</p>
          )}
        </CardHeader>
        <CardContent>
          <DescriptionList>
            <DescriptionItem label="状态">
              <EnumCell value={o.status} labels={billingOrderStatusMeta.labels} />
            </DescriptionItem>
            <DescriptionItem label={<TitleWithTip tip={orderTips.kind}>类型</TitleWithTip>}>
              <EnumCell value={o.kind} labels={billingOrderKindMeta.labels} />
            </DescriptionItem>
            <DescriptionItem label="用户 ID">
              <UserRef id={o.user_id} />
            </DescriptionItem>
            <DescriptionItem label="件数">{o.quantity}</DescriptionItem>
            <DescriptionItem label={<TitleWithTip tip={orderTips.amount}>实付</TitleWithTip>}>
              {o.amount_known ? (
                <>
                  <MoneyCell cents={o.amount_cents} currency={o.currency} />
                  {o.discount_cents > 0 && (
                    <span className="text-muted-foreground">
                      （原价 <MoneyCell cents={o.list_amount_cents} currency={o.currency} />
                      ，优惠 <MoneyCell cents={o.discount_cents} currency={o.currency} />
                      {o.promotion_code ? `，优惠码 ${o.promotion_code}` : ""}）
                    </span>
                  )}
                </>
              ) : (
                "渠道未提供"
              )}
            </DescriptionItem>
            <DescriptionItem label="已退款">
              {o.amount_known ? <MoneyCell cents={o.refunded_cents} currency={o.currency} /> : "渠道未提供"}
            </DescriptionItem>
            <DescriptionItem label={<TitleWithTip tip={orderTips.txn}>渠道交易号</TitleWithTip>}>
              <span className="font-mono text-xs">{o.channel_txn_id || "—"}</span>
            </DescriptionItem>
            <DescriptionItem label="支付方式">{paymentSceneText(o.payment_scene)}</DescriptionItem>
            <DescriptionItem label={<TitleWithTip tip={orderTips.origin}>来源</TitleWithTip>}>
              <EnumCell value={o.origin} labels={billingOrderOriginMeta.labels} />
            </DescriptionItem>
            {o.client_platform && (
              <DescriptionItem label="下单的端">
                {platformLabels[o.client_platform] ?? o.client_platform}
                {o.client_version ? ` ${o.client_version}` : ""}
              </DescriptionItem>
            )}
            {o.subscription_id && (
              <DescriptionItem label="所属订阅">
                <Link to="/billing/subscriptions/$id" params={{ id: o.subscription_id }} className="hover:underline">
                  查看订阅
                </Link>
              </DescriptionItem>
            )}
            {o.period_start && (
              <DescriptionItem label="这一期的时间">
                <DateTimeCell value={o.period_start} /> 至 <DateTimeCell value={o.period_end} />
              </DescriptionItem>
            )}
            <DescriptionItem label="创建时间">
              <DateTimeCell value={o.created_at} />
            </DescriptionItem>
            {o.status === "paid" ? (
              <DescriptionItem label="支付时间">
                <DateTimeCell value={o.paid_at} />
              </DescriptionItem>
            ) : o.status === "closed" ? (
              <DescriptionItem label="关闭时间">
                <DateTimeCell value={o.closed_at} />
              </DescriptionItem>
            ) : (
              <DescriptionItem label="支付截止">
                <DateTimeCell value={o.expires_at} />
              </DescriptionItem>
            )}
          </DescriptionList>
        </CardContent>
      </Card>
      <Card>
        <CardHeader>
          <CardTitle>退款</CardTitle>
        </CardHeader>
        <CardContent>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>退款单号</TableHead>
                <TableHead>金额</TableHead>
                <TableHead>状态</TableHead>
                <TableHead>原因</TableHead>
                <TableHead>发起时间</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {d.refunds.map((r) => (
                <TableRow key={r.id}>
                  <TableCell>
                    <Link to="/billing/refunds/$id" params={{ id: r.id }} className="font-mono text-xs hover:underline">
                      {r.number}
                    </Link>
                  </TableCell>
                  <TableCell>{r.amount_known ? <MoneyCell cents={r.amount_cents} currency={r.currency} /> : "渠道未提供"}</TableCell>
                  <TableCell>
                    <EnumCell value={r.status} labels={billingRefundStatusMeta.labels} />
                  </TableCell>
                  <TableCell>{r.reason || "—"}</TableCell>
                  <TableCell>
                    <DateTimeCell value={r.created_at} />
                  </TableCell>
                </TableRow>
              ))}
              {d.refunds.length === 0 && (
                <TableRow>
                  <TableCell colSpan={5} className="text-muted-foreground">
                    这笔订单没有退款
                  </TableCell>
                </TableRow>
              )}
            </TableBody>
          </Table>
        </CardContent>
      </Card>
      {o.status === "paid" && (
        <>
          <SegmentsCard segments={d.segments} />
          <QuotaCard allowances={d.allowances} buckets={d.buckets} />
        </>
      )}
      {d.upgrades.length + d.dependents.length > 0 && (
        <Card>
          <CardHeader>
            <CardTitle>
              <TitleWithTip tip={upgradeTip}>升级关系</TitleWithTip>
            </CardTitle>
          </CardHeader>
          <CardContent>
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>关系</TableHead>
                  <TableHead>订单</TableHead>
                  <TableHead>升级的时间段</TableHead>
                  <TableHead>分到的差价</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {[
                  ...d.upgrades.map((u) => ({ u, rel: "本订单升级的月卡" })),
                  ...d.dependents.map((u) => ({ u, rel: "在本订单上升级的订单" })),
                ].map(({ u, rel }) => (
                  <TableRow key={`${rel}-${u.order_id}-${u.card_id}`}>
                    <TableCell>{rel}</TableCell>
                    <TableCell>
                      <Link
                        to="/billing/orders/$id"
                        params={{ id: rel === "本订单升级的月卡" ? u.card_id : u.order_id }}
                        className="hover:underline"
                      >
                        查看订单
                      </Link>
                    </TableCell>
                    <TableCell>
                      <DateTimeCell value={u.window_start} /> 至 <DateTimeCell value={u.window_end} />
                    </TableCell>
                    <TableCell>
                      <MoneyCell cents={u.amount_cents} currency={o.currency} />
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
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
      {d.reclaim_logs.length > 0 && <ReclaimLogs logs={d.reclaim_logs} />}
    </div>
  );
}

const upgradeTip =
  "月卡可以补差价升级到更高档位。升级只在被升级的那张月卡的剩余时间里生效：原月卡被退款收回时，依附它的升级会一起收回，系统按剩余时长自动退还差价。";
