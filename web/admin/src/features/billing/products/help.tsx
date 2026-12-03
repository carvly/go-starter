import type { ReactNode } from "react";

import { billingBucketKindMeta, billingRefundPolicyMeta } from "@/api/meta.gen";
import { formatPeriod } from "@/lib/period";

import type { Channel, Grant, Listing } from "../queries";

// 商品与上架项页面上字段的说明（ⓘ）和展示文字。写给运营看：说清是什么、对用户有什么影响、怎么填，不出现开发用语。

function List({ children }: { children: ReactNode }) {
  return <ul className="list-disc space-y-1 pl-5">{children}</ul>;
}

// timed 是有计费周期、能给档位的商品类型。
export const timed = (kind: string) => kind === "subscription" || kind === "non_renewing";

export const productTips = {
  code: (
    <>
      <p>商品的唯一标识，开发对接、对账时用它找到这个商品，例如 pro_monthly、credits_100。</p>
      <p>只能用小写字母、数字和下划线，以字母开头。发布后不能再改。</p>
    </>
  ),
  title: "用户在购买页看到的商品名，例如“专业版月卡”。",
  description: "用户在购买页看到的介绍，可以不填。",
  kind: (
    <List>
      <li>订阅：自动续费，每个周期自动扣款（目前只能通过 Apple 应用内购买销售）。</li>
      <li>月卡：买一次得到一段时长，到期不自动续费；季卡、年卡也选它，用“计费周期”区分。</li>
      <li>消耗型：可以反复购买，例如加油包、充值。</li>
      <li>买断：一次购买永久拥有某个功能，已拥有的用户不能重复购买。</li>
    </List>
  ),
  period: (
    <>
      <p>订阅、月卡每买一次得到多长时间，例如 1 个月、3 个月、1 年。</p>
      <p>同一档位连续购买时，新买的时长接在原来的到期时间之后。</p>
    </>
  ),
  status: (
    <List>
      <li>草稿：还在配置，用户看不到。草稿可以随意修改。</li>
      <li>已发布：可以售卖；还要添加并上架至少一个上架项，用户才能买到。发布后编码、类型、计费周期和权益不能再改，要改就新建商品。</li>
      <li>已归档：不再售卖，已买到的用户不受影响。</li>
    </List>
  ),
  grants: (
    <>
      <p>用户买了这个商品得到什么。可以组合多项，例如“专业版档位 + 每月 1000 次额度”。</p>
      <List>
        <li>档位：会员等级，例如基础版、专业版。只有订阅和月卡能给，且必须给一项。</li>
        <li>功能开关：开通某个单项功能，例如导出 PDF。</li>
        <li>额度：可以消耗的次数或点数，例如 credits。</li>
      </List>
    </>
  ),
  tierGroup: (
    <>
      <p>一组互相替代的会员等级的名字，例如 plan（基础版、专业版、旗舰版都属于 plan）。</p>
      <p>同一个用户在同一组里同时只按最高的那一级生效。和开发约定好名字后保持不变。</p>
    </>
  ),
  tierLevel: "这一组里的第几级，数字越大级别越高，例如基础版 1、专业版 2、旗舰版 3。",
  featureKey: "要开通的功能的名字，由开发提供，例如 export_pdf。产品功能按这个名字判断用户有没有开通。",
  featureDuration: (
    <>
      <p>开通多久。不填表示永久。</p>
      <p>只有消耗型商品能设；订阅、月卡的功能跟着会员时长走；买断商品的功能一定是永久的。</p>
    </>
  ),
  quotaKey: (
    <>
      <p>额度的名字，由开发提供，例如 credits。</p>
      <p>“用量计费”里按这个名字扣额度，所以同一种额度在所有商品里要用同一个名字。</p>
    </>
  ),
  quotaAmount: "每次发放多少额度。",
  quotaKind: (
    <List>
      <li>加油包：一次性的一笔额度，可以设有效期，过期作废。</li>
      <li>充值：一次性的一笔额度，永不过期。只有消耗型商品能卖充值。</li>
    </List>
  ),
  quotaPer: (
    <>
      <p>订阅、月卡的额度按周期发放，例如“每 1 个月发 1000”，每个周期开始时发新的一笔，上个周期没用完的清零。</p>
      <p>计费周期要是它的整数倍，例如年卡可以每月发放，按月的不能配按周的。</p>
    </>
  ),
  quotaValidFor: "这笔额度发放后多久内有效，过期作废。不填表示永不过期。",
  onRefund: (
    <>
      <p>用户退款成功后，这项权益怎么处理。不选时按默认处理。已经用掉的额度不会追回。</p>
      <List>
        <li>收回（档位、功能开关的默认）：全额退款时立即失效；部分退款时保留。</li>
        <li>保留：退款后照常可用。</li>
        <li>剩余作废（额度的默认）：全额退款时还没用的额度作废；部分退款时保留。</li>
        <li>按比例扣减：全额退款时剩余作废；部分退款时按退款比例扣掉一部分剩余额度。</li>
        <li>按退款折算（充值固定用它）：按退款金额占实付的比例扣减剩余额度。</li>
      </List>
    </>
  ),
  purchaseRequires: "只有已经达到某个会员等级的用户才能买，例如只卖给专业版及以上的用户的加油包。不设表示所有人都能买。",
  trial: (
    <>
      <p>用户不付款先免费用一段时间，权益和购买后一样。每个用户在同一档位组只能试用一次。</p>
      <p>已经是同级或更高级会员的用户不能试用。</p>
    </>
  ),
  trialRules: "进一步限制谁能试用，例如只给新用户。填写开发登记好的规则名（如 new_user），不填表示没试用过的用户都可以。",
} satisfies Record<string, ReactNode>;

export const listingTips = {
  what: (
    <>
      <p>上架项决定这个商品在哪里卖、卖多少钱、给哪些用户看。</p>
      <p>同一个商品可以有多个上架项，例如“微信支付 ¥30，给安卓和网页”和“Apple 应用内购买，给 iOS”。用户买到的东西都一样，由商品决定。</p>
      <p>只有“已上架”、在上下架时间内、渠道已开通的上架项，用户才能看到和购买。</p>
    </>
  ),
  channel: (
    <>
      <p>用户用什么付款。只列出能卖这种商品类型的渠道。</p>
      <p>标着“未开通”的渠道还没配置收款账号，可以先配好上架项，开通后才会出现在购买页。</p>
    </>
  ),
  priceSource: (
    <List>
      <li>我方定价：价格写在这里，用户按这里的价格付款，可以用优惠。</li>
      <li>渠道定价：价格在渠道的后台设置（如 App Store Connect），这里不填价格，以渠道实际收款为准。</li>
    </List>
  ),
  channelApp: "在哪个 App 里卖。Apple 填 App 的 Bundle ID（例如 com.example.app），要和服务端配置的一致。",
  storeProductId: "这个商品在 App Store Connect 里的产品 ID（例如 com.example.pro.monthly），用户在 Apple 购买后靠它对应到这个商品。",
  prices: "每个币种一个价格，用户按自己的币种付款。渠道只收列出的币种。",
  status: (
    <List>
      <li>草稿：还在配置，用户看不到。</li>
      <li>已上架：在上下架时间内对用户可见、可以购买。</li>
      <li>已下架：用户看不到，已买到的不受影响。</li>
    </List>
  ),
  startsAt: "从这个时间起开始卖，不填表示保存为已上架后立即开始。",
  endsAt: "到这个时间自动停止售卖，不填表示一直卖。适合限时活动。",
  sort: "购买页里的显示顺序，数字小的排在前面。",
  audience: (
    <>
      <p>哪些用户能看到这个上架项。每一项都不填表示不限。</p>
      <p>iOS App 内只能用 Apple 应用内购买卖数字商品，微信支付、支付宝的上架项不会在 iOS App 里出现（iPhone 上的浏览器不受影响）。</p>
    </>
  ),
  platforms: "用户在哪个端：安卓 App、iOS App、鸿蒙 App、网页、微信小程序等。",
  os: "只对小程序、小游戏有用：它们运行在哪个手机系统上。App 和网页不用填。",
  versions: "只给这个版本范围内的 App、小程序看，例如新功能只给 2.0.0 及以上的版本。网页版没有版本号，设置了版本范围后网页端看不到。",
  regions: "只给这些国家或地区的用户看，填两位地区代码，例如 CN（中国大陆）、HK（中国香港）。",
} satisfies Record<string, ReactNode>;

export const platformOptions = [
  { value: "android", label: "安卓 App" },
  { value: "ios", label: "iOS App" },
  { value: "harmonyos", label: "鸿蒙 App" },
  { value: "web", label: "网页" },
  { value: "wechat-miniprogram", label: "微信小程序" },
];

export const osOptions = [
  { value: "ios", label: "iOS" },
  { value: "android", label: "安卓" },
  { value: "ohos", label: "鸿蒙" },
];

export const regionOptions = [
  { value: "CN", label: "中国大陆" },
  { value: "HK", label: "中国香港" },
  { value: "MO", label: "中国澳门" },
  { value: "TW", label: "中国台湾" },
  { value: "US", label: "美国" },
];

const refundLabels: Record<string, string> = billingRefundPolicyMeta.labels;

// defaultRefund 是不选退款策略时的默认值，与服务端补默认值的规则一致。
function defaultRefund(g: Pick<Grant, "type" | "kind">) {
  if (g.type !== "quota") return "revoke";
  return g.kind === "topup" ? "revoke_refunded" : "revoke_remaining";
}

export function refundText(g: Grant) {
  return g.on_refund ? refundLabels[g.on_refund] : `${refundLabels[defaultRefund(g)]}（默认）`;
}

// grantText 是一项权益的白话描述，例如“plan 第 2 级”“credits 每 1 个月发 1000”。
export function grantText(g: Grant): string {
  if (g.type === "tier") return `档位组 ${g.group}，第 ${g.level} 级`;
  if (g.type === "feature") return `开通 ${g.key}，${g.duration ? formatPeriod(g.duration) : "永久"}`;
  if (g.per) return `${g.key} 每 ${formatPeriod(g.per)}发 ${g.amount}，周期结束清零`;
  const kind = g.kind ? billingBucketKindMeta.labels[g.kind] : "加油包";
  if (g.kind === "topup") return `${g.key} ${g.amount}（${kind}，永不过期）`;
  return `${g.key} ${g.amount}（${kind}，${g.valid_for ? `${formatPeriod(g.valid_for)}内有效` : "永不过期"}）`;
}

const labelOf = (options: { value: string; label: string }[], v: string) => options.find((o) => o.value === v)?.label ?? v;

// audienceText 是可见范围的白话描述，空的项不写；全部为空时是“所有用户”。
export function audienceText(a: Listing["audience"]): string {
  const parts: string[] = [];
  if (a.platforms?.length) parts.push(a.platforms.map((v) => labelOf(platformOptions, v)).join("、"));
  if (a.os?.length) parts.push(`系统 ${a.os.map((v) => labelOf(osOptions, v)).join("、")}`);
  if (a.min_version && a.max_version) parts.push(`版本 ${a.min_version}–${a.max_version}`);
  else if (a.min_version) parts.push(`版本 ≥ ${a.min_version}`);
  else if (a.max_version) parts.push(`版本 ≤ ${a.max_version}`);
  if (a.regions?.length) parts.push(a.regions.map((v) => labelOf(regionOptions, v)).join("、"));
  return parts.length ? parts.join("；") : "所有用户";
}

// listingAvailability 说明一个上架项此刻用户能不能买。不能买时 short 是表格里的一句话，detail 是页面顶部提示里的完整原因和处理办法。
export function listingAvailability(
  l: Listing,
  channel: Channel | undefined,
  now = new Date(),
): { ok: true } | { ok: false; short: string; detail: string } {
  if (l.status === "draft") return { ok: false, short: "用户看不到", detail: "上架项还是草稿，改成“已上架”后才会售卖。" };
  if (l.status === "archived") return { ok: false, short: "用户看不到", detail: "上架项已下架。" };
  if (l.starts_at && new Date(l.starts_at) > now) return { ok: false, short: "买不到：未到上架时间", detail: "还没到上架时间。" };
  if (l.ends_at && new Date(l.ends_at) <= now) return { ok: false, short: "买不到：已过下架时间", detail: "已过下架时间。" };
  if (channel && !channel.enabled) {
    return {
      ok: false,
      short: `买不到：${channel.title}未开通`,
      detail: `${channel.title}还没开通收款，需要技术人员在服务端配置收款账号，开通前用户看不到这个上架项。`,
    };
  }
  return { ok: true };
}
