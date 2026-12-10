import { useQuery } from "@tanstack/react-query";
import { Copy } from "lucide-react";
import type { ReactNode } from "react";

import { GuardedLink } from "@/components/guarded-link";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { toast } from "@/components/ui/toast";

import { billingCapabilitiesQuery, billingDefinitionsQuery, type CapabilityRef } from "../queries";
import { type DefinitionsView, missing, useDefinitions } from "../shared/definitions";
import { BillingPageHeader } from "../shared/guides";

type Refs = Record<string, CapabilityRef[]>;
type Item = { name: string; title: string; description: string; extra?: ReactNode };

const statusText: Record<string, string> = { draft: "草稿", active: "", disabled: "已停用", inactive: "已停用" };

function RefLink({ r }: { r: CapabilityRef }) {
  const suffix = statusText[r.status] ? `（${statusText[r.status]}）` : "";
  if (r.kind === "product")
    return (
      <GuardedLink to="/billing/products/$id" params={{ id: r.id }} className="hover:underline">
        {r.title}
        {suffix}
      </GuardedLink>
    );
  if (r.kind === "promotion")
    return (
      <GuardedLink to="/billing/promotions/$id" params={{ id: r.id }} className="hover:underline">
        {r.title}
        {suffix}
      </GuardedLink>
    );
  if (r.kind === "trial")
    return (
      <GuardedLink to="/billing/trials" className="hover:underline">
        {r.title}
        {suffix}
      </GuardedLink>
    );
  return (
    <GuardedLink to="/billing/meters/$code" params={{ code: r.id }} className="hover:underline">
      {r.title}
    </GuardedLink>
  );
}

// relationText 是一组引用的说法，如"发放：Pro 月卡（专业版）、加油包"。
function relationText(relation: CapabilityRef["relation"], defs: DefinitionsView, group?: string) {
  const labels: Record<CapabilityRef["relation"], string> = {
    grant: "商品发放",
    purchase_requires: "商品购买资格",
    trial: "免费试用",
    min_tier: "优惠最低级别",
    condition: "优惠条件",
    deducts: "用量扣减",
    tier_pricing: "按级别定价",
  };
  return labels[relation] + (group ? `（${defs.tierGroupTitle(group)}）` : "");
}

function Usage({ refs, defs, group }: { refs: CapabilityRef[]; defs: DefinitionsView; group?: string }) {
  if (refs.length === 0) return <span className="text-muted-foreground">还没有用到</span>;
  const byRelation = Map.groupBy(refs, (r) => r.relation);
  return (
    <div className="flex flex-col gap-1">
      {[...byRelation].map(([relation, items]) => (
        <div key={relation}>
          <span className="text-muted-foreground">{relationText(relation, defs)}：</span>
          {items.map((r, i) => (
            <span key={`${r.kind}-${r.id}-${r.level}`}>
              {i > 0 && "、"}
              <RefLink r={r} />
              {group &&
                r.level > 0 &&
                `（${defs.levelTitle(group, r.level)}${r.relation === "grant" || r.relation === "trial" ? "" : "及以上"}）`}
            </span>
          ))}
        </div>
      ))}
    </div>
  );
}

const sellsIt = (refs: CapabilityRef[]) => refs.some((r) => r.kind === "product" && r.relation === "grant" && r.status === "active");

function Section({
  title,
  description,
  what,
  items,
  refs,
  defs,
  warn,
  tierGroups,
}: {
  title: string;
  description: string;
  what: string;
  items: Item[];
  refs: Refs | undefined;
  defs: DefinitionsView;
  warn?: (refs: CapabilityRef[]) => string | undefined;
  tierGroups?: boolean;
}) {
  const stale = Object.keys(refs ?? {}).filter((name) => !items.some((i) => i.name === name) && (refs?.[name]?.length ?? 0) > 0);
  return (
    <Card>
      <CardHeader>
        <CardTitle>{title}</CardTitle>
        <CardDescription>{description}</CardDescription>
      </CardHeader>
      <CardContent>
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead className="w-48">名称</TableHead>
              <TableHead>说明</TableHead>
              <TableHead>用在哪里</TableHead>
              {warn && <TableHead className="w-64">提醒</TableHead>}
            </TableRow>
          </TableHeader>
          <TableBody>
            {items.map((item) => {
              const rs = refs?.[item.name] ?? [];
              return (
                <TableRow key={item.name}>
                  <TableCell className="align-top">
                    <div className="font-medium">{item.title}</div>
                    <div className="text-xs text-muted-foreground" title="找开发时可以提这个名字">
                      {item.name}
                    </div>
                  </TableCell>
                  <TableCell className="max-w-72 whitespace-normal align-top">
                    {item.description || <span className="text-muted-foreground">—</span>}
                    {item.extra}
                  </TableCell>
                  <TableCell className="whitespace-normal align-top">
                    {refs ? <Usage refs={rs} defs={defs} group={tierGroups ? item.name : undefined} /> : "…"}
                  </TableCell>
                  {warn && <TableCell className="whitespace-normal align-top text-amber-700">{refs && warn(rs)}</TableCell>}
                </TableRow>
              );
            })}
            {stale.map((name) => (
              <TableRow key={name}>
                <TableCell className="align-top">
                  <div className="font-medium">已停用</div>
                  <div className="text-xs text-muted-foreground">{name}</div>
                </TableCell>
                <TableCell className="whitespace-normal align-top text-amber-700">开发已经去掉了这一项，新配置时请改选别的。</TableCell>
                <TableCell className="whitespace-normal align-top">
                  <Usage refs={refs?.[name] ?? []} defs={defs} group={tierGroups ? name : undefined} />
                </TableCell>
                {warn && <TableCell />}
              </TableRow>
            ))}
            {items.length === 0 && stale.length === 0 && (
              <TableRow>
                <TableCell colSpan={warn ? 4 : 3} className="text-muted-foreground">
                  {missing(what)}
                </TableCell>
              </TableRow>
            )}
          </TableBody>
        </Table>
      </CardContent>
    </Card>
  );
}

// developerNote 是写给开发的添加说明：运营不用看懂，复制后连同自己的需求发给开发。
const developerNote = `后台需要新的业务能力（会员级别、额度、功能、计量项或资格条件），请在业务能力清单里添加：

文件：internal/app/capabilities_billing.go
写法：照文件里的注释和示例，每项一行。Name 是代码里用的名字（小写字母、数字、下划线），Title 是后台显示的名称。
功能、计量项、条件还要在业务代码里用上它（判断有没有开通、上报用量、写判断函数），否则只是一个名字。
改完重新发版，后台下拉里就会出现，「系统 › 业务能力」页能看到。
完整说明：internal/modules/billing/docs/billing.md 的“业务登记的名字”。

需要的能力：`;

function CopyForDeveloper() {
  return (
    <Button
      variant="outline"
      onClick={() =>
        navigator.clipboard.writeText(developerNote).then(
          () => toast.add({ title: "已复制", description: "在末尾写上你需要的能力，发给开发即可。" }),
          () => toast.add({ title: "复制失败，请重试", type: "error" }),
        )
      }
    >
      <Copy />
      复制给开发的说明
    </Button>
  );
}

export function CapabilitiesPage() {
  const { data: d } = useQuery(billingDefinitionsQuery());
  const { data: caps } = useQuery(billingCapabilitiesQuery());
  const defs = useDefinitions();
  if (!d) return <BillingPageHeader page="capabilities" />;
  return (
    <div className="flex flex-col gap-4">
      <BillingPageHeader page="capabilities">
        <CopyForDeveloper />
      </BillingPageHeader>
      <Section
        title="功能"
        description="开通后才能用的功能，在商品里发放。"
        what="功能"
        items={d.features}
        refs={caps?.features}
        defs={defs}
        warn={(rs) => (sellsIt(rs) ? undefined : "没有已发布的商品开通这个功能，用户还得不到它。")}
      />
      <Section
        title="额度"
        description="用户的余额，在商品里发放，使用功能时按用量计费扣减。"
        what="额度"
        items={d.quotas}
        refs={caps?.quotas}
        defs={defs}
        warn={(rs) =>
          rs.some((r) => r.kind === "meter") && !sellsIt(rs)
            ? "有计量项要扣这种额度，但没有已发布的商品发放它，用户用了只会记成欠额。"
            : undefined
        }
      />
      <Section
        title="会员级别"
        description="档位组和它的级别（从低到高），在商品里发放，也用作购买资格、优惠条件和按级别定价。"
        what="会员级别"
        items={d.tier_groups.map((g) => ({
          ...g,
          extra: <div className="mt-1 text-xs">级别：{g.levels.map((l) => l.title).join(" < ")}</div>,
        }))}
        refs={caps?.tier_groups}
        defs={defs}
        tierGroups
      />
      <Section
        title="计量项"
        description="要按用量收费的使用行为，价格在“用量计费”里设置。"
        what="计量项"
        items={d.meters.map((m) => ({
          ...m,
          extra: (
            <div className="mt-1 text-xs">
              单位 {m.unit}，扣{defs.quotaTitle(m.quota)}
              {m.tier_group ? `，可按${defs.tierGroupTitle(m.tier_group)}级别定价` : ""}
            </div>
          ),
        }))}
        refs={Object.fromEntries(d.meters.map((m) => [m.name, []]))}
        defs={defs}
      />
      <Section
        title="条件"
        description="判断用户能不能购买、试用、用优惠的条件，由开发实现，在商品的购买资格、免费试用和优惠里勾选。"
        what="条件"
        items={d.eligibility_rules}
        refs={caps?.eligibility_rules}
        defs={defs}
      />
    </div>
  );
}
