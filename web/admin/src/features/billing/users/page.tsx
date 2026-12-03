import { useQuery, useSuspenseQuery } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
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
import { InfoTip, TitleWithTip } from "@/components/info-tip";
import { FormDialog, useDialog } from "@/components/overlay";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { toast } from "@/components/ui/toast";
import { enumOptions } from "@/lib/enum-options";
import { useCan } from "@/lib/session";

import {
  billingProductQuery,
  billingProductsQuery,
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
import { allowanceEnded, allowanceText, SourceLink } from "../shared/display";
import { SegmentsCard } from "../shared/grants";
import { billingGuides, billingTip } from "../shared/guides";
import { ReclaimLogs } from "../shared/reclaim";

const userTips = {
  balances: "每种额度现在一共还能用多少，括号里按来源分开。欠额是用户用超了的部分，下次发放额度时先补上。",
  allowances: "按周期自动发放的额度，来自订阅、月卡等。",
  buckets: "每一笔实际发到用户账上的额度，各有自己的到期时间；用户使用时先扣快到期的。",
  awards: "不经过付款、直接按某个商品发放的记录：免费试用、兑换码、运营发放、补偿。",
  usage: "用户每次使用收费功能的记录。用量是功能本身的数量（如 1200 token），扣减是按价格换算后扣掉的额度，欠额是额度不够时透支的部分。",
  quantity: "按商品发放几份，例如商品是 1 个月会员，填 3 就是 3 个月。留空按 1 份。",
  source: "运营发放：活动、合作等主动发放。补偿：因故障、投诉等给用户的补偿。两者只用于统计区分，效果相同。",
  reason: "只在后台显示，写清楚为什么发放，方便以后查账，如：工单 1234 服务中断补偿。",
};

const bucketKindLabels: Record<string, string> = billingQuotaBucketKindMeta.labels;

// ProductName 显示商品名并链接到商品详情；没有查看商品的权限时只显示 ID。
function ProductName({ id }: { id: string }) {
  const can = useCan("billing_catalog:read");
  const { data } = useQuery({ ...billingProductQuery(id), enabled: can });
  if (!can || !data?.title) return <span className="font-mono text-xs">{id}</span>;
  return (
    <Link to="/billing/products/$id" params={{ id }} className="hover:underline">
      {data.title}
    </Link>
  );
}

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
        <p className="mt-2 text-sm text-muted-foreground">
          用户 ID 可以从订单、订阅、退款列表的“用户 ID”一列复制，点那里的链接也能直接打开。
        </p>
      </CardContent>
    </Card>
  );
}

function ReasonDialog({
  title,
  description,
  done,
  submit,
}: {
  title: string;
  description: string;
  done: string;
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
      toast.add({ title: done });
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
      submitText={title}
      form={form}
      open={dialog.open}
      onOpenChange={dialog.onOpenChange}
      onOpen={() => form.reset()}
    >
      <form.AppField name="reason">
        {(f) => <f.TextareaField label="原因" tip="只在后台显示，写清楚为什么这样做，方便以后查账。" />}
      </form.AppField>
    </FormDialog>
  );
}

function GrantDialog({ userId }: { userId: string }) {
  const dialog = useDialog();
  const create = useCreateAward();
  const key = useRef("");
  const [q, setQ] = useState("");
  const canPick = useCan("billing_catalog:read");
  const { data: products } = useQuery({
    ...billingProductsQuery({ status: ["active"], q: q.trim() || undefined }),
    enabled: canPick && dialog.open,
  });
  const schema = billingAwardCreateRequestMeta.form;
  const blank = { user_id: userId, product_id: "", quantity: "", source: "admin", reason: "" };
  const form = useAppForm({
    defaultValues: blank,
    validators: { onSubmit: schema },
    onSubmit: async ({ value }) => {
      await create.mutateAsync({ key: key.current, body: schema.parse(value) });
      dialog.close();
      toast.add({ title: "已发放，用户现在就能使用" });
    },
  });
  return (
    <FormDialog
      trigger={<Button>发放权益</Button>}
      title="发放权益"
      description="不经过付款，直接把一个商品的档位、功能和额度发给这个用户。只能发放已发布的商品；发放后可以在下方“授予记录”里收回。"
      submitText="发放"
      form={form}
      open={dialog.open}
      onOpenChange={dialog.onOpenChange}
      onOpen={() => {
        key.current = crypto.randomUUID();
        setQ("");
        form.reset(blank);
      }}
    >
      {canPick ? (
        <div className="space-y-2">
          <form.AppField name="product_id">
            {(f) => (
              <f.SelectField
                label="商品"
                tip="用户会得到这个商品设置的全部档位、功能和额度，和付款购买一样。下拉里只有已发布的商品，商品多时先在下面输入名称或编码缩小范围。"
                options={(products?.items ?? []).map((p) => ({ value: p.id, label: `${p.title}（${p.code}）` }))}
              />
            )}
          </form.AppField>
          <Input value={q} onChange={(e) => setQ(e.target.value)} placeholder="找不到商品？输入名称或编码搜索" aria-label="搜索商品" />
        </div>
      ) : (
        <form.AppField name="product_id">
          {(f) => <f.TextField label="商品 ID" tip="你没有查看商品的权限，请向有权限的同事要商品 ID（商品详情页地址里的那一串）。" />}
        </form.AppField>
      )}
      <form.AppField name="quantity">{(f) => <f.NumberField label="份数" tip={userTips.quantity} placeholder="1" />}</form.AppField>
      <form.AppField name="source">
        {(f) => (
          <f.SelectField
            label="类型"
            tip={userTips.source}
            options={enumOptions(billingAwardSourceMeta).filter((o) => o.value === "admin" || o.value === "compensation")}
          />
        )}
      </form.AppField>
      <form.AppField name="reason">{(f) => <f.TextareaField label="发放原因" tip={userTips.reason} />}</form.AppField>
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
    { header: "额度", cell: ({ row }) => row.original.key },
    { header: "种类", cell: ({ row }) => <EnumCell value={row.original.kind} labels={billingQuotaBucketKindMeta.labels} /> },
    {
      header: "发放 / 剩余",
      cell: ({ row }) => <span className="whitespace-nowrap">{`${row.original.granted} / ${row.original.remaining}`}</span>,
    },
    { header: "来源", cell: ({ row }) => <SourceLink type={row.original.source_type} id={row.original.source_id} /> },
    { header: "到期", cell: ({ row }) => (row.original.expires_at ? <DateTimeCell value={row.original.expires_at} /> : "永不过期") },
    { header: "作废时间", cell: ({ row }) => (row.original.revoked_at ? <DateTimeCell value={row.original.revoked_at} /> : "—") },
  ];
  if (canRevokeBucket)
    bucketColumns.push({
      header: "操作",
      cell: ({ row }) =>
        row.original.remaining > 0 && !row.original.revoked_at ? (
          <ReasonDialog
            title="作废剩余额度"
            description="只作废这一笔额度里还没用的部分，已经用掉的不受影响；如果是每个周期发放的额度，下个周期照常发放。"
            done="剩余额度已作废"
            submit={(reason) => revokeBucket.mutateAsync({ id: row.original.id, reason })}
          />
        ) : null,
    });
  const awardColumns: DataTableColumn<Award>[] = [
    { header: "类型", cell: ({ row }) => <EnumCell value={row.original.source} labels={billingAwardSourceMeta.labels} /> },
    { header: "商品", cell: ({ row }) => <ProductName id={row.original.product_id} /> },
    { header: "份数", cell: ({ row }) => row.original.quantity },
    { header: "原因", cell: ({ row }) => row.original.reason || "—" },
    { header: "发放时间", cell: ({ row }) => <DateTimeCell value={row.original.created_at} /> },
    {
      header: "收回",
      cell: ({ row }) =>
        row.original.revoked_at ? (
          <span>
            <DateTimeCell value={row.original.revoked_at} />
            {row.original.revoke_reason ? `：${row.original.revoke_reason}` : ""}
          </span>
        ) : (
          "—"
        ),
    },
  ];
  if (canGrant)
    awardColumns.push({
      header: "操作",
      cell: ({ row }) =>
        !row.original.revoked_at ? (
          <ReasonDialog
            title="收回授予"
            description="这次授予带来的档位和功能立即结束，剩余额度作废；已经用掉的不追回。"
            done="已收回"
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
      <SegmentsCard segments={entitlements.segments} showSource />
      <Card>
        <CardHeader>
          <CardTitle>
            <TitleWithTip tip={userTips.balances}>额度余额</TitleWithTip>
          </CardTitle>
        </CardHeader>
        <CardContent className="space-y-3 text-sm">
          {quota.balances.map((b) => (
            <div key={b.key}>
              <span className="font-medium">{b.key}</span>：可用 {b.total}
              {b.by_kind.length > 0 && (
                <span className="text-muted-foreground">
                  （{b.by_kind.map((k) => `${bucketKindLabels[k.kind] ?? k.kind} ${k.amount}`).join("，")}）
                </span>
              )}
              {b.debt > 0 && <span className="text-amber-700">，欠额 {b.debt}</span>}
              {b.next_expiry && (
                <span className="text-muted-foreground">
                  ；最近 <DateTimeCell value={b.next_expiry.at} /> 到期 {b.next_expiry.amount}
                </span>
              )}
            </div>
          ))}
          {quota.allowances.length > 0 && (
            <div className="space-y-1 pt-2">
              <div className="flex items-center gap-1.5 font-medium">
                按周期发放
                <InfoTip label="按周期发放的说明">{userTips.allowances}</InfoTip>
              </div>
              {quota.allowances.map((a) => (
                <div key={a.id}>
                  {a.key}：{allowanceText(a)}，
                  {allowanceEnded(a) ? (
                    <>
                      已于 <DateTimeCell value={a.ends_at} /> 停止
                    </>
                  ) : (
                    <>
                      下次 <DateTimeCell value={a.next_at} />
                      {a.ends_at && (
                        <>
                          ，到 <DateTimeCell value={a.ends_at} /> 停止
                        </>
                      )}
                    </>
                  )}
                  {"，来自"}
                  <SourceLink type={a.source_type} id={a.source_id} />
                </div>
              ))}
            </div>
          )}
          {quota.debts.length > 0 && (
            <div className="space-y-1 pt-2">
              <div className="font-medium">还没补上的欠额</div>
              {quota.debts.map((d) => (
                <div key={d.usage_id}>
                  {d.key}：欠 {d.amount}，还差 {d.remaining}（<DateTimeCell value={d.created_at} /> 产生）
                </div>
              ))}
            </div>
          )}
          {quota.balances.length + quota.allowances.length + quota.debts.length === 0 && (
            <span className="text-muted-foreground">这个用户没有任何额度</span>
          )}
        </CardContent>
      </Card>
      <div>
        <h2 className="mb-3 font-medium">
          <TitleWithTip tip={userTips.buckets}>每一笔额度</TitleWithTip>
        </h2>
        <FilterBar>
          <BoolFilter
            label="只看有剩余且未收回"
            value={filters.remaining_only ?? true}
            onChange={(remaining_only) => onChange({ ...filters, remaining_only, bucket_page: undefined })}
          />
        </FilterBar>
        <DataTable
          columns={bucketColumns}
          data={buckets.items}
          getRowId={(v) => v.id}
          empty={(filters.remaining_only ?? true) ? "没有还能用的额度" : "没有额度"}
        />
        <PagePager
          page={filters.bucket_page ?? 1}
          size={listBillingUserBucketsMeta.pageSize}
          total={buckets.total}
          totalCapped={buckets.total_capped}
          onChange={(page) => onChange({ ...filters, bucket_page: page })}
        />
      </div>
      <div>
        <h2 className="mb-3 font-medium">
          <TitleWithTip tip={userTips.awards}>授予记录</TitleWithTip>
        </h2>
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
          <CardTitle>
            <TitleWithTip tip={userTips.usage}>使用记录</TitleWithTip>
          </CardTitle>
        </CardHeader>
        <CardContent>
          <DataTable
            columns={[
              { header: "计量项", cell: ({ row }) => row.original.meter },
              { header: "用量", cell: ({ row }) => row.original.quantity },
              { header: "扣减额度", cell: ({ row }) => `${row.original.key} ${row.original.amount}` },
              { header: "欠额", cell: ({ row }) => row.original.overdraft || "—" },
              { header: "发生时间", cell: ({ row }) => <DateTimeCell value={row.original.occurred_at} /> },
            ]}
            data={usages?.items}
            getRowId={(v) => v.usage_id}
            empty="还没有使用记录"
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
      {entitlements.reclaim_logs.length > 0 && <ReclaimLogs logs={entitlements.reclaim_logs} />}
    </div>
  );
}
