import { useQuery, useSuspenseQuery } from "@tanstack/react-query";
import { ArrowLeft } from "lucide-react";
import { useState } from "react";

import { GuardedLink } from "@/components/guarded-link";
import { DataTable, type DataTableColumn } from "@/components/data-table";
import { DateTimeCell } from "@/components/data-table/cells";
import { DescriptionItem, DescriptionList } from "@/components/overlay";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { useCan } from "@/lib/session";

import { billingCapabilitiesQuery, billingDefinitionsQuery, billingMeterQuery, billingMetersQuery, type Capabilities } from "../queries";
import { type DefinitionsView, missing, useDefinitions } from "../shared/definitions";
import { BillingPageHeader } from "../shared/guides";
import { RateFormDrawer } from "./form";

type Meter = { name: string; title: string; unit: string; quota: string; tier_group?: string };
type Rate = { tier_level?: number; credits: number; per_units: number };

// rateText 是"每 1000 token 扣 3 积分"这样的价格说法，专属价格前面带级别名称。
function rateText(r: Rate, m: Meter, defs: DefinitionsView) {
  const who = r.tier_level !== undefined && m.tier_group ? `${defs.levelTitle(m.tier_group, r.tier_level)}：` : "";
  return `${who}每 ${r.per_units} ${m.unit} 扣 ${r.credits} ${defs.quotaTitle(m.quota)}`;
}

// sellers 是在售（已发布）商品里发放这种额度的；没有时用户买不到这种额度，用量只会记成欠额。
function sellers(caps: Capabilities | undefined, quota: string) {
  return (caps?.quotas[quota] ?? []).filter((r) => r.kind === "product" && r.relation === "grant" && r.status === "active");
}

// warnings 是计量项配置上会让用量扣不成的地方，列表和详情都显示。
function warnings(m: Meter, rates: readonly Rate[], caps: Capabilities | undefined, defs: DefinitionsView): string[] {
  const out: string[] = [];
  if (!rates.some((r) => r.tier_level === undefined)) out.push("还没有通用价格：没有专属价格的用户使用时暂不扣减，添加价格后自动补扣。");
  if (caps && sellers(caps, m.quota).length === 0) out.push(`没有已发布的商品发放${defs.quotaTitle(m.quota)}，用户用了只会记成欠额。`);
  return out;
}

export function MeterListPage() {
  const { data: meters, isLoading } = useQuery(billingMetersQuery());
  const { data: definitions } = useQuery(billingDefinitionsQuery());
  const canSeeProducts = useCan("billing_catalog:read");
  const { data: caps } = useQuery({ ...billingCapabilitiesQuery(), enabled: canSeeProducts });
  const defs = useDefinitions();
  const rows = (definitions?.meters ?? []).map((m) => ({
    meter: m,
    rates: meters?.items.find((v) => v.code === m.name)?.current_rates ?? [],
  }));
  type Row = (typeof rows)[number];
  const columns: DataTableColumn<Row>[] = [
    {
      header: "计量项",
      cell: ({ row: { original: r } }) => (
        <GuardedLink to="/billing/meters/$code" params={{ code: r.meter.name }} className="font-medium hover:underline">
          {r.meter.title}
        </GuardedLink>
      ),
    },
    { header: "扣哪种额度", cell: ({ row }) => defs.quotaTitle(row.original.meter.quota) },
    {
      header: "按会员级别定价",
      cell: ({ row }) => (row.original.meter.tier_group ? defs.tierGroupTitle(row.original.meter.tier_group) : "不区分"),
    },
    {
      header: "现在的价格",
      cell: ({ row: { original: r } }) =>
        r.rates.length === 0 ? (
          <span className="text-muted-foreground">还没有价格</span>
        ) : (
          <div className="flex flex-col">
            {r.rates.map((rate) => (
              <span key={`${rate.tier_level ?? 0}`}>{rateText(rate, r.meter, defs)}</span>
            ))}
          </div>
        ),
    },
    {
      header: "提醒",
      cell: ({ row: { original: r } }) => (
        <div className="flex max-w-72 flex-col whitespace-normal text-amber-700">
          {warnings(r.meter, r.rates, caps, defs).map((w) => (
            <span key={w}>{w}</span>
          ))}
        </div>
      ),
    },
  ];
  return (
    <div className="flex flex-col gap-4">
      <BillingPageHeader page="meters" />
      <DataTable
        columns={columns}
        data={meters && definitions ? rows : undefined}
        loading={isLoading || !definitions}
        getRowId={(v) => v.meter.name}
        empty={missing("计量项")}
      />
    </div>
  );
}

export function MeterDetailPage({ code }: { code: string }) {
  const { data: v } = useSuspenseQuery(billingMeterQuery(code));
  const defs = useDefinitions();
  const canWrite = useCan("billing_meter:write");
  const canSeeProducts = useCan("billing_catalog:read");
  const { data: caps } = useQuery({ ...billingCapabilitiesQuery(), enabled: canSeeProducts });
  const meter = defs.meter(code);
  const [now] = useState(() => Date.now());
  const current = v.rates.filter((r) => new Date(r.effective_from).getTime() <= now);
  return (
    <div className="flex flex-col gap-4">
      <GuardedLink to="/billing/meters" className="flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground">
        <ArrowLeft className="size-4" />
        用量计费
      </GuardedLink>
      <Card>
        <CardHeader>
          <CardTitle>{defs.meterTitle(code)}</CardTitle>
          {meter?.description && <CardDescription>{meter.description}</CardDescription>}
        </CardHeader>
        <CardContent className="flex flex-col gap-4">
          {meter ? (
            <DescriptionList>
              <DescriptionItem label="单位">{meter.unit}</DescriptionItem>
              <DescriptionItem label="扣哪种额度">{defs.quotaTitle(meter.quota)}</DescriptionItem>
              <DescriptionItem label="按会员级别定价">
                {meter.tier_group ? defs.tierGroupTitle(meter.tier_group) : "不区分"}
              </DescriptionItem>
              {caps && (
                <DescriptionItem label={`哪些商品发${defs.quotaTitle(meter.quota)}`}>
                  {sellers(caps, meter.quota).length === 0
                    ? "没有已发布的商品"
                    : sellers(caps, meter.quota).map((r, i) => (
                        <span key={r.id}>
                          {i > 0 && "、"}
                          <GuardedLink to="/billing/products/$id" params={{ id: r.id }} className="hover:underline">
                            {r.title}
                          </GuardedLink>
                        </span>
                      ))}
                </DescriptionItem>
              )}
            </DescriptionList>
          ) : (
            <p className="text-sm text-muted-foreground">开发已经停用了这个计量项，不能再调价；下面是以前的价格。</p>
          )}
          {meter &&
            warnings(meter, current, caps, defs).map((w) => (
              <p key={w} className="rounded-md border border-amber-300 bg-amber-50 p-3 text-sm text-amber-900">
                {w}
              </p>
            ))}
          <p className="text-sm text-muted-foreground">
            扣哪种额度、是否按会员级别定价由开发设定，需要调整可以在「系统 › 业务能力」复制说明发给开发。
          </p>
        </CardContent>
      </Card>
      <Card>
        <CardHeader>
          <div className="flex items-center justify-between">
            <div>
              <CardTitle>价格</CardTitle>
              <CardDescription>按生效时间倒序；价格只追加，不修改。</CardDescription>
            </div>
            {canWrite && meter && <RateFormDrawer code={code} />}
          </div>
        </CardHeader>
        <CardContent>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>价格</TableHead>
                <TableHead>生效时间</TableHead>
                <TableHead>添加时间</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {v.rates.map((r) => (
                <TableRow key={r.id}>
                  <TableCell>{meter ? rateText(r, meter, defs) : `每 ${r.per_units} 扣 ${r.credits}`}</TableCell>
                  <TableCell>
                    <DateTimeCell value={r.effective_from} />
                  </TableCell>
                  <TableCell>
                    <DateTimeCell value={r.created_at} />
                  </TableCell>
                </TableRow>
              ))}
              {v.rates.length === 0 && (
                <TableRow>
                  <TableCell colSpan={3} className="text-muted-foreground">
                    还没有价格；没有价格时发生的使用会在添加价格后自动补扣。
                  </TableCell>
                </TableRow>
              )}
            </TableBody>
          </Table>
        </CardContent>
      </Card>
    </div>
  );
}
