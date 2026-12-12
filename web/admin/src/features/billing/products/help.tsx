import type { ReactNode } from "react";

import { formatPeriod } from "@/lib/period";

import type { Channel, Listing, Product } from "../queries";
import type { DefinitionsView } from "../shared/definitions";

// 商品与上架项页面上字段的说明（ⓘ）和展示文字。写给运营看：说清是什么、对用户有什么影响、怎么填，不出现开发用语。

function List({ children }: { children: ReactNode }) {
  return <ul className="list-disc space-y-1 pl-5">{children}</ul>;
}

// isCard 是会员卡：一次性付费、带时长的商品；订阅的周期由商店决定。
export const isCard = (kind: string) => kind === "membership_card";

// productContent 是商品给用户什么，例如“专业版 · 1 个月”“专业版 · 自动续费”。
export function productContent(p: Pick<Product, "kind" | "level" | "duration">, defs: DefinitionsView): string {
  const level = defs.levelTitle(p.level);
  return isCard(p.kind) ? `${level} · ${formatPeriod(p.duration) || "—"}` : `${level} · 自动续费`;
}

export const productTips = {
  code: (
    <>
      <p>商品的唯一标识，开发对接、对账时用它找到这个商品，例如 pro_monthly、pro_yearly。</p>
      <p>只能用小写字母、数字和下划线，以字母开头。发布后不能再改。</p>
    </>
  ),
  title: "用户在购买页看到的商品名，例如“专业版会员卡”。",
  description: "用户在购买页看到的介绍，可以不填。",
  kind: (
    <List>
      <li>
        会员卡：付一次钱得到一段时长的会员，到期不自动续费；一个月、一季度、一年的会员卡都选它，用“每件时长”区分。用户可以一次买多张，时长接着用。
      </li>
      <li>订阅：自动续费的会员，每个周期自动扣款（目前只能通过 Apple 应用内购买销售），周期在 App Store Connect 里设置。</li>
    </List>
  ),
  level: (
    <>
      <p>用户买了得到哪一级会员。列表从低到高排列，可选的级别见「系统 › 业务能力」。</p>
      <p>同一时间用户只有一个级别：买了更高级别时立即生效，原来的剩余时长排到后面接着用；已经是更高级别的用户买不了低级别。</p>
    </>
  ),
  duration: (
    <>
      <p>每张会员卡有多长时间，例如 1 个月、3 个月、1 年，最长 10 年。</p>
      <p>同级连续购买时，新买的时长接在原来的到期时间之后。</p>
    </>
  ),
  status: (
    <List>
      <li>草稿：还在配置，用户看不到。草稿可以随意修改。</li>
      <li>已发布：可以售卖；还要添加并上架至少一个上架项，用户才能买到。发布后编码、类型、级别和时长不能再改，要改就新建商品。</li>
      <li>已归档：不再售卖，已买到的用户不受影响。</li>
    </List>
  ),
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
  price: "用户付的单价，买多张会员卡时按张数乘。全项目用同一种币种，由技术人员在服务端配置。",
  appleRank: (
    <>
      <p>
        App Store Connect 里这个订阅组内的级别顺序，必须和这里的会员级别大小一致（级别越高，在组里排得越高）。顺序反了，用户在 Apple
        里“升级”会被当成降级处理，反之亦然。
      </p>
      <p>一个项目只用一个订阅组。</p>
    </>
  ),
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
} satisfies Record<string, ReactNode>;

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
