import { useSuspenseQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { ArrowLeft } from "lucide-react";

import {
  billingGrantTypeMeta,
  billingListingStatusMeta,
  billingPriceSourceMeta,
  billingProductKindMeta,
  billingProductStatusMeta,
} from "@/api/meta.gen";
import { DateTimeCell, EnumCell, MoneyCell } from "@/components/data-table/cells";
import { DescriptionItem, DescriptionList } from "@/components/overlay";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { useCan } from "@/lib/session";

import { ListingFormDialog } from "./listing-form";
import { ProductFormDialog } from "./form";
import { billingProductQuery, type Grant } from "../queries";

function grantText(g: Grant) {
  if (g.type === "tier") return `${g.group} / ${g.level}`;
  if (g.type === "feature") return `${g.key}${g.duration ? ` / ${g.duration}` : " / 永久"}`;
  return `${g.key} / ${g.amount} / ${g.kind}${g.per ? ` / ${g.per}` : ""}${g.valid_for ? ` / ${g.valid_for}` : ""}`;
}

export function ProductDetailPage({ id }: { id: string }) {
  const { data: v } = useSuspenseQuery(billingProductQuery(id));
  const canWrite = useCan("billing_catalog:write");
  return (
    <div className="flex flex-col gap-4">
      <Link to="/billing/products" className="flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground">
        <ArrowLeft className="size-4" />
        商品
      </Link>
      <Card>
        <CardHeader>
          <div className="flex items-center justify-between gap-4">
            <div>
              <CardTitle>{v.title}</CardTitle>
              <CardDescription>{v.code}</CardDescription>
            </div>
            {canWrite && <ProductFormDialog product={v} trigger={<Button variant="outline">编辑商品</Button>} />}
          </div>
        </CardHeader>
        <CardContent>
          <DescriptionList>
            <DescriptionItem label="类型">
              <EnumCell value={v.kind} labels={billingProductKindMeta.labels} />
            </DescriptionItem>
            <DescriptionItem label="状态">
              <EnumCell value={v.status} labels={billingProductStatusMeta.labels} />
            </DescriptionItem>
            <DescriptionItem label="说明">{v.description || "—"}</DescriptionItem>
            <DescriptionItem label="计费周期">{v.period || "—"}</DescriptionItem>
            <DescriptionItem label="购买资格">
              {v.purchase_requires ? `${v.purchase_requires.group} ≥ ${v.purchase_requires.min_tier_level}` : "不限"}
            </DescriptionItem>
            <DescriptionItem label="免费试用">
              {v.trial ? `${v.trial.duration} / ${v.trial.rules?.join("、") || "无额外规则"}` : "无"}
            </DescriptionItem>
            <DescriptionItem label="更新时间">
              <DateTimeCell value={v.updated_at} />
            </DescriptionItem>
          </DescriptionList>
        </CardContent>
      </Card>
      <Card>
        <CardHeader>
          <CardTitle>权益声明</CardTitle>
        </CardHeader>
        <CardContent>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>类型</TableHead>
                <TableHead>配置</TableHead>
                <TableHead>退款策略</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {v.grants.map((g, index) => (
                <TableRow key={`${g.type}-${index}`}>
                  <TableCell>
                    <EnumCell value={g.type} labels={billingGrantTypeMeta.labels} />
                  </TableCell>
                  <TableCell>{grantText(g)}</TableCell>
                  <TableCell>{g.on_refund || "默认"}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </CardContent>
      </Card>
      <Card>
        <CardHeader>
          <div className="flex items-center justify-between">
            <CardTitle>上架项</CardTitle>
            {canWrite && <ListingFormDialog productId={id} />}
          </div>
        </CardHeader>
        <CardContent>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>渠道</TableHead>
                <TableHead>定价</TableHead>
                <TableHead>价格</TableHead>
                <TableHead>状态</TableHead>
                <TableHead>时间</TableHead>
                <TableHead />
              </TableRow>
            </TableHeader>
            <TableBody>
              {v.listings.map((l) => (
                <TableRow key={l.id}>
                  <TableCell>
                    {l.channel}
                    {l.channel_app ? ` / ${l.channel_app}` : ""}
                  </TableCell>
                  <TableCell>
                    <EnumCell value={l.price_source} labels={billingPriceSourceMeta.labels} />
                  </TableCell>
                  <TableCell>
                    {l.prices?.map((p) => (
                      <span key={p.currency}>
                        <MoneyCell cents={p.amount_cents} currency={p.currency} />
                      </span>
                    )) ?? "—"}
                  </TableCell>
                  <TableCell>
                    <EnumCell value={l.status} labels={billingListingStatusMeta.labels} />
                  </TableCell>
                  <TableCell>
                    <DateTimeCell value={l.starts_at} /> — <DateTimeCell value={l.ends_at} />
                  </TableCell>
                  <TableCell className="text-right">{canWrite && <ListingFormDialog productId={id} listing={l} />}</TableCell>
                </TableRow>
              ))}
              {v.listings.length === 0 && (
                <TableRow>
                  <TableCell colSpan={6} className="text-muted-foreground">
                    还没有上架项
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
