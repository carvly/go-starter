import { useQuery, useSuspenseQuery } from "@tanstack/react-query";
import { ArrowLeft, CircleAlert } from "lucide-react";

import { GuardedLink } from "@/components/guarded-link";
import { billingGrantTypeMeta, billingListingStatusMeta, billingProductKindMeta, billingProductStatusMeta } from "@/api/meta.gen";
import { DateTimeCell, EnumCell, MoneyCell } from "@/components/data-table/cells";
import { TitleWithTip } from "@/components/info-tip";
import { DescriptionItem, DescriptionList } from "@/components/overlay";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { formatPeriod } from "@/lib/period";
import { useCan } from "@/lib/session";

import { billingChannelsQuery, billingProductQuery, billingTrialsQuery } from "../queries";
import { ProductFormDrawer } from "./form";
import { conditionsText } from "../shared/conditions";
import { useDefinitions } from "../shared/definitions";
import { grantText, isTrialOnly, listingAvailability, listingTips, productTips, refundText, timed } from "./help";
import { ListingFormDrawer } from "./listing-form";
import { ProductOrdersLink, ProductPromotionsCard, ProductRedeemCard } from "./related";

export function ProductDetailPage({ id }: { id: string }) {
  const { data: v } = useSuspenseQuery(billingProductQuery(id));
  const { data: channels } = useQuery(billingChannelsQuery());
  const defs = useDefinitions();
  const canWrite = useCan("billing_catalog:write");
  const channelOf = (name: string) => channels?.items.find((c) => c.name === name);
  const availability = v.listings.map((l) => listingAvailability(l, channelOf(l.channel)));
  const onSale = availability.filter((a) => a.ok).length;
  const reasons = [...new Set(availability.flatMap((a) => (a.ok ? [] : [a.detail])))];
  const { data: trials } = useQuery(billingTrialsQuery());
  const usedBy = trials?.items.filter((t) => t.product_id === id) ?? [];
  const trialOnly = isTrialOnly(id, v.listings.length, trials?.items);
  return (
    <div className="flex flex-col gap-4">
      <GuardedLink to="/billing/products" className="flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground">
        <ArrowLeft className="size-4" />
        商品
      </GuardedLink>
      {v.status === "draft" && (
        <Alert>
          <CircleAlert />
          <AlertDescription>这个商品还是草稿，用户看不到。配置好后点“编辑商品”，把状态改为“已发布”。</AlertDescription>
        </Alert>
      )}
      {v.status !== "draft" && trialOnly && (
        <Alert>
          <CircleAlert />
          <AlertDescription>
            只用于试用：用户买不到这个商品，但可以在
            <GuardedLink to="/billing/trials" className="mx-0.5 underline underline-offset-4">
              免费试用
            </GuardedLink>
            里领取它的权益。
          </AlertDescription>
        </Alert>
      )}
      {v.status === "active" && channels && onSale === 0 && !trialOnly && (
        <Alert className="border-amber-300 bg-amber-50 text-amber-900">
          <CircleAlert />
          <AlertDescription className="text-amber-900">
            {v.listings.length === 0 ? (
              "用户现在还买不到这个商品：还没有上架项，请在下方添加。"
            ) : (
              <>
                用户现在还买不到这个商品，原因：
                <ul className="mt-1 list-disc pl-5">
                  {reasons.map((r) => (
                    <li key={r}>{r}</li>
                  ))}
                </ul>
              </>
            )}
          </AlertDescription>
        </Alert>
      )}
      <Card>
        <CardHeader>
          <div className="flex items-center justify-between gap-4">
            <div>
              <CardTitle>{v.title}</CardTitle>
              <CardDescription>编码 {v.code}</CardDescription>
            </div>
            {canWrite && <ProductFormDrawer product={v} trigger={<Button variant="outline">编辑商品</Button>} />}
          </div>
        </CardHeader>
        <CardContent>
          <DescriptionList>
            <DescriptionItem label={<TitleWithTip tip={productTips.kind}>类型</TitleWithTip>}>
              <EnumCell value={v.kind} labels={billingProductKindMeta.labels} />
            </DescriptionItem>
            <DescriptionItem label={<TitleWithTip tip={productTips.status}>状态</TitleWithTip>}>
              <EnumCell value={v.status} labels={billingProductStatusMeta.labels} />
            </DescriptionItem>
            <DescriptionItem label="说明">{v.description || "—"}</DescriptionItem>
            {timed(v.kind) && (
              <DescriptionItem label={<TitleWithTip tip={productTips.period}>计费周期</TitleWithTip>}>
                {formatPeriod(v.period) || "—"}
              </DescriptionItem>
            )}
            <DescriptionItem label={<TitleWithTip tip={productTips.purchaseRequires}>购买资格</TitleWithTip>}>
              {conditionsText(v.purchase_requires, defs)}
            </DescriptionItem>
            {timed(v.kind) && (
              <DescriptionItem label={<TitleWithTip tip={productTips.trialContent}>免费试用</TitleWithTip>}>
                {usedBy.length === 0 ? (
                  "没有免费试用用它"
                ) : (
                  <GuardedLink to="/billing/trials" className="underline underline-offset-4">
                    {usedBy.map((t) => `${formatPeriod(t.duration)}试用（${t.status === "active" ? "启用" : "停用"}）`).join("、")}
                  </GuardedLink>
                )}
              </DescriptionItem>
            )}
            <DescriptionItem label="更新时间">
              <DateTimeCell value={v.updated_at} />
            </DescriptionItem>
          </DescriptionList>
        </CardContent>
      </Card>
      <Card>
        <CardHeader>
          <CardTitle>
            <TitleWithTip tip={productTips.grants}>用户买了得到什么</TitleWithTip>
          </CardTitle>
        </CardHeader>
        <CardContent>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>类型</TableHead>
                <TableHead>内容</TableHead>
                <TableHead>
                  <TitleWithTip tip={productTips.onRefund}>退款后</TitleWithTip>
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {v.grants.map((g, index) => (
                <TableRow key={`${g.type}-${index}`}>
                  <TableCell>
                    <EnumCell value={g.type} labels={billingGrantTypeMeta.labels} />
                  </TableCell>
                  <TableCell>{grantText(g, defs)}</TableCell>
                  <TableCell>{refundText(g)}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </CardContent>
      </Card>
      <Card>
        <CardHeader>
          <div className="flex items-center justify-between">
            <div>
              <CardTitle>
                <TitleWithTip tip={listingTips.what}>上架项</TitleWithTip>
              </CardTitle>
              <CardDescription>在哪里卖、卖多少钱、给哪些用户看。</CardDescription>
            </div>
            {canWrite && <ListingFormDrawer productId={id} productKind={v.kind} />}
          </div>
        </CardHeader>
        <CardContent>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>渠道</TableHead>
                <TableHead>价格</TableHead>
                <TableHead>
                  <TitleWithTip tip={listingTips.audience}>给哪些用户看</TitleWithTip>
                </TableHead>
                <TableHead>
                  <TitleWithTip tip={listingTips.status}>状态</TitleWithTip>
                </TableHead>
                <TableHead>售卖时间</TableHead>
                <TableHead />
              </TableRow>
            </TableHeader>
            <TableBody>
              {v.listings.map((l) => {
                const ch = channelOf(l.channel);
                const state = listingAvailability(l, ch);
                return (
                  <TableRow key={l.id}>
                    <TableCell>{ch?.title ?? l.channel}</TableCell>
                    <TableCell>
                      {l.price_source === "channel" ? (
                        <span className="text-muted-foreground">在渠道后台设置</span>
                      ) : (
                        <div className="flex flex-col">
                          {l.prices?.map((p) => (
                            <MoneyCell key={p.currency} cents={p.amount_cents} currency={p.currency} />
                          ))}
                        </div>
                      )}
                    </TableCell>
                    <TableCell className="max-w-64 whitespace-normal">{conditionsText(l.audience, defs)}</TableCell>
                    <TableCell>
                      <div className="flex flex-col gap-1">
                        <EnumCell value={l.status} labels={billingListingStatusMeta.labels} />
                        <span
                          className={
                            state.ok
                              ? "text-xs whitespace-nowrap text-emerald-700"
                              : l.status === "active"
                                ? "text-xs whitespace-nowrap text-amber-700"
                                : "text-xs whitespace-nowrap text-muted-foreground"
                          }
                        >
                          {state.ok ? "用户可以购买" : state.short}
                        </span>
                      </div>
                    </TableCell>
                    <TableCell className="text-sm">
                      {l.starts_at || l.ends_at ? (
                        <>
                          {l.starts_at ? <DateTimeCell value={l.starts_at} /> : "立即"} 至{" "}
                          {l.ends_at ? <DateTimeCell value={l.ends_at} /> : "一直"}
                        </>
                      ) : (
                        "不限"
                      )}
                    </TableCell>
                    <TableCell className="text-right">
                      {canWrite && <ListingFormDrawer productId={id} productKind={v.kind} listing={l} />}
                    </TableCell>
                  </TableRow>
                );
              })}
              {v.listings.length === 0 && (
                <TableRow>
                  <TableCell colSpan={6} className="text-muted-foreground">
                    还没有上架项，用户买不到这个商品。
                  </TableCell>
                </TableRow>
              )}
            </TableBody>
          </Table>
        </CardContent>
      </Card>
      <ProductPromotionsCard productId={id} />
      <ProductRedeemCard productId={id} published={v.status === "active"} />
      <ProductOrdersLink productId={id} />
    </div>
  );
}
