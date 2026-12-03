import { useQuery, useSuspenseQuery } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import { useRef, useState } from "react";
import { z } from "zod";

import {
  billingAwardCreateRequestMeta,
  billingAwardSourceMeta,
  billingQuotaBucketKindMeta,
  billingRevokeRequestMeta,
  listBillingUserAwardsMeta,
  listBillingUserBucketsMeta,
} from "@/api/meta.gen";
import { DataTable, Pager, PagePager, useCursorPager, type DataTableColumn } from "@/components/data-table";
import { DateTimeCell, EnumCell } from "@/components/data-table/cells";
import { BoolFilter, FilterBar } from "@/components/filters";
import { useAppForm } from "@/components/form";
import { TitleWithTip } from "@/components/info-tip";
import { FormDialog, useDialog } from "@/components/overlay";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { toast } from "@/components/ui/toast";
import { enumOptions } from "@/lib/enum-options";
import { useCan } from "@/lib/session";

import { billingGuides, billingTip } from "../shared/guides";
import { ReclaimLogs } from "../shared/reclaim";
import {
  billingUserAwardsQuery,
  billingUserBucketsQuery,
  billingUserEntitlementsQuery,
  billingUserQuotaQuery,
  billingUserUsagesQuery,
  type Award,
  type AwardFilters,
  type Bucket,
  type BucketFilters,
  useCreateAward,
  useRevokeAward,
  useRevokeBucket,
} from "../queries";

export function UserLookupPage() {
  const [id, setID] = useState("");
  const [error, setError] = useState<string>();
  const navigate = useNavigate();
  return (
    <Card className="mx-auto max-w-xl">
      <CardHeader>
        <CardTitle>
          <TitleWithTip tip={billingTip("users")}>{billingGuides.users.title}</TitleWithTip>
        </CardTitle>
        <CardDescription>{billingGuides.users.summary}</CardDescription>
      </CardHeader>
      <CardContent>
        <form
          className="flex gap-2"
          onSubmit={(e) => {
            e.preventDefault();
            const value = id.trim().toLowerCase();
            if (!z.uuid().safeParse(value).success) {
              setError("请输入合法的用户 UUID");
              return;
            }
            void navigate({ to: "/billing/users/$id", params: { id: value } });
          }}
        >
          <Input
            value={id}
            onChange={(e) => {
              setID(e.target.value);
              setError(undefined);
            }}
            placeholder="用户 UUID"
            aria-label="用户 ID"
            aria-invalid={!!error}
          />
          <Button type="submit">查看</Button>
        </form>
        {error && <p className="mt-2 text-sm text-destructive">{error}</p>}
      </CardContent>
    </Card>
  );
}

function ReasonDialog({
  title,
  description,
  submit,
}: {
  title: string;
  description: string;
  submit: (reason: string) => Promise<unknown>;
}) {
  const dialog = useDialog();
  const schema = billingRevokeRequestMeta.form;
  const form = useAppForm({
    defaultValues: { reason: "" },
    validators: { onSubmit: schema },
    onSubmit: async ({ value }) => {
      await submit(schema.parse(value).reason);
      dialog.close();
      toast.add({ title: "操作已完成" });
    },
  });
  return (
    <FormDialog
      trigger={
        <Button variant="outline" size="sm">
          {title}
        </Button>
      }
      title={title}
      description={description}
      submitText="确认"
      form={form}
      open={dialog.open}
      onOpenChange={dialog.onOpenChange}
      onOpen={() => form.reset()}
    >
      <form.AppField name="reason">{(f) => <f.TextareaField label="原因" />}</form.AppField>
    </FormDialog>
  );
}

function GrantDialog({ userId }: { userId: string }) {
  const dialog = useDialog();
  const create = useCreateAward();
  const key = useRef("");
  const schema = billingAwardCreateRequestMeta.form;
  const form = useAppForm({
    defaultValues: { user_id: userId, product_id: "", quantity: "", source: "admin", reason: "" },
    validators: { onSubmit: schema },
    onSubmit: async ({ value }) => {
      await create.mutateAsync({ key: key.current, body: schema.parse(value) });
      dialog.close();
      toast.add({ title: "授予已发放" });
    },
  });
  return (
    <FormDialog
      trigger={<Button>发放权益</Button>}
      title="发放权益"
      description="按商品的权益声明发放，不经支付。草稿商品不能发放。"
      submitText="发放"
      form={form}
      open={dialog.open}
      onOpenChange={dialog.onOpenChange}
      onOpen={() => {
        key.current = crypto.randomUUID();
        form.reset({ user_id: userId, product_id: "", quantity: "", source: "admin", reason: "" });
      }}
    >
      <form.AppField name="product_id">{(f) => <f.TextField label="商品 ID" />}</form.AppField>
      <form.AppField name="quantity">{(f) => <f.NumberField label="件数（留空按 1）" />}</form.AppField>
      <form.AppField name="source">
        {(f) => (
          <f.SelectField
            label="来源"
            options={enumOptions(billingAwardSourceMeta).filter((o) => o.value === "admin" || o.value === "compensation")}
          />
        )}
      </form.AppField>
      <form.AppField name="reason">{(f) => <f.TextareaField label="发放原因" />}</form.AppField>
    </FormDialog>
  );
}

type UserEntitlementFilters = Omit<BucketFilters, "page"> & {
  bucket_page?: BucketFilters["page"];
  award_page?: AwardFilters["page"];
};

export function UserEntitlementPage({
  id,
  filters,
  onChange,
}: {
  id: string;
  filters: UserEntitlementFilters;
  onChange: (filters: UserEntitlementFilters) => void;
}) {
  const { data: entitlements } = useSuspenseQuery(billingUserEntitlementsQuery(id));
  const { data: quota } = useSuspenseQuery(billingUserQuotaQuery(id));
  const bucketFilters: BucketFilters = { remaining_only: filters.remaining_only, page: filters.bucket_page };
  const { data: buckets } = useSuspenseQuery(billingUserBucketsQuery(id, bucketFilters));
  const awardFilters: AwardFilters = { page: filters.award_page };
  const { data: awards } = useSuspenseQuery(billingUserAwardsQuery(id, awardFilters));
  const canGrant = useCan("billing_grant:write");
  const canRevokeBucket = useCan("billing_quota:write");
  const revokeAward = useRevokeAward();
  const revokeBucket = useRevokeBucket();
  const usagesPager = useCursorPager(id);
  const { data: usages } = useQuery(billingUserUsagesQuery(id, usagesPager.cursor));
  const bucketColumns: DataTableColumn<Bucket>[] = [
    {
      header: "额度 / 种类",
      cell: ({ row }) => (
        <span>
          {row.original.key} / <EnumCell value={row.original.kind} labels={billingQuotaBucketKindMeta.labels} />
        </span>
      ),
    },
    { header: "发放", cell: ({ row }) => row.original.granted },
    { header: "剩余", cell: ({ row }) => row.original.remaining },
    { header: "来源", cell: ({ row }) => `${row.original.source_type} / ${row.original.source_id}` },
    { header: "到期", cell: ({ row }) => <DateTimeCell value={row.original.expires_at} /> },
    { header: "收回", cell: ({ row }) => (row.original.revoked_at ? <DateTimeCell value={row.original.revoked_at} /> : "—") },
  ];
  if (canRevokeBucket)
    bucketColumns.push({
      header: "操作",
      cell: ({ row }) =>
        row.original.remaining > 0 && !row.original.revoked_at ? (
          <ReasonDialog
            title="作废剩余额度"
            description="只作废这一笔额度里还没用的部分；如果是每个周期发放的额度，下个周期照常发放。"
            submit={(reason) => revokeBucket.mutateAsync({ id: row.original.id, reason })}
          />
        ) : null,
    });
  const awardColumns: DataTableColumn<Award>[] = [
    { header: "来源", cell: ({ row }) => <EnumCell value={row.original.source} labels={billingAwardSourceMeta.labels} /> },
    { header: "商品 ID", cell: ({ row }) => row.original.product_id },
    { header: "件数", cell: ({ row }) => row.original.quantity },
    { header: "原因", cell: ({ row }) => row.original.reason || "—" },
    { header: "发放时间", cell: ({ row }) => <DateTimeCell value={row.original.created_at} /> },
    { header: "收回时间", cell: ({ row }) => <DateTimeCell value={row.original.revoked_at} /> },
  ];
  if (canGrant)
    awardColumns.push({
      header: "操作",
      cell: ({ row }) =>
        !row.original.revoked_at ? (
          <ReasonDialog
            title="收回授予"
            description="这次授予带来的档位和功能立即结束，剩余额度作废；已经用掉的不追扣。"
            submit={(reason) => revokeAward.mutateAsync({ id: row.original.id, reason })}
          />
        ) : null,
    });
  return (
    <div className="flex flex-col gap-4">
      <div className="flex items-center justify-between">
        <div>
          <h1 className="text-lg font-medium">用户权益与授予</h1>
          <p className="font-mono text-xs text-muted-foreground">{id}</p>
        </div>
        {canGrant && <GrantDialog userId={id} />}
      </div>
      <Card>
        <CardHeader>
          <CardTitle>全部权益时段</CardTitle>
        </CardHeader>
        <CardContent>
          <DataTable
            columns={[
              { header: "类型", cell: ({ row }) => row.original.type },
              { header: "名称", cell: ({ row }) => row.original.name },
              { header: "级别", cell: ({ row }) => row.original.level },
              { header: "开始", cell: ({ row }) => <DateTimeCell value={row.original.starts_at} /> },
              { header: "结束", cell: ({ row }) => <DateTimeCell value={row.original.ends_at} /> },
              { header: "来源", cell: ({ row }) => `${row.original.source_type} / ${row.original.source_id}` },
            ]}
            data={entitlements.segments}
            getRowId={(v) => v.id}
            empty="没有权益时段"
          />
        </CardContent>
      </Card>
      <Card>
        <CardHeader>
          <CardTitle>余额、计划与欠额</CardTitle>
        </CardHeader>
        <CardContent className="space-y-3 text-sm">
          {quota.balances.map((b) => (
            <div key={b.key}>
              {b.key}：可用 {b.total}，欠额 {b.debt}；{b.by_kind.map((k) => `${k.kind} ${k.amount}`).join("，")}
              {b.next_expiry ? `；最近到期 ${b.next_expiry.amount}` : ""}
            </div>
          ))}
          {quota.allowances.map((a) => (
            <div key={a.id}>
              计划 {a.key}：每 {a.per} 发 {a.amount}，已发 {a.issued} 期，下期 <DateTimeCell value={a.next_at} />
              ，结束 <DateTimeCell value={a.ends_at} />
            </div>
          ))}
          {quota.debts.map((d) => (
            <div key={d.usage_id}>
              欠额 {d.key}：{d.remaining} / {d.amount}（用量 {d.usage_id}）
            </div>
          ))}
          {quota.balances.length + quota.allowances.length + quota.debts.length === 0 && (
            <span className="text-muted-foreground">没有额度数据</span>
          )}
        </CardContent>
      </Card>
      <div>
        <h2 className="mb-3 font-medium">额度桶</h2>
        <FilterBar>
          <BoolFilter
            label="只看有剩余且未收回"
            value={filters.remaining_only ?? true}
            onChange={(remaining_only) => onChange({ ...filters, remaining_only, bucket_page: undefined })}
          />
        </FilterBar>
        <DataTable columns={bucketColumns} data={buckets.items} getRowId={(v) => v.id} empty="没有额度桶" />
        <PagePager
          page={filters.bucket_page ?? 1}
          size={listBillingUserBucketsMeta.pageSize}
          total={buckets.total}
          totalCapped={buckets.total_capped}
          onChange={(page) => onChange({ ...filters, bucket_page: page })}
        />
      </div>
      <div>
        <h2 className="mb-3 font-medium">授予记录</h2>
        <DataTable columns={awardColumns} data={awards.items} getRowId={(v) => v.id} empty="没有授予记录" />
        <PagePager
          page={filters.award_page ?? 1}
          size={listBillingUserAwardsMeta.pageSize}
          total={awards.total}
          totalCapped={awards.total_capped}
          onChange={(page) => onChange({ ...filters, award_page: page })}
        />
      </div>
      <Card>
        <CardHeader>
          <CardTitle>用量</CardTitle>
        </CardHeader>
        <CardContent>
          <DataTable
            columns={[
              { header: "计量项", cell: ({ row }) => row.original.meter },
              { header: "原始用量", cell: ({ row }) => row.original.quantity },
              { header: "扣减", cell: ({ row }) => row.original.amount },
              { header: "欠额", cell: ({ row }) => row.original.overdraft },
              { header: "发生时间", cell: ({ row }) => <DateTimeCell value={row.original.occurred_at} /> },
            ]}
            data={usages?.items}
            getRowId={(v) => v.usage_id}
            empty="没有用量"
          />
          <Pager
            page={usagesPager.page}
            hasPrev={usagesPager.hasPrev}
            nextCursor={usages?.next_cursor}
            onPrev={usagesPager.prev}
            onNext={usagesPager.next}
          />
        </CardContent>
      </Card>
      <ReclaimLogs logs={entitlements.reclaim_logs} />
    </div>
  );
}
