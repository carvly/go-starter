import type { ReactNode } from "react";

import { GuardedLink, type RoutePath } from "@/components/guarded-link";
import { TitleWithTip } from "@/components/info-tip";

import { MinimumPrice } from "./display";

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

// BillingFlowGuide 是"会员怎么运作"：几个配置页之间的关系。商品与价格下的页面和用户详情的「会员」页签的 ⓘ 都带上它。
export function BillingFlowGuide() {
  return (
    <div className="flex flex-col gap-1 border-t pt-2">
      <p className="font-medium">会员怎么运作</p>
      <ol className="list-decimal space-y-1 pl-5">
        <li>
          会员分几级、叫什么由开发设定，在
          <To to="/billing/capabilities">系统 › 业务能力</To>
          里能看到。业务功能按用户现在的级别决定能不能用。
        </li>
        <li>
          <To to="/billing/products">商品</To>
          决定卖哪一级会员：会员卡（一次性付费，带时长）或订阅（Apple 自动续费）。在哪里卖、卖多少钱，在商品详情的“上架项”里设置。
        </li>
        <li>
          用户得到会员有四种途径：付款购买（
          <To to="/billing/promotions">优惠</To>
          只在购买时减价）、领取
          <To to="/billing/trial">免费试用</To>
          、输入
          <To to="/billing/redeem">兑换码</To>
          、员工在
          <To to="/users">用户</To>
          详情的「会员」里直接发放。后三种不收钱，直接给级别和时长。产品自己的活动（如邀请奖励）也会自动发放会员，在用户的授予记录里显示为“业务发放”。
        </li>
        <li>
          同一时间用户只有一个级别：得到更高级别时立即生效，原来的剩余时长排到后面接着用；有订阅时，会员卡和发放的时长排在订阅结束之后。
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
          <li>用户没付款的订单到期后会自动关闭。同一笔付款无论系统收到几次通知，都只会发放一次会员。</li>
          <li>如果怀疑订单状态不对（例如用户说付了钱但没到账），点“同步”，系统会向支付渠道重新核实，稍后刷新查看结果。</li>
          <li>
            用户付了钱但不能发放时（例如付款前用户已经有更高级别的会员或订阅），微信支付、支付宝的订单系统会自动全额退款，并在
            <To to="/billing/issues">待处理</To>
            留一条记录供你确认。
          </li>
          <li>退款在订单详情里发起，详情里能看到这笔订单给的会员时长和变动记录。Apple 的订单只能由用户向 Apple 申请退款。</li>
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
          重试扣款期间用户没有订阅的会员，排在后面的会员卡先接上，恢复后再让位；用户取消续费后，已付费的时间照常使用到期。
        </li>
        <li>订阅期间用户的会员卡和发放的会员排在订阅结束之后；订阅续费时跟着往后挪。</li>
        <li>系统会定期和 Apple 核对。怀疑状态不对时点“同步”立即核对一次，稍后刷新查看结果。</li>
        <li>订阅的退款和家庭共享撤销由用户在 Apple 发起，后台不能退款。核对失败或订阅归属有冲突时会出现在待处理里。</li>
      </List>
    ),
  },
  refunds: {
    title: "退款",
    summary: "退给用户的钱，是否退成功以支付渠道的结果为准；全额退款成功后收回这笔订单的会员时长。",
    tip: (
      <List>
        <li>
          在<To to="/billing/orders">订单</To>
          详情里发起。“原因”会发给支付渠道，用户能看到；“内部说明”只有后台能看到。
        </li>
        <li>最多能退：实付金额减去已退和正在退的金额。同一笔退款重试不会重复退钱。</li>
        <li>
          商户账户余额不足时退款会一直显示处理中，补足余额后系统自动重试；支付渠道异常时需要到渠道的商户后台人工处理。这几种情况都会在
          <To to="/billing/issues">待处理</To>
          留记录。
        </li>
        <li>
          全额退款收回这笔订单的会员时长：正在用的立即结束，还在排队的去掉；部分退款只退钱，不动会员时长。已经用过的不追回，每笔退款的详情里列出实际收回了什么。
        </li>
      </List>
    ),
  },
  issues: {
    title: "待处理",
    summary: "需要人工跟进的情况：用户重复付款、付了钱不能发放、退款失败等。",
    tip: (
      <List>
        <li>先按记录里的订单、退款或渠道通知查明情况，在支付渠道或后台处理完，再标记为已处理。</li>
        <li>能自动补救的（如自动退款、商户补足余额后自动重试退款）系统已经在做，这里是让你知道并确认结果。</li>
        <li>同一个问题只记一条；标记已处理后如果再次发生，会重新出现。</li>
      </List>
    ),
  },
  users: {
    title: "会员",
    summary: "这个用户现在的会员级别、正在用和排队的会员时长、变动记录；也可以直接给用户发放一段会员，或收回。",
    flow: true,
    tip: (
      <List>
        <li>同一时间只有一个级别生效。得到更高级别时立即生效，原来的剩余部分排到后面；有订阅时，会员卡和发放的时长排在订阅结束之后。</li>
        <li>“发放”是不经过付款、直接给用户一段会员（例如运营活动、补偿）；收回时正在用的立即结束，还在排队的去掉。</li>
        <li>“变动记录”列出每份会员时长什么时候加入、让位或被收回，以及起因。</li>
      </List>
    ),
  },
  products: {
    flow: true,
    title: "商品",
    summary: "卖哪一级会员、多长时间。在哪里卖、卖多少钱，在商品详情的“上架项”里设置。",
    tip: (
      <List>
        <li>类型：会员卡（付一次钱得到一段时长，可以一次买多张）、订阅（Apple 自动续费，周期在 App Store Connect 里设置）。</li>
        <li>持有高级别的用户买不了低级别；正在订阅的用户买不了会员卡，订阅到期后再买。</li>
        <li>草稿可以随意修改。发布后编码、类型、级别和时长不能再改，要改就新建一个商品。</li>
        <li>发布后还要在商品详情里添加上架项并设为“已上架”，用户才能买到。列表的“上架项”一列会提示哪些商品用户还买不到。</li>
      </List>
    ),
  },
  capabilities: {
    flow: true,
    title: "业务能力",
    summary: "产品里已经做好的会员级别和资格条件，以及它们被哪些商品、优惠、免费试用和兑换码用到。",
    tip: (
      <List>
        <li>会员级别和条件由开发在代码里维护，这里只能查看。配置商品、优惠、免费试用、兑换码时只能从这里列出的项里选。</li>
        <li>
          需要调整（如增加一个会员级别、新的领取条件），点“复制给开发的说明”，把内容和你的需求一起发给开发，开发改好并发布后这里就会出现。
        </li>
        <li>“用在哪里”列出引用它的商品（草稿和已发布）、优惠、免费试用和兑换码批次，点名称可以跳过去修改。</li>
        <li>“已停用”是开发去掉了、但还有配置在用的项：已经给用户的照常生效，新配置时请改选别的。</li>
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
        <li>
          “会员专享价”限定最低会员级别，“新人首单价”勾选新用户条件。优惠后每件至少付 <MinimumPrice />
          ，想免费发放请用兑换码或发放会员。
        </li>
        <li>名额和“每人一次”在下单时就占用，订单没付款关闭后会还回来。新建的优惠默认停用，确认无误后再启用。</li>
      </List>
    ),
  },
  trials: {
    flow: true,
    title: "免费试用",
    summary: "用户不付款先用一段时间会员。全项目一份设置，每个用户只能领一次。",
    tip: (
      <List>
        <li>用户在 App 或网页里单独的入口领取（如首页横幅），不在商品列表里；领取后立即得到设置的级别和时长。</li>
        <li>只给现在不是会员、没有订阅、没领过试用的用户。改了设置或停用后再启用，领过的人也不能再领。</li>
        <li>停用后用户不能再领，已领取的照常有效。领取人数包括后来被收回的。</li>
      </List>
    ),
  },
  redeem: {
    flow: true,
    title: "兑换码",
    summary: "按批次生成的码，用户输入一个码得到一段会员，一个码只能用一次。",
    tip: (
      <List>
        <li>兑换码只在创建时显示一次，请当场下载 CSV 保存；之后任何人都查不到完整的码。</li>
        <li>已经是更高级别会员或正在订阅的用户兑换不了，码仍然可用；同级的接在原来的到期时间之后。</li>
        <li>作废后，还没兑换的码立即失效；已经兑换的会员是否收回由你选择，收回会在后台逐个完成，详情里能看到进度。</li>
        <li>按 Apple 的规定，兑换码只能在指定的端使用（默认是网页），兑换到的会员在所有端都生效。</li>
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
// billingTip 是一页的 ⓘ 内容：本页说明，配置相关的页面后面接"会员怎么运作"。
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
