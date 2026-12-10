import type { ReactNode } from "react";

import { GuardedLink, type RoutePath } from "@/components/guarded-link";
import { TitleWithTip } from "@/components/info-tip";

// billing 各页的标题、一句话说明和 ⓘ 里的使用说明。说法与 internal/modules/billing/docs/billing.md 的术语表一致，只写在这里。

function To({ to, children }: { to: RoutePath; children: ReactNode }) {
  return (
    <GuardedLink to={to} className="mx-0.5 underline underline-offset-4">
      {children}
    </GuardedLink>
  );
}

function List({ children }: { children: ReactNode }) {
  return <ul className="list-disc space-y-1 pl-5">{children}</ul>;
}

// BillingFlowGuide 是"计费怎么运作"：几个配置页之间的关系。商品与价格下的页面和用户详情的"权益与额度"页签的 ⓘ 都带上它。
export function BillingFlowGuide() {
  return (
    <div className="flex flex-col gap-1 border-t pt-2">
      <p className="font-medium">计费怎么运作</p>
      <ol className="list-decimal space-y-1 pl-5">
        <li>
          <To to="/billing/products">商品</To>
          决定用户得到什么：会员档位、功能、额度（如 credits）。在哪里卖、卖多少钱，在商品详情的“上架项”里设置。
        </li>
        <li>
          用户得到商品有四种途径：付款购买（
          <To to="/billing/promotions">优惠</To>
          只在购买时减价）、领取
          <To to="/billing/trials">免费试用</To>
          、输入
          <To to="/billing/redeem">兑换码</To>
          、员工在
          <To to="/users">用户</To>
          详情的“权益与额度”里直接发放。后三种不收钱，得到的东西和购买一样（试用只是时长按试用设置）。
        </li>
        <li>
          用户每使用一次功能，按
          <To to="/billing/meters">用量计费</To>
          里设置的价格扣额度。
        </li>
        <li>
          功能、额度、会员级别、计量项和条件都由开发添加，
          <To to="/billing/capabilities">系统 › 业务能力</To>
          里能看到每一项是什么、被哪些商品、优惠和免费试用用到。
        </li>
      </ol>
    </div>
  );
}

type Guide = { title: string; summary: string; tip: ReactNode; flow?: boolean };

export const billingGuides = {
  orders: {
    title: "订单",
    summary: "用户的每一笔购买。是否付款成功以支付渠道（微信支付、支付宝等）的结果为准。",
    tip: (
      <>
        <List>
          <li>用户没付款的订单到期后会自动关闭。同一笔付款无论系统收到几次通知，都只会发放一次权益。</li>
          <li>如果怀疑订单状态不对（例如用户说付了钱但没到账），点“同步”，系统会向支付渠道重新核实，稍后刷新查看结果。</li>
          <li>
            用户付了钱但不能发放时（例如用户已经有更高的会员档位），系统会自动全额退款，并在
            <To to="/billing/issues">待处理</To>
            留一条记录供你确认。
          </li>
          <li>退款在订单详情里发起，详情里能看到这笔订单发放和收回了哪些权益。Apple 的订单只能由用户向 Apple 申请退款。</li>
        </List>
      </>
    ),
  },
  subscriptions: {
    title: "订阅",
    summary: "自动续费的会员，由渠道（目前是 Apple）每个周期自动扣款续期。",
    tip: (
      <List>
        <li>
          状态以 Apple 为准：扣款失败后的宽限期内用户照常使用；Apple
          重试扣款期间暂停发放每月额度；用户取消续费后，已付费的时间照常使用到期。
        </li>
        <li>系统会定期和 Apple 核对。怀疑状态不对时点“同步”立即核对一次，稍后刷新查看结果。</li>
        <li>订阅的退款和家庭共享撤销由用户在 Apple 发起，后台不能退款。核对失败或订阅归属有冲突时会出现在待处理里。</li>
      </List>
    ),
  },
  refunds: {
    title: "退款",
    summary: "退给用户的钱，是否退成功以支付渠道的结果为准；退款成功后按商品的设置收回权益。",
    tip: (
      <List>
        <li>
          在<To to="/billing/orders">订单</To>
          详情里发起。“原因”会发给支付渠道，用户能看到；“内部说明”只有后台能看到。
        </li>
        <li>最多能退：实付金额减去已退和正在退的金额。同一笔退款重试不会重复退钱。</li>
        <li>
          商户账户余额不足时退款会一直显示处理中，充值后系统自动重试；支付渠道异常时需要到渠道的商户后台人工处理。这几种情况都会在
          <To to="/billing/issues">待处理</To>
          留记录。
        </li>
        <li>已经用掉的额度不追回。每笔退款的详情里列出实际收回了什么。</li>
      </List>
    ),
  },
  issues: {
    title: "待处理",
    summary: "需要人工跟进的情况：用户重复付款、付了钱不能发放、退款失败等。",
    tip: (
      <List>
        <li>先按记录里的订单、退款或渠道通知查明情况，在支付渠道或后台处理完，再标记为已处理。</li>
        <li>能自动补救的（如自动退款、充值后自动重试退款）系统已经在做，这里是让你知道并确认结果。</li>
        <li>同一个问题只记一条；标记已处理后如果再次发生，会重新出现。</li>
      </List>
    ),
  },
  users: {
    title: "权益与额度",
    summary: "这个用户的会员档位、已开通的功能、额度余额和使用记录；也可以直接给用户发放（授予）某个商品的权益，或收回。",
    flow: true,
    tip: (
      <List>
        <li>档位：同一档位组里，用户同时有多个有效的级别时，按最高的那个生效。</li>
        <li>额度：每次发放是单独的一笔，各有到期时间；使用时先扣快到期的。余额不够时记为欠额，下次发放额度时先补上。</li>
        <li>“授予”是不经过付款、直接按某个商品发放（例如运营活动、补偿）；收回授予时全部收回。</li>
        <li>“作废”只作废某一笔额度里剩下的部分；如果是每月发放的额度，下个月照常发放。</li>
      </List>
    ),
  },
  products: {
    flow: true,
    title: "商品",
    summary: "卖什么、用户买了得到什么。在哪里卖、卖多少钱，在商品详情的“上架项”里设置。",
    tip: (
      <List>
        <li>类型：订阅（自动续费）、月卡（买一段时长，不续费）、消耗型（加油包、充值，可重复买）、买断（永久功能）。</li>
        <li>用户得到的东西有三种：会员档位、功能、额度。每一项都可以设置退款后怎么处理。</li>
        <li>草稿可以随意修改。发布后编码、类型、计费周期和权益不能再改，要改就新建一个商品。</li>
        <li>发布后还要在商品详情里添加上架项并设为“已上架”，用户才能买到。列表的“上架项”一列会提示哪些商品用户还买不到。</li>
      </List>
    ),
  },
  meters: {
    flow: true,
    title: "用量计费",
    summary: "用户每使用一次功能扣多少额度。调价只需在这里修改，不用改产品。",
    tip: (
      <List>
        <li>
          每个计量项对应一种要收费的使用行为（例如“生成一张图”），由开发添加。名称、单位（如次、张、token）、扣哪种额度、
          是否按会员级别定价也由开发确定，这里只设置价格。
        </li>
        <li>列表的“提醒”指出会让扣费出问题的地方，例如还没有价格、没有在售商品发放要扣的额度。</li>
        <li>价格是“每用多少扣多少额度”，例如每 1000 token 扣 3。调价就是新增一条从某个时间开始生效的价格，以前的记录按当时的价格算。</li>
        <li>可以给某个会员级别单独定价，其他用户用通用价格。每次使用单独计算，不足 1 按 1 扣。</li>
        <li>还没配好价格时发生的使用，会在配好后自动补扣。</li>
      </List>
    ),
  },
  capabilities: {
    flow: true,
    title: "业务能力",
    summary: "产品里已经做好、可以拿来卖的能力：会员级别、额度、功能、计量项和条件，以及它们被哪些商品、优惠用到。",
    tip: (
      <List>
        <li>这些能力由开发在代码里维护，这里只能查看。配置商品、优惠、用量计费时只能从这里列出的项里选。</li>
        <li>
          需要新的能力（如新的会员级别、新的付费功能），点“复制给开发的说明”，把内容和你的需求一起发给开发，开发添加并发布后这里就会出现。
        </li>
        <li>“用在哪里”列出引用它的商品（草稿和已发布）、优惠和计量项，点名称可以跳过去修改。</li>
        <li>“提醒”指出可能漏配的地方，例如有计量项要扣这种额度，但没有已发布的商品发放它。</li>
        <li>“已停用”是开发去掉了、但还有商品或优惠在用的项：已发放给用户的照常生效，新配置时请改选别的。</li>
      </List>
    ),
  },
  promotions: {
    flow: true,
    title: "优惠",
    summary: "用户购买时的减价。只用于价格由我方设置的渠道（如微信支付、支付宝）。",
    tip: (
      <List>
        <li>没有优惠码的优惠，用户满足条件就自动使用；有优惠码的，用户下单时输入才使用。一笔订单最多用一个优惠。</li>
        <li>某个币种没有设置减价金额时，用这个币种付款不享受优惠。优惠后每件至少付 0.01 元，想免费发放请用兑换码或授予。</li>
        <li>名额和“每人一次”在下单时就占用，订单没付款关闭后会还回来。新建的优惠默认停用，确认无误后再启用。</li>
      </List>
    ),
  },
  trials: {
    flow: true,
    title: "免费试用",
    summary: "用户不付款先用一段时间会员。每种会员最多一份启用的试用，每个用户只能领一次。",
    tip: (
      <List>
        <li>用户在 App 或网页里单独的入口领取（如首页横幅），不在商品列表里；领取后得到“试用内容”这个商品的权益，时长按试用设置。</li>
        <li>每个用户在每种会员只能领一次，换了试用内容或停用后再启用也不能再领。已经是同级或更高级会员的用户不能领。</li>
        <li>试用内容可以是专门建的、不卖的商品（例如额度少一些的体验版），也可以是在售或已停售的商品。</li>
        <li>停用后用户不能再领，已领取的照常有效。领取人数包括后来被收回的。</li>
      </List>
    ),
  },
  redeem: {
    flow: true,
    title: "兑换码",
    summary: "按批次生成的码，用户输入一个码得到一份商品的权益，一个码只能用一次。",
    tip: (
      <List>
        <li>兑换码只在创建时显示一次，请当场下载 CSV 保存；之后任何人都查不到完整的码。</li>
        <li>作废后，还没兑换的码立即失效；已经兑换的权益是否收回由你选择，收回会在后台逐个完成，详情里能看到进度。</li>
        <li>按 Apple 的规定，兑换码只能在指定的端使用（默认是网页），兑换到的权益在所有端都生效。</li>
      </List>
    ),
  },
  notifications: {
    title: "渠道通知",
    summary: "支付渠道发来的付款、退款、订阅变化消息。系统确认消息确实来自支付渠道后，会记录下来并据此更新订单。",
    tip: (
      <List>
        <li>每条通知最终是“已完成”或“已失败”。金额对不上、重复付款等处理失败的，会同时在待处理里记一条。</li>
        <li>失败的、或超过一小时还没处理完（“卡住超过一小时”）的通知，可以点“重试”让系统再处理一次。</li>
        <li>“待认领”是 Apple 的通知比用户在 App 里提交购买还早到，用户提交后会自动处理，一般不用管。</li>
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
