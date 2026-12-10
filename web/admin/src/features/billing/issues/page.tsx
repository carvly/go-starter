import { useQuery } from "@tanstack/react-query";

import { GuardedLink } from "@/components/guarded-link";
import { billingIssueKindMeta, billingIssueResolveRequestMeta, billingIssueStatusMeta, listBillingIssuesMeta } from "@/api/meta.gen";
import { DataTable, type DataTableColumn, PagePager } from "@/components/data-table";
import { DateTimeCell, EnumCell } from "@/components/data-table/cells";
import { TitleWithTip } from "@/components/info-tip";
import { EnumFilter, FilterBar } from "@/components/filters";
import { useAppForm } from "@/components/form";
import { FormDialog, useFormOpen } from "@/components/overlay";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { toast } from "@/components/ui/toast";
import { enumOptions } from "@/lib/enum-options";
import { useCan } from "@/lib/session";

import { billingIssuesQuery, type Issue, type IssueFilters, useResolveIssue } from "../queries";
import { issueTip, UserRef } from "../shared/display";
import { BillingPageHeader } from "../shared/guides";

function ResolveDialog({ id }: { id: string }) {
  const dialog = useFormOpen();
  const resolve = useResolveIssue();
  const schema = billingIssueResolveRequestMeta.form;
  const form = useAppForm({
    defaultValues: { resolution: "" },
    validators: { onSubmit: schema },
    onSubmit: async ({ value }) => {
      await resolve.mutateAsync({ id, ...schema.parse(value) });
      dialog.close();
      toast.add({ title: "已标记为已处理" });
    },
  });
  return (
    <FormDialog
      trigger={
        <Button variant="outline" size="sm">
          处理
        </Button>
      }
      title="标记已处理"
      description="确认问题已经解决（如已在渠道后台退款、已联系用户补发）后再标记。标记后从待处理里消失；同样的问题再次发生时会重新出现。"
      submitText="标记已处理"
      form={form}
      open={dialog.open}
      onOpenChange={dialog.onOpenChange}
      onOpen={() => form.reset()}
    >
      <form.AppField name="resolution">
        {(f) => (
          <f.TextareaField
            label="处理说明"
            tip="写清楚做了什么，方便以后查账和交接，如：已在微信支付商户后台退还重复支付的 30 元，工单 1234。"
          />
        )}
      </form.AppField>
    </FormDialog>
  );
}

function IssueRefs({ issue }: { issue: Issue }) {
  const links = [
    issue.order_id && (
      <GuardedLink key="order" to="/billing/orders/$id" params={{ id: issue.order_id }} className="hover:underline">
        订单
      </GuardedLink>
    ),
    issue.refund_id && (
      <GuardedLink key="refund" to="/billing/refunds/$id" params={{ id: issue.refund_id }} className="hover:underline">
        退款
      </GuardedLink>
    ),
    issue.notification_id && (
      <GuardedLink key="notification" to="/billing/notifications/$id" params={{ id: issue.notification_id }} className="hover:underline">
        渠道通知
      </GuardedLink>
    ),
  ].filter(Boolean);
  if (links.length === 0 && !issue.user_id) return "—";
  return (
    <div className="flex flex-col gap-1 whitespace-nowrap">
      {links.length > 0 && <div className="flex gap-2">{links}</div>}
      {issue.user_id && <UserRef id={issue.user_id} />}
    </div>
  );
}

export function IssueListPage({ filters, onChange }: { filters: IssueFilters; onChange: (filters: IssueFilters) => void }) {
  const { data, isLoading } = useQuery(billingIssuesQuery(filters));
  const canWrite = useCan("billing_issue:write");
  const columns: DataTableColumn<Issue>[] = [
    {
      header: "类型",
      cell: ({ row }) => (
        <span className="whitespace-nowrap">
          <TitleWithTip tip={issueTip(row.original.kind)}>
            <EnumCell value={row.original.kind} labels={billingIssueKindMeta.labels} />
          </TitleWithTip>
        </span>
      ),
    },
    { header: "详情", cell: ({ row }) => <span className="whitespace-pre-wrap">{row.original.detail}</span> },
    { header: "相关记录", cell: ({ row }) => <IssueRefs issue={row.original} /> },
    { header: "状态", cell: ({ row }) => <EnumCell value={row.original.status} labels={billingIssueStatusMeta.labels} /> },
    { header: "处理说明", cell: ({ row }) => row.original.resolution || "—" },
    { header: "发生时间", cell: ({ row }) => <DateTimeCell value={row.original.created_at} /> },
  ];
  if (canWrite)
    columns.push({ header: "操作", cell: ({ row }) => (row.original.status === "open" ? <ResolveDialog id={row.original.id} /> : null) });
  const filter = (next: Omit<IssueFilters, "page">) => onChange({ ...filters, ...next, page: undefined });
  return (
    <div className="flex flex-col gap-4">
      <BillingPageHeader page="issues" />
      {(data?.stuck_notifications ?? 0) > 0 && (
        <Alert>
          <AlertDescription>
            有 {data?.stuck_notifications} 条渠道通知超过一小时还没处理完，相关订单可能还没更新。
            <GuardedLink to="/billing/notifications" search={{ stuck: true }} className="ml-1 underline">
              查看并重试
            </GuardedLink>
          </AlertDescription>
        </Alert>
      )}
      <FilterBar>
        <EnumFilter label="类型" options={enumOptions(billingIssueKindMeta)} value={filters.kind} onChange={(kind) => filter({ kind })} />
        <EnumFilter
          label="状态"
          options={enumOptions(billingIssueStatusMeta)}
          value={filters.status}
          onChange={(status) => filter({ status })}
        />
      </FilterBar>
      <DataTable columns={columns} data={data?.items} loading={isLoading} getRowId={(v) => v.id} empty="没有符合条件的待处理记录" />
      <PagePager
        page={filters.page ?? 1}
        size={listBillingIssuesMeta.pageSize}
        total={data?.total}
        totalCapped={data?.total_capped}
        onChange={(page) => onChange({ ...filters, page })}
      />
    </div>
  );
}
