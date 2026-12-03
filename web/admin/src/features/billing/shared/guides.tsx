import { Link } from "@tanstack/react-router";
import type { ReactNode } from "react";

import { TitleWithTip } from "@/components/info-tip";

// billing 各页的标题、一句话说明和 ⓘ 里的使用说明。说法与 internal/modules/billing/docs/billing.md 的术语表一致，只写在这里。

function To({ to, children }: { to: string; children: ReactNode }) {
  return (
    <Link to={to} className="mx-0.5 underline underline-offset-4">
      {children}
    </Link>
  );
}

function List({ children }: { children: ReactNode }) {
  return <ul className="list-disc space-y-1 pl-5">{children}</ul>;
}

// BillingFlowGuide 是"计费怎么运作"：几个配置页之间的关系。商品与价格下的页面和用户权益页的 ⓘ 都带上它。
export function BillingFlowGuide() {
  return (
    <div className="flex flex-col gap-1 border-t pt-2">
      <p className="font-medium">计费怎么运作</p>
      <ol className="list-decimal space-y-1 pl-5">
        <li>
          <To to="/billing/products">商品</To>
          决定用户得到什么：档位、功能开关、额度（如 credits）。在哪个渠道卖、卖多少钱写在商品的上架项上。
        </li>
        <li>
          用户得到商品的权益有三种途径：付款购买（
          <To to="/billing/promotions">优惠</To>
          只在这里减价）、输入
          <To to="/billing/redeem">兑换码</To>
          、员工在
          <To to="/billing/users">用户权益与授予</To>
          里直接发放。后两种不收钱，按商品原样发放。
        </li>
        <li>
          业务每用一次就上报用量，
          <To to="/billing/meters">用量计费</To>
          里的计量项和费率决定扣多少额度。
        </li>
      </ol>
    </div>
  );
}

type Guide = { title: string; summary: string; tip: ReactNode; flow?: boolean };

export const billingGuides = {
  orders: {
    title: "订单",
    summary: "用户的每一笔购买。金额由服务端计算，是否到账以支付渠道的结果为准。",
    tip: (
      <>
        <List>
          <li>待支付的订单过期后由系统向渠道查单、关单；渠道通知、用户查单、定时扫描谁先到都只入账一次。</li>
          <li>“同步”让系统向渠道重新查一次这笔订单，在后台排队执行，稍后刷新查看结果。</li>
          <li>
            钱已经收到但不能发放权益时（比如用户已经有更高的档位），订单仍记为已支付，系统自动全额退款，并在
            <To to="/billing/issues">待处理</To>
            留一条记录。
          </li>
          <li>退款在订单详情里发起，详情里能看到这笔订单发放和收回了哪些权益。Apple 的订单只能由用户向 Apple 申请退款。</li>
        </List>
      </>
    ),
  },
  subscriptions: {
    title: "订阅",
    summary: "自动续费的商品，由渠道（目前是 Apple）按计费周期扣款续期。",
    tip: (
      <List>
        <li>状态以渠道为准：宽限期内保留权益；账单重试期间停发周期额度；用户取消续费后权益保留到已付周期结束。</li>
        <li>系统会定期和渠道对齐，“同步”会立即排队对齐一次，稍后刷新查看结果。</li>
        <li>退款和家庭共享撤销由渠道发起，后台不能对订阅退款。对齐失败或交易归属冲突会出现在待处理里。</li>
      </List>
    ),
  },
  refunds: {
    title: "退款",
    summary: "把钱退给用户的记录，结果以渠道为准；退款成功后按商品的退款策略收回权益。",
    tip: (
      <List>
        <li>
          在<To to="/billing/orders">订单</To>
          详情里发起。“原因”会发给渠道、用户能看到；“内部说明”只留在后台。
        </li>
        <li>能退的金额 = 实付 − 已退 − 正在退或异常的金额。同一笔退款重试时一直用同一个退款单号，不会重复退钱。</li>
        <li>
          商户余额不足时退款保持处理中，充值后系统自动重试；渠道异常时要到渠道的商户平台人工处理。这几种情况都会在
          <To to="/billing/issues">待处理</To>
          留记录。
        </li>
        <li>已经用掉的额度不追扣；每笔退款的详情里列出实际收回了什么。</li>
      </List>
    ),
  },
  issues: {
    title: "待处理",
    summary: "系统处理不了、需要人工跟进的记录：重复支付、付款后不能发放、退款失败或异常等。",
    tip: (
      <List>
        <li>先按记录里的订单、退款或渠道通知查明情况，在渠道或后台处理完，再标记为已处理。</li>
        <li>能自动补救的（如自动退款、余额充值后重试）系统已经在做，这里只是让人知道并确认结果。</li>
        <li>同一个问题只记一条；标记已处理后再次发生会重新打开。</li>
      </List>
    ),
  },
  users: {
    title: "用户权益与授予",
    summary: "按用户 ID 查看档位、功能开关、额度余额和用量；给用户直接发放（授予）某个商品的权益，或收回。",
    flow: true,
    tip: (
      <List>
        <li>档位：同一档位组里，用户此刻的级别取所有有效时段里最高的。</li>
        <li>额度：每笔发放是一个“桶”；扣减时先扣到期早的。桶不够扣的部分记为欠额，下一笔额度到账时先抵扣。</li>
        <li>“授予”按一个商品的权益直接发放（运营发放、补偿），不经过支付；收回授予时一律全部收回。</li>
        <li>“回收桶”只作废一个额度桶的剩余，周期额度下一个周期照常发放。</li>
      </List>
    ),
  },
  products: {
    flow: true,
    title: "商品",
    summary: "卖什么、买了得到什么。权益只由商品决定；在哪个渠道卖、卖多少钱由上架项决定。",
    tip: (
      <List>
        <li>类型：订阅（自动续费）、月卡（一次买一段时长，不续费）、消耗型（加油包、充值，可重复买）、买断（永久功能）。</li>
        <li>权益有三种：档位、功能开关、额度。每项权益可以设置退款后怎么收回。</li>
        <li>商品发布后，编码、类型、计费周期和权益都不能再改，要改就新建一个商品。草稿可以随意修改。</li>
        <li>发布后还要在商品详情里添加上架项（渠道、价格、可见范围），用户才能买到。</li>
      </List>
    ),
  },
  meters: {
    flow: true,
    title: "用量计费",
    summary: "每个计量项是业务上报用量的一种项目，费率决定每用多少扣多少额度。调价只在这里改，不用改业务代码。",
    tip: (
      <List>
        <li>编码是业务上报用量时用的名字，创建后不能改；单位是业务上报数量的单位（如 次、张、token）。</li>
        <li>额度和档位组只能从商品里已经声明过的选：先在商品的权益里加上这种额度，再来新建计量项。</li>
        <li>
          费率是“每多少个单位扣多少额度”，例如每 1000 token 扣
          3。按用量发生的时间选当时生效的费率；调价就是新增一条更晚生效的费率，旧的不改。
        </li>
        <li>设置了档位组时，可以给某个档位单独定费率，其它用户用通用费率。每笔用量单独向上取整。</li>
        <li>计量项或费率还没配置时，用量会等配置补上后自动扣减。</li>
      </List>
    ),
  },
  promotions: {
    flow: true,
    title: "优惠",
    summary: "我方定价的渠道下单时的减价，可以另送一笔额度。",
    tip: (
      <List>
        <li>没有优惠码的优惠，用户满足条件就自动使用；有优惠码的，下单时输入才用。一笔订单最多用一个优惠。</li>
        <li>没有写某个币种的金额时，这个币种不享受优惠；优惠后每件至少付 1 分，免费发放请用兑换码或授予。</li>
        <li>总次数和每人一次在下单时占用，订单没付款关闭后还回去。新建的优惠默认停用，确认无误后再启用。</li>
      </List>
    ),
  },
  redeem: {
    flow: true,
    title: "兑换码",
    summary: "按批次生成的码，用户输入一个码得到一份按商品发放的权益，一个码只能兑换一次。",
    tip: (
      <List>
        <li>码的明文只在创建时显示一次，请当场下载 CSV 保存；之后谁都查不到明文。</li>
        <li>作废会让还没兑换的码立即失效；已经兑换的权益是否收回由你选择，批量收回在后台进行，详情里能看到进度。</li>
        <li>按 Apple 的规定，兑换码只能在允许的端（默认是网页）使用，兑换到的权益在各端都生效。</li>
      </List>
    ),
  },
  notifications: {
    title: "渠道通知",
    summary: "支付渠道推送来的支付、退款、订阅变化，验签通过后先存下来再处理。",
    tip: (
      <List>
        <li>每条通知最终是已完成或已失败。金额不符、重复支付等处理失败的会同时记一条待处理。</li>
        <li>已失败和待处理超过一小时（“卡住超过一小时”）的通知可以点“重试”重新排队处理。</li>
        <li>“待认领”是先于用户提交购买到达的商店通知，用户提交后自动处理。</li>
      </List>
    ),
  },
} satisfies Record<string, Guide>;

type BillingGuideKey = keyof typeof billingGuides;

// BillingPageHeader 是 billing 列表页的标题区：标题 + ⓘ、一句话说明，右侧放新建等按钮。
// billingTip 是一页的 ⓘ 内容：本页说明，配置相关的页面后面接"计费怎么运作"。
export function billingTip(page: BillingGuideKey): ReactNode {
  const g: Guide = billingGuides[page];
  return (
    <>
      {g.tip}
      {g.flow && <BillingFlowGuide />}
    </>
  );
}

export function BillingPageHeader({ page, children }: { page: BillingGuideKey; children?: ReactNode }) {
  const g = billingGuides[page];
  return (
    <div className="flex items-start justify-between gap-4">
      <div className="flex flex-col gap-1">
        <h1 className="text-lg font-medium">
          <TitleWithTip tip={billingTip(page)}>{g.title}</TitleWithTip>
        </h1>
        <p className="text-sm text-muted-foreground">{g.summary}</p>
      </div>
      {children}
    </div>
  );
}
