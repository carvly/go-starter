import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import type { ReactNode } from "react";

import { billingIssueKindMeta, billingIssueStatusMeta, billingNotificationStatusMeta, billingSourceTypeMeta } from "@/api/meta.gen";
import { DateTimeCell, EnumCell } from "@/components/data-table/cells";
import { SelectFilter } from "@/components/filters";
import { TitleWithTip } from "@/components/info-tip";
import { formatPeriod } from "@/lib/period";
import { useCan } from "@/lib/session";

import { billingChannelsQuery, type Issue, type Notification } from "../queries";

// 订单与售后各页共用的显示换算：接口里的编码值在这里换成管理员看得懂的说法。

// useChannelTitle 把渠道编码换成显示名（支付宝、微信支付……），渠道列表还没取到或不认识时原样显示。
export function useChannelTitle() {
  const { data } = useQuery(billingChannelsQuery());
  return (name: string) => data?.items.find((c) => c.name === name)?.title ?? name;
}

// useChannel 是渠道的定义（能不能在后台退款、退款说明等），渠道列表还没取到或不认识时为 undefined。
export function useChannel(name: string) {
  const { data } = useQuery(billingChannelsQuery());
  return data?.items.find((c) => c.name === name);
}

export function ChannelFilter({ value, onChange }: { value: string | undefined; onChange: (v: string | undefined) => void }) {
  const { data } = useQuery(billingChannelsQuery());
  const options = (data?.items ?? []).map((c) => ({ value: c.name, label: c.title }));
  if (value && !options.some((o) => o.value === value)) options.push({ value, label: value });
  return <SelectFilter label="渠道" options={options} value={value} onChange={onChange} />;
}

// UserRef、ProductRef 在有权限打开目标页时显示成链接，没有权限时只显示文字，避免点进去看到无权限页。
export function UserRef({ id }: { id: string }) {
  const can = useCan("billing_quota:read");
  if (!can) return <span className="font-mono text-xs">{id}</span>;
  return (
    <Link to="/billing/users/$id" params={{ id }} className="font-mono text-xs hover:underline">
      {id}
    </Link>
  );
}

export function ProductRef({ id, code }: { id: string; code: string }) {
  const can = useCan("billing_catalog:read");
  if (!can || !id) return <span>{code}</span>;
  return (
    <Link to="/billing/products/$id" params={{ id }} className="hover:underline">
      {code}
    </Link>
  );
}

const paymentScenes: Record<string, string> = {
  native: "扫码支付",
  jsapi: "微信内支付",
  h5: "手机浏览器支付",
  app: "App 内支付",
  page: "电脑网页支付",
  wap: "手机网页支付",
  miniprogram_ios: "小程序（iPhone，经 Apple 支付）",
  miniprogram_other: "小程序",
};

export function paymentSceneText(scene: string | undefined): string {
  return scene ? (paymentScenes[scene] ?? scene) : "—";
}

const sourceLabels: Record<string, string> = billingSourceTypeMeta.labels;

// SourceLink 显示权益或额度从哪来：订单、订阅链接到详情，其余只写来源类型。
export function SourceLink({ type, id }: { type: string; id: string }) {
  const label = sourceLabels[type] ?? type;
  if (type === "order")
    return (
      <Link to="/billing/orders/$id" params={{ id }} className="hover:underline">
        {label}
      </Link>
    );
  if (type === "subscription")
    return (
      <Link to="/billing/subscriptions/$id" params={{ id }} className="hover:underline">
        {label}
      </Link>
    );
  return <span>{label}</span>;
}

// allowanceText 把发放计划写成一句话，如"每 1 个月发 100，已发 3 期"。
export function allowanceText(a: { amount: number; per: string; issued: number; suspended?: boolean }) {
  return `每 ${formatPeriod(a.per) || a.per}发 ${a.amount}，已发 ${a.issued} 期${a.suspended ? "（已暂停）" : ""}`;
}

// allowanceEnded 是发放计划已经停止（到期或被收回）：停止后不再有“下次发放”。
export function allowanceEnded(a: { ends_at?: string }, now = Date.now()): boolean {
  return !!a.ends_at && new Date(a.ends_at).getTime() <= now;
}

const causeLabels: Record<string, string> = {
  refund: "退款",
  subscription: "订阅状态变化",
  award_revoke: "收回授予",
  bucket_revoke: "作废剩余额度",
  redeem_batch_void: "作废兑换码批次",
};

export function CauseLink({ type, id }: { type: string; id: string }) {
  const label = causeLabels[type] ?? type;
  if (type === "refund")
    return (
      <Link to="/billing/refunds/$id" params={{ id }} className="hover:underline">
        {label}
      </Link>
    );
  if (type === "redeem_batch_void")
    return (
      <Link to="/billing/redeem/$id" params={{ id }} className="hover:underline">
        {label}
      </Link>
    );
  return <span>{label}</span>;
}

type IssueKind = (typeof billingIssueKindMeta.values)[number];

// issueHelp 是每种待处理的含义和管理员该做什么。
export const issueHelp: Record<IssueKind, ReactNode> = {
  notification_failed:
    "渠道发来的付款或退款消息没能对上订单（如金额不符、找不到订单）。打开订单核对渠道后台的实际支付情况，必要时在渠道后台退款，处理完标记已处理。",
  payment_mismatch:
    "向渠道核对时发现实际支付与订单不符（渠道、应用、金额或币种不同），这笔钱没有入账、用户没有拿到权益。到渠道后台核实后，退款或联系用户。",
  duplicate_payment: "同一个订单被付了两次，后付的那一笔需要退回给用户。到渠道后台退还多付的那笔，处理完标记已处理。",
  ineligible_payment:
    "用户付款时已经不满足购买条件（如付款前已买了更高档位），没有发放，系统已自动发起全额退款。到退款页确认退款成功即可。",
  refund_failed: "渠道退款失败。打开退款单查看失败原因，在渠道后台处理或重新发起退款。",
  refund_blocked: "退款暂时发不出去，通常是商户在渠道的余额不足。补足余额后系统会自动重试，不需要重新发起。",
  refund_abnormal: "渠道退款异常（如用户的银行卡已注销），需要在渠道的商户平台人工处理，处理后退款单状态会自动更新。",
  refund_unavailable:
    "需要退款，但这个渠道不能在后台退款或已停用。打开订单，按页面上的退款说明到渠道后台退款，退完把这条标记为已处理。渠道会通知退款结果的（如小程序虚拟支付），系统会自动记一笔退款并收回权益，但这条提醒仍要手动标记。",
  order_check_failed:
    "系统定时向支付渠道核对这笔订单（过期关单、向渠道确认发货）已经多次没有结果，还在自动重试，但间隔越来越长。打开订单点“同步订单”看是否恢复；一直失败时联系技术人员检查渠道配置。恢复后标记已处理。",
  duplicate_subscription:
    "同一个用户在同一组订阅里有重复订阅，可能被重复扣费。联系用户在 App Store 取消其中一个，必要时引导用户向 Apple 申请退款。",
  store_product_unmapped:
    "用户在 App Store 买的产品没有对应的上架项，没有发放。到商品页给对应商品添加上架项，填好 App Store 产品 ID，再到订阅或订单页点“同步”。",
  ownership_conflict:
    "这笔 Apple 交易和别的账号的订单或订阅冲突（可能是同一个 Apple ID 登录了多个账号），没有发放。联系用户确认后人工处理。",
  subscription_sync_failed:
    "超过 24 小时没能从 Apple 取到这个订阅的最新状态。打开订阅点“同步”；一直失败时联系技术人员检查 Apple 接入配置。",
  deleted_user_transaction: "已注销的用户又产生了新的交易，只记录了订单和退款，不会恢复权益。按需联系用户或通过渠道退款。",
};

export function issueTip(kind: string): ReactNode {
  return issueHelp[kind as IssueKind] ?? null;
}

// RelatedIssues 是详情页里和这条记录相关的待处理与渠道通知。
export function RelatedIssues({ issues, notifications }: { issues: Issue[]; notifications: Notification[] }) {
  return (
    <div className="space-y-3 text-sm">
      {issues.map((i) => (
        <div key={i.id} className="flex flex-col gap-1">
          <div className="flex items-center gap-2">
            <TitleWithTip tip={issueTip(i.kind)}>
              <EnumCell value={i.kind} labels={billingIssueKindMeta.labels} />
            </TitleWithTip>
            <EnumCell value={i.status} labels={billingIssueStatusMeta.labels} />
            <span className="text-muted-foreground">
              <DateTimeCell value={i.created_at} />
            </span>
          </div>
          <div className="whitespace-pre-wrap text-muted-foreground">{i.detail}</div>
          {i.resolution && <div>处理说明：{i.resolution}</div>}
        </div>
      ))}
      {notifications.map((n) => (
        <div key={n.id} className="flex items-center gap-2">
          <Link to="/billing/notifications/$id" params={{ id: n.id }} className="hover:underline">
            渠道通知{n.notification_type ? ` ${n.notification_type}` : ""}
          </Link>
          <EnumCell value={n.status} labels={billingNotificationStatusMeta.labels} />
          <span className="text-muted-foreground">
            <DateTimeCell value={n.received_at} />
          </span>
          {n.error && <span className="text-muted-foreground">失败原因：{n.error}</span>}
        </div>
      ))}
      {issues.length + notifications.length === 0 && <span className="text-muted-foreground">没有需要处理的问题，也没有收到渠道通知</span>}
    </div>
  );
}
