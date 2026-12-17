import { useQuery, useSuspenseQuery } from "@tanstack/react-query";
import { useRef } from "react";

import {
  billingAwardCreateRequestMeta,
  billingAwardSourceMeta,
  billingOwnershipMeta,
  billingRevokeRequestMeta,
  billingSubscriptionStatusMeta,
  billingWaitingForMeta,
  listBillingUserAwardsMeta,
  listBillingUserMembershipChangesMeta,
  listBillingUserSegmentsMeta,
} from "@/api/meta.gen";
import { DataTable, PagePager, type DataTableColumn } from "@/components/data-table";
import { DateTimeCell, EnumCell } from "@/components/data-table/cells";
import { useAppForm } from "@/components/form";
import { TitleWithTip } from "@/components/info-tip";
import { GuardedLink } from "@/components/guarded-link";
import { DescriptionItem, DescriptionList, FormDialog, useFormOpen } from "@/components/overlay";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { toast } from "@/components/ui/toast";
import { enumOptions } from "@/lib/enum-options";
import { newIdempotencyKey } from "@/lib/idempotency";
import { formatPeriod } from "@/lib/period";
import { useCan } from "@/lib/session";

import {
  billingUserAwardsQuery,
  billingUserChangesQuery,
  billingUserMembershipQuery,
  billingUserSegmentsQuery,
  type Award,
  type AwardFilters,
  type UserChangeFilters,
  type UserSegmentFilters,
  useCreateAward,
  useRevokeAward,
} from "../queries";
import { type DefinitionsView, missing, only, useDefinitions, withCurrent } from "../shared/definitions";
import { billingGuides, billingTip } from "../shared/guides";
import { ChangesCard, formatSeconds, SegmentsCard, SegmentsTable, termLength } from "../shared/membership";

const userTips = {
  level: "用户现在是哪一级会员。同一时间只有一个级别生效。",
  validUntil: "到这个时间级别会变化（到期、或排在后面的时长接上）。订阅正常续费时以 Apple 的续费为准。",
  current: "正在生效的那一段会员：来自哪笔购买、授予或订阅，到什么时候。",
  queued: (
    <>
      <p>已经得到、但还没开始用的会员时长，按“级别从高到低、同级按得到的先后”排队，前面的用完就接上。</p>
      <p>用户有订阅时，会员卡和授予排在订阅结束之后；用户拿到更高级别时，较低级别的剩余部分排到后面，不会丢。</p>
    </>
  ),
  subscriptions: "用户在 Apple 的自动续费订阅。订阅期间用户买不了会员卡、兑换码和试用；员工发放的会员排在订阅结束之后。",
  awards: "不经过付款、直接给用户的会员：免费试用、兑换码、运营发放、补偿和业务发放。没用完的可以收回。",
  awardStatus:
    "未用完：正在用或还在排队，可以收回。已用完：时长已经到期，收回不会再改变会员，所以不能收回。已收回：员工收回，或兑换码批次作废时一起收回。",
  levelInput: "给用户哪一级会员。",
  duration: (
    <>
      <p>给多长时间，例如 7 天、1 个月，最长 10 年。</p>
      <p>用户现在是更高级别时，这段时长排在后面，等前面的用完再开始；用户有订阅时，不论级别都排在订阅结束之后。不会丢。</p>
    </>
  ),
  source: "运营发放：活动、合作等主动发放。补偿：因故障、投诉等给用户的补偿。两者只用于统计区分，效果相同。",
  reason: "只在后台显示，写清楚为什么发放，方便以后查账，如：工单 1234 服务中断补偿。",
};

function RevokeAwardDialog({ id }: { id: string }) {
  const dialog = useFormOpen();
  const revoke = useRevokeAward();
  const schema = billingRevokeRequestMeta.form;
  const form = useAppForm({
    defaultValues: { reason: "" },
    validators: { onSubmit: schema },
    onSubmit: async ({ value }) => {
      await revoke.mutateAsync({ id, reason: schema.parse(value).reason });
      dialog.close();
      toast.add({ title: "已收回" });
    },
  });
  return (
    <FormDialog
      trigger={
        <Button variant="outline" size="sm">
          收回授予
        </Button>
      }
      title="收回授予"
      description="这次授予的会员时长收回：正在用的立即结束，还在排队的去掉，后面的时长往前接上。已经用过的不追回。"
      submitText="收回授予"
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

function grantDefaults(userId: string, defs: DefinitionsView) {
  return { user_id: userId, level: only(defs.levelOptions), duration: "P7D", source: "admin", reason: "" };
}

function GrantDialog({ userId }: { userId: string }) {
  const dialog = useFormOpen();
  const create = useCreateAward();
  const defs = useDefinitions();
  const key = useRef("");
  const schema = billingAwardCreateRequestMeta.form;
  const fields = billingAwardCreateRequestMeta.fields;
  const form = useAppForm({
    defaultValues: grantDefaults(userId, defs),
    validators: { onSubmit: schema },
    onSubmit: async ({ value }) => {
      await create.mutateAsync({ key: key.current, body: schema.parse(value) });
      dialog.close();
      toast.add({ title: "已发放", description: "用户现在没有更高级别或订阅时立即生效，否则排在后面，可以在“排队的时长”里看到。" });
    },
  });
  return (
    <FormDialog
      trigger={<Button>发放会员</Button>}
      title="发放会员"
      description="不经过付款，直接给这个用户一段会员时长。发放后可以在下方“授予记录”里收回。"
      submitText="发放"
      form={form}
      open={dialog.open}
      onOpenChange={dialog.onOpenChange}
      loading={!defs.loaded}
      onOpen={() => {
        key.current = newIdempotencyKey();
        form.reset(grantDefaults(userId, defs));
      }}
    >
      <form.Subscribe selector={(state) => state.values.level}>
        {(level) => (
          <div className="grid gap-4 @md:grid-cols-2">
            <form.AppField name="level">
              {(f) => (
                <f.SelectField
                  label={fields.level.title}
                  tip={userTips.levelInput}
                  options={withCurrent(defs.levelOptions, level)}
                  description={defs.levelOptions.length === 0 ? missing("会员级别") : undefined}
                />
              )}
            </form.AppField>
            <form.AppField name="duration">
              {(f) => <f.PeriodField label={fields.duration.title} tip={userTips.duration} defaultUnit="D" placeholder="7" />}
            </form.AppField>
          </div>
        )}
      </form.Subscribe>
      <form.AppField name="source">
        {(f) => (
          <f.SelectField
            label="类型"
            tip={userTips.source}
            options={enumOptions(billingAwardSourceMeta).filter((o) => o.value === "admin" || o.value === "compensation")}
          />
        )}
      </form.AppField>
      <form.AppField name="reason">{(f) => <f.TextareaField label={fields.reason.title} tip={userTips.reason} />}</form.AppField>
    </FormDialog>
  );
}

export type UserMembershipFilters = {
  award_page?: AwardFilters["page"];
  segment_page?: UserSegmentFilters["page"];
  change_page?: UserChangeFilters["page"];
};

export function UserMembershipPage({
  id,
  filters,
  onChange,
}: {
  id: string;
  filters: UserMembershipFilters;
  onChange: (filters: UserMembershipFilters) => void;
}) {
  const { data: m } = useSuspenseQuery(billingUserMembershipQuery(id));
  // 三个列表各自加载、翻页时保留上一页：挂起读取会让整个页签在首次进入和每次翻页时变空。
  const awards = useQuery(billingUserAwardsQuery(id, { page: filters.award_page }));
  const segments = useQuery(billingUserSegmentsQuery(id, { page: filters.segment_page }));
  const changes = useQuery(billingUserChangesQuery(id, { page: filters.change_page }));
  const canGrant = useCan("billing_grant:write");
  const defs = useDefinitions();
  const awardColumns: DataTableColumn<Award>[] = [
    { header: "类型", cell: ({ row }) => <EnumCell value={row.original.source} labels={billingAwardSourceMeta.labels} /> },
    {
      header: "会员",
      cell: ({ row }) => (
        <span className="whitespace-nowrap">{`${defs.levelTitle(row.original.level)} · ${formatPeriod(row.original.duration)}`}</span>
      ),
    },
    { header: "原因", cell: ({ row }) => row.original.reason || "—" },
    { header: "发放时间", cell: ({ row }) => <DateTimeCell value={row.original.created_at} /> },
    {
      id: "status",
      header: () => <TitleWithTip tip={userTips.awardStatus}>状态</TitleWithTip>,
      cell: ({ row }) => {
        const a = row.original;
        if (a.revoked_at)
          return (
            <span>
              已收回 · <DateTimeCell value={a.revoked_at} />
              {a.revoke_reason ? `：${a.revoke_reason}` : ""}
            </span>
          );
        return a.used_up ? "已用完" : "未用完";
      },
    },
  ];
  if (canGrant)
    awardColumns.push({
      header: "操作",
      cell: ({ row }) => (!row.original.revoked_at && !row.original.used_up ? <RevokeAwardDialog id={row.original.id} /> : null),
    });
  return (
    <div className="flex flex-col gap-4">
      <div className="flex items-start justify-between gap-4">
        <div>
          <h2 className="text-lg font-medium">
            <TitleWithTip tip={billingTip("users")}>{billingGuides.users.title}</TitleWithTip>
          </h2>
          <p className="text-sm text-muted-foreground">{billingGuides.users.summary}</p>
        </div>
        {canGrant && <GrantDialog userId={id} />}
      </div>
      <Card>
        <CardHeader>
          <CardTitle>现在的会员</CardTitle>
        </CardHeader>
        <CardContent className="flex flex-col gap-4">
          <DescriptionList>
            <DescriptionItem label={<TitleWithTip tip={userTips.level}>级别</TitleWithTip>}>{defs.levelTitle(m.level)}</DescriptionItem>
            <DescriptionItem label={<TitleWithTip tip={userTips.validUntil}>级别保持到</TitleWithTip>}>
              {m.valid_until ? <DateTimeCell value={m.valid_until} /> : m.level > 0 ? "—" : "不是会员"}
            </DescriptionItem>
          </DescriptionList>
          {m.current.length > 0 && (
            <div className="flex flex-col gap-2">
              <h3 className="text-sm font-medium">
                <TitleWithTip tip={userTips.current}>正在生效</TitleWithTip>
              </h3>
              <SegmentsTable segments={m.current} showSource empty="" />
            </div>
          )}
          <div className="flex flex-col gap-2">
            <h3 className="text-sm font-medium">
              <TitleWithTip tip={userTips.queued}>排队的时长</TitleWithTip>
            </h3>
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>级别</TableHead>
                  <TableHead>时长</TableHead>
                  <TableHead>预计开始</TableHead>
                  <TableHead>预计结束</TableHead>
                  <TableHead>在等什么</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {m.queued.map((q) => (
                  <TableRow key={q.term.id}>
                    <TableCell>{defs.levelTitle(q.term.level)}</TableCell>
                    <TableCell className="whitespace-nowrap">
                      {q.term.remaining_seconds !== undefined ? `剩余 ${formatSeconds(q.term.remaining_seconds)}` : termLength(q.term)}
                    </TableCell>
                    <TableCell>
                      <DateTimeCell value={q.starts_at} />
                    </TableCell>
                    <TableCell>
                      <DateTimeCell value={q.ends_at} />
                    </TableCell>
                    <TableCell className="whitespace-nowrap">
                      <EnumCell value={q.waiting_for} labels={billingWaitingForMeta.labels} />
                    </TableCell>
                  </TableRow>
                ))}
                {m.queued.length === 0 && (
                  <TableRow>
                    <TableCell colSpan={5} className="text-muted-foreground">
                      没有排队的时长
                    </TableCell>
                  </TableRow>
                )}
              </TableBody>
            </Table>
          </div>
          {m.subscriptions.length > 0 && (
            <div className="flex flex-col gap-2">
              <h3 className="text-sm font-medium">
                <TitleWithTip tip={userTips.subscriptions}>订阅</TitleWithTip>
              </h3>
              {m.subscriptions.map((s) => (
                <div key={s.id} className="flex flex-wrap items-center gap-2 text-sm">
                  <GuardedLink to="/billing/subscriptions/$id" params={{ id: s.id }} className="hover:underline">
                    {s.product_code}
                  </GuardedLink>
                  <EnumCell value={s.status} labels={billingSubscriptionStatusMeta.labels} />
                  <EnumCell value={s.ownership} labels={billingOwnershipMeta.labels} />
                  <span className="text-muted-foreground">
                    {s.auto_renew ? "自动续费，" : "已关闭自动续费，"}当前周期到 <DateTimeCell value={s.current_period_end} />
                  </span>
                </div>
              ))}
            </div>
          )}
        </CardContent>
      </Card>
      <div>
        <h2 className="mb-3 font-medium">
          <TitleWithTip tip={userTips.awards}>授予记录</TitleWithTip>
        </h2>
        <DataTable
          columns={awardColumns}
          data={awards.data?.items}
          loading={awards.isLoading}
          getRowId={(v) => v.id}
          empty="没有授予记录"
        />
        <PagePager
          page={filters.award_page ?? 1}
          size={listBillingUserAwardsMeta.pageSize}
          total={awards.data?.total ?? 0}
          totalCapped={awards.data?.total_capped ?? false}
          onChange={(page) => onChange({ ...filters, award_page: page })}
        />
      </div>
      <SegmentsCard
        segments={segments.data?.items ?? []}
        loading={segments.isLoading}
        title="全部时段"
        showSource
        empty="还没有过会员"
        footer={
          <PagePager
            page={filters.segment_page ?? 1}
            size={listBillingUserSegmentsMeta.pageSize}
            total={segments.data?.total ?? 0}
            totalCapped={segments.data?.total_capped ?? false}
            onChange={(page) => onChange({ ...filters, segment_page: page })}
          />
        }
      />
      <ChangesCard
        changes={changes.data?.items ?? []}
        loading={changes.isLoading}
        footer={
          <PagePager
            page={filters.change_page ?? 1}
            size={listBillingUserMembershipChangesMeta.pageSize}
            total={changes.data?.total ?? 0}
            totalCapped={changes.data?.total_capped ?? false}
            onChange={(page) => onChange({ ...filters, change_page: page })}
          />
        }
      />
    </div>
  );
}
