import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";

import { billingIssueKindMeta, billingIssueResolveRequestMeta, billingIssueStatusMeta, listBillingIssuesMeta } from "@/api/meta.gen";
import { DataTable, type DataTableColumn, PagePager } from "@/components/data-table";
import { DateTimeCell, EnumCell } from "@/components/data-table/cells";
import { EnumFilter, FilterBar } from "@/components/filters";
import { useAppForm } from "@/components/form";
import { FormDialog, useDialog } from "@/components/overlay";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { toast } from "@/components/ui/toast";
import { enumOptions } from "@/lib/enum-options";
import { useCan } from "@/lib/session";

import { BillingPageHeader } from "../shared/guides";
import { billingIssuesQuery, type Issue, type IssueFilters, useResolveIssue } from "../queries";

function ResolveDialog({ id }: { id: string }) {
  const dialog = useDialog();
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
      submitText="确认"
      form={form}
      open={dialog.open}
      onOpenChange={dialog.onOpenChange}
      onOpen={() => form.reset()}
    >
      <form.AppField name="resolution">{(f) => <f.TextareaField label="处理说明" />}</form.AppField>
    </FormDialog>
  );
}

export function IssueListPage({ filters, onChange }: { filters: IssueFilters; onChange: (filters: IssueFilters) => void }) {
  const { data, isLoading } = useQuery(billingIssuesQuery(filters));
  const canWrite = useCan("billing_issue:write");
  const columns: DataTableColumn<Issue>[] = [
    { header: "类型", cell: ({ row }) => <EnumCell value={row.original.kind} labels={billingIssueKindMeta.labels} /> },
    { header: "详情", cell: ({ row }) => <span className="whitespace-pre-wrap">{row.original.detail}</span> },
    {
      header: "订单 ID",
      cell: ({ row }) =>
        row.original.order_id ? (
          <Link to="/billing/orders/$id" params={{ id: row.original.order_id }} className="font-mono text-xs hover:underline">
            {row.original.order_id}
          </Link>
        ) : (
          "—"
        ),
    },
    { header: "状态", cell: ({ row }) => <EnumCell value={row.original.status} labels={billingIssueStatusMeta.labels} /> },
    { header: "处理说明", cell: ({ row }) => row.original.resolution || "—" },
    { header: "创建时间", cell: ({ row }) => <DateTimeCell value={row.original.created_at} /> },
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
            还有 {data?.stuck_notifications} 条通知卡住超过一小时。
            <Link to="/billing/notifications" search={{ stuck: true }} className="ml-1 underline">
              查看并重试
            </Link>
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
