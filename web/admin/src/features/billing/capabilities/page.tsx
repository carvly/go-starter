import { useQuery } from "@tanstack/react-query";
import { Copy } from "lucide-react";

import { billingCapabilityRefMeta } from "@/api/meta.gen";
import { GuardedLink } from "@/components/guarded-link";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { toast } from "@/components/ui/toast";
import { copyText } from "@/lib/clipboard";

import { billingCapabilitiesQuery, billingDefinitionsQuery, type CapabilityRef } from "../queries";
import { missing } from "../shared/definitions";
import { BillingPageHeader } from "../shared/guides";

type Refs = Record<string, CapabilityRef[]>;
// Item 是一行：name 是 refs 的键，hint 是找开发时可以提的名字（会员级别没有名字，不显示）。
type Item = { name: string; title: string; description: string; hint?: string };

const statusText: Record<string, string> = { draft: "草稿", archived: "已归档", disabled: "已停用", voided: "已作废" };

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
      <GuardedLink to="/billing/trial" className="hover:underline">
        {r.title}
        {suffix}
      </GuardedLink>
    );
  return (
    <GuardedLink to="/billing/redeem/$id" params={{ id: r.id }} className="hover:underline">
      {r.title}
      {suffix}
    </GuardedLink>
  );
}

const relationLabels: Record<CapabilityRef["relation"], string> = billingCapabilityRefMeta.fields.relation.labels;

function Usage({ refs }: { refs: CapabilityRef[] }) {
  if (refs.length === 0) return <span className="text-muted-foreground">还没有用到</span>;
  const byRelation = Map.groupBy(refs, (r) => r.relation);
  return (
    <div className="flex flex-col gap-1">
      {[...byRelation].map(([relation, items]) => (
        <div key={relation}>
          <span className="text-muted-foreground">{relationLabels[relation] ?? relation}：</span>
          {items.map((r, i) => (
            <span key={`${r.kind}-${r.id}`}>
              {i > 0 && "、"}
              <RefLink r={r} />
            </span>
          ))}
        </div>
      ))}
    </div>
  );
}

function Section({
  title,
  description,
  what,
  items,
  refs,
  warn,
}: {
  title: string;
  description: string;
  what: string;
  items: Item[];
  refs: Refs | undefined;
  warn?: (refs: CapabilityRef[]) => string | undefined;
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
                    {item.hint && (
                      <div className="text-xs text-muted-foreground" title="找开发时可以提这个名字">
                        {item.hint}
                      </div>
                    )}
                  </TableCell>
                  <TableCell className="max-w-72 whitespace-normal align-top">
                    {item.description || <span className="text-muted-foreground">—</span>}
                  </TableCell>
                  <TableCell className="whitespace-normal align-top">{refs ? <Usage refs={rs} /> : "…"}</TableCell>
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
                  <Usage refs={refs?.[name] ?? []} />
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

// developerNote 是写给开发的修改说明：运营不用看懂，复制后连同自己的需求发给开发。
const developerNote = `后台需要调整会员级别或资格条件，请在业务能力清单里修改：

文件：internal/app/capabilities_billing.go
写法：照文件里的注释和示例。会员级别改 SetLevels（从 1 连续编号，最多 3 级，Title 是显示的名称）；资格条件用 AddEligibilityRule，
Name 是代码里用的名字（小写字母、数字、下划线），Title 是后台显示的名称，还要写判断函数。
改完重新发版，后台下拉里就会出现，「系统 › 业务能力」页能看到。
完整说明：internal/modules/billing/docs/billing.md 的“业务模块怎么接入”。

需要的调整：`;

function CopyForDeveloper() {
  return (
    <Button
      variant="outline"
      onClick={() =>
        copyText(developerNote).then(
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

// levelWarn 是会员级别可能漏配的地方：没有已发布的商品卖它时，用户只能通过试用、兑换码或发放得到。
const levelWarn = (rs: CapabilityRef[]) =>
  rs.some((r) => r.kind === "product" && r.relation === "sells" && r.status === "active")
    ? undefined
    : "没有已发布的商品卖这个级别，用户买不到。";

export function CapabilitiesPage() {
  const { data: d } = useQuery(billingDefinitionsQuery());
  const { data: caps } = useQuery(billingCapabilitiesQuery());
  if (!d) return <BillingPageHeader page="capabilities" />;
  return (
    <div className="flex flex-col gap-4">
      <BillingPageHeader page="capabilities">
        <CopyForDeveloper />
      </BillingPageHeader>
      <Section
        title="会员级别"
        description="从低到高排列，同一时间用户只有一个级别。商品、免费试用、兑换码按级别给会员，优惠可以限定最低级别（会员专享价）。"
        what="会员级别"
        items={d.levels.map((l) => ({ name: String(l.level), title: l.title, description: `第 ${l.level} 级` }))}
        refs={caps?.levels}
        warn={levelWarn}
      />
      <Section
        title="条件"
        description="判断用户能不能领免费试用、用优惠的条件，由开发实现，在免费试用和优惠里勾选。"
        what="条件"
        items={d.eligibility_rules.map((r) => ({ ...r, hint: r.name }))}
        refs={caps?.eligibility_rules}
      />
    </div>
  );
}
