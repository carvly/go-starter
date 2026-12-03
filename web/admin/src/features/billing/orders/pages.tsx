import { useQuery, useSuspenseQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { ArrowLeft } from "lucide-react";
import { useRef } from "react";

import { billingOrderKindMeta, billingOrderStatusMeta, billingRefundCreateRequestMeta, listBillingOrdersMeta } from "@/api/meta.gen";
import { DataTable, type DataTableColumn, PagePager } from "@/components/data-table";
import { DateTimeCell, EnumCell, MoneyCell } from "@/components/data-table/cells";
import { DateRangeFilter, EnumFilter, FilterBar, SearchInput, SortSelect } from "@/components/filters";
import { useAppForm } from "@/components/form";
import { DescriptionItem, DescriptionList, FormDialog, useDialog } from "@/components/overlay";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { toast } from "@/components/ui/toast";
import { enumOptions } from "@/lib/enum-options";
import { useCan } from "@/lib/session";

import { BillingPageHeader } from "../shared/guides";
import { ReclaimLogs } from "../shared/reclaim";
import { billingOrderQuery, billingOrdersQuery, type Order, type OrderFilters, useCreateRefund, useSyncOrder } from "../queries";

const columns: DataTableColumn<Order>[] = [
  {
    header: "订单号",
    cell: ({ row }) => (
      <Link to="/billing/orders/$id" params={{ id: row.original.id }} className="font-mono text-xs hover:underline">
        {row.original.number}
      </Link>
    ),
  },
  {
    header: "用户 ID",
    cell: ({ row }) => (
      <Link to="/billing/users/$id" params={{ id: row.original.user_id }} className="font-mono text-xs hover:underline">
        {row.original.user_id}
      </Link>
    ),
  },
  { header: "商品", cell: ({ row }) => row.original.product_code },
  { header: "类型", cell: ({ row }) => <EnumCell value={row.original.kind} labels={billingOrderKindMeta.labels} /> },
  { header: "渠道", cell: ({ row }) => row.original.channel },
  {
    header: "实付",
    cell: ({ row }) =>
      row.original.amount_known ? (
        <span>
          <MoneyCell cents={row.original.amount_cents} currency={row.original.currency} />
        </span>
      ) : (
        "渠道未提供"
      ),
  },
  { header: "状态", cell: ({ row }) => <EnumCell value={row.original.status} labels={billingOrderStatusMeta.labels} /> },
  { header: "创建时间", cell: ({ row }) => <DateTimeCell value={row.original.created_at} /> },
];

export function OrderListPage({ filters, onChange }: { filters: OrderFilters; onChange: (filters: OrderFilters) => void }) {
  const { data, isLoading } = useQuery(billingOrdersQuery(filters));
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
        <SearchInput value={filters.channel} placeholder="渠道" onSearch={(channel) => filter({ channel })} />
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

function RefundFormDialog({ orderId }: { orderId: string }) {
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
      toast.add({ title: "退款已发起，结果由渠道异步对齐" });
    },
  });
  return (
    <FormDialog
      trigger={<Button>发起退款</Button>}
      title="发起退款"
      description="退款成功后按商品的退款策略收回权益。金额留空表示退全部可退余额。"
      submitText="确认退款"
      form={form}
      open={dialog.open}
      onOpenChange={dialog.onOpenChange}
      onOpen={() => {
        key.current = crypto.randomUUID();
        form.reset();
      }}
    >
      <form.AppField name="amount_cents">{(f) => <f.MoneyField label="退款金额（元，留空退全部）" />}</form.AppField>
      <form.AppField name="reason">{(f) => <f.TextField label="退款原因（用户可见，会发给渠道）" />}</form.AppField>
      <form.AppField name="note">{(f) => <f.TextareaField label="内部说明（不发给渠道）" />}</form.AppField>
    </FormDialog>
  );
}

export function OrderDetailPage({ id }: { id: string }) {
  const { data: d } = useSuspenseQuery(billingOrderQuery(id));
  const o = d.order;
  const sync = useSyncOrder();
  const canOperate = useCan("billing_order:operate");
  const canRefund = useCan("billing_refund:write");
  return (
    <div className="flex flex-col gap-4">
      <Link to="/billing/orders" className="flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground">
        <ArrowLeft className="size-4" />
        订单
      </Link>
      <Card>
        <CardHeader>
          <div className="flex items-center justify-between gap-4">
            <div>
              <CardTitle>{o.number}</CardTitle>
              <CardDescription>
                {o.product_code} · {o.channel}
              </CardDescription>
            </div>
            <div className="flex gap-2">
              {canOperate && (
                <Button
                  variant="outline"
                  disabled={sync.isPending}
                  onClick={() => sync.mutate(id, { onSuccess: () => toast.add({ title: "已提交同步，稍后刷新查看结果" }) })}
                >
                  同步订单
                </Button>
              )}
              {canRefund && o.status === "paid" && o.channel !== "apple" && <RefundFormDialog orderId={id} />}
            </div>
          </div>
        </CardHeader>
        <CardContent>
          <DescriptionList>
            <DescriptionItem label="状态">
              <EnumCell value={o.status} labels={billingOrderStatusMeta.labels} />
            </DescriptionItem>
            <DescriptionItem label="用户 ID">
              <span className="font-mono text-xs">{o.user_id}</span>
            </DescriptionItem>
            <DescriptionItem label="金额">
              {o.amount_known ? (
                <>
                  <MoneyCell cents={o.amount_cents} currency={o.currency} />
                  （原价 <MoneyCell cents={o.list_amount_cents} currency={o.currency} />
                  ，优惠 <MoneyCell cents={o.discount_cents} currency={o.currency} />）
                </>
              ) : (
                "渠道未提供"
              )}
            </DescriptionItem>
            <DescriptionItem label="已退款">
              {o.amount_known ? <MoneyCell cents={o.refunded_cents} currency={o.currency} /> : "渠道未提供"}
            </DescriptionItem>
            <DescriptionItem label="渠道交易号">{o.channel_txn_id || "—"}</DescriptionItem>
            <DescriptionItem label="支付场景">{o.payment_scene || "—"}</DescriptionItem>
            <DescriptionItem label="支付截止">
              <DateTimeCell value={o.expires_at} />
            </DescriptionItem>
            <DescriptionItem label="支付时间">
              <DateTimeCell value={o.paid_at} />
            </DescriptionItem>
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
                <TableHead>时间</TableHead>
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
                  <TableCell>
                    {r.amount_known ? (
                      <>
                        <MoneyCell cents={r.amount_cents} currency={r.currency} />
                      </>
                    ) : (
                      "渠道未提供"
                    )}
                  </TableCell>
                  <TableCell>{r.status}</TableCell>
                  <TableCell>{r.reason}</TableCell>
                  <TableCell>
                    <DateTimeCell value={r.created_at} />
                  </TableCell>
                </TableRow>
              ))}
              {d.refunds.length === 0 && (
                <TableRow>
                  <TableCell colSpan={5}>没有退款</TableCell>
                </TableRow>
              )}
            </TableBody>
          </Table>
        </CardContent>
      </Card>
      <Card>
        <CardHeader>
          <CardTitle>发放时段</CardTitle>
        </CardHeader>
        <CardContent>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>类型</TableHead>
                <TableHead>名称</TableHead>
                <TableHead>级别</TableHead>
                <TableHead>开始</TableHead>
                <TableHead>结束</TableHead>
                <TableHead>依附的卡</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {d.segments.map((s) => (
                <TableRow key={s.id}>
                  <TableCell>{s.type}</TableCell>
                  <TableCell>{s.name}</TableCell>
                  <TableCell>{s.level}</TableCell>
                  <TableCell>
                    <DateTimeCell value={s.starts_at} />
                  </TableCell>
                  <TableCell>
                    <DateTimeCell value={s.ends_at} />
                  </TableCell>
                  <TableCell>{s.card_id || "—"}</TableCell>
                </TableRow>
              ))}
              {d.segments.length === 0 && (
                <TableRow>
                  <TableCell colSpan={6}>没有时段</TableCell>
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
        <CardContent>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>对象</TableHead>
                <TableHead>Key</TableHead>
                <TableHead>发放/每周期</TableHead>
                <TableHead>剩余/已发</TableHead>
                <TableHead>开始/下期</TableHead>
                <TableHead>到期/结束</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {d.allowances.map((a) => (
                <TableRow key={a.id}>
                  <TableCell>计划 {a.id}</TableCell>
                  <TableCell>{a.key}</TableCell>
                  <TableCell>
                    {a.amount} / {a.per}
                  </TableCell>
                  <TableCell>{a.issued}</TableCell>
                  <TableCell>
                    <DateTimeCell value={a.next_at} />
                  </TableCell>
                  <TableCell>
                    <DateTimeCell value={a.ends_at} />
                  </TableCell>
                </TableRow>
              ))}
              {d.buckets.map((b) => (
                <TableRow key={b.id}>
                  <TableCell>
                    桶 {b.id} / {b.kind}
                  </TableCell>
                  <TableCell>{b.key}</TableCell>
                  <TableCell>{b.granted}</TableCell>
                  <TableCell>
                    {b.remaining}
                    {b.revoked_at ? "（已收回）" : ""}
                  </TableCell>
                  <TableCell>
                    <DateTimeCell value={b.starts_at} />
                  </TableCell>
                  <TableCell>
                    <DateTimeCell value={b.expires_at} />
                  </TableCell>
                </TableRow>
              ))}
              {d.allowances.length + d.buckets.length === 0 && (
                <TableRow>
                  <TableCell colSpan={6}>没有额度数据</TableCell>
                </TableRow>
              )}
            </TableBody>
          </Table>
        </CardContent>
      </Card>
      <Card>
        <CardHeader>
          <CardTitle>升级依赖</CardTitle>
        </CardHeader>
        <CardContent>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>关系</TableHead>
                <TableHead>订单</TableHead>
                <TableHead>卡</TableHead>
                <TableHead>窗口</TableHead>
                <TableHead>差价</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {d.upgrades.map((u) => (
                <TableRow key={`up-${u.card_id}`}>
                  <TableCell>本订单升级</TableCell>
                  <TableCell>{u.order_id}</TableCell>
                  <TableCell>{u.card_id}</TableCell>
                  <TableCell>
                    <DateTimeCell value={u.window_start} /> — <DateTimeCell value={u.window_end} />
                  </TableCell>
                  <TableCell>
                    <MoneyCell cents={u.amount_cents} />
                  </TableCell>
                </TableRow>
              ))}
              {d.dependents.map((u) => (
                <TableRow key={`dep-${u.order_id}-${u.card_id}`}>
                  <TableCell>依附本订单</TableCell>
                  <TableCell>{u.order_id}</TableCell>
                  <TableCell>{u.card_id}</TableCell>
                  <TableCell>
                    <DateTimeCell value={u.window_start} /> — <DateTimeCell value={u.window_end} />
                  </TableCell>
                  <TableCell>
                    <MoneyCell cents={u.amount_cents} />
                  </TableCell>
                </TableRow>
              ))}
              {d.upgrades.length + d.dependents.length === 0 && (
                <TableRow>
                  <TableCell colSpan={5}>没有升级依赖</TableCell>
                </TableRow>
              )}
            </TableBody>
          </Table>
        </CardContent>
      </Card>
      <Card>
        <CardHeader>
          <CardTitle>待处理与渠道通知</CardTitle>
        </CardHeader>
        <CardContent className="space-y-3 text-sm">
          {d.issues.map((i) => (
            <div key={i.id}>
              {i.kind} / {i.status}：{i.detail}
            </div>
          ))}
          {d.notifications.map((n) => (
            <div key={n.id}>
              <Link to="/billing/notifications/$id" params={{ id: n.id }} className="hover:underline">
                {n.notification_id}
              </Link>{" "}
              / {n.status} / {n.error || "—"}
            </div>
          ))}
          {d.issues.length + d.notifications.length === 0 && <span className="text-muted-foreground">没有待处理或通知</span>}
        </CardContent>
      </Card>
      <ReclaimLogs logs={d.reclaim_logs} />
    </div>
  );
}
