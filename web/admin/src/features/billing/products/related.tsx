import { useQuery } from "@tanstack/react-query";

import { GuardedLink } from "@/components/guarded-link";
import { billingPromotionStatusMeta } from "@/api/meta.gen";
import { EnumCell } from "@/components/data-table/cells";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { useCan } from "@/lib/session";

import { PromotionFormDrawer } from "../promotions/form";
import { billingPromotionsQuery } from "../queries";

// 商品详情页下方的相关配置：适用这个会员卡的优惠（只有会员卡有，显示最新的几条，可以直接从这里新建，商品自动带上）
// 和这个商品的订单。
// 没有对应权限的员工看不到。

export function ProductPromotionsCard({ productId }: { productId: string }) {
  const canRead = useCan("billing_promotion:read");
  const canWrite = useCan("billing_promotion:write");
  const { data } = useQuery({ ...billingPromotionsQuery({ product_id: productId }), enabled: canRead });
  if (!canRead) return null;
  return (
    <Card>
      <CardHeader>
        <div className="flex items-center justify-between">
          <div>
            <CardTitle>优惠</CardTitle>
            <CardDescription>用户买这个商品时可以用的优惠。</CardDescription>
          </div>
          {canWrite && <PromotionFormDrawer productId={productId} trigger={<Button variant="outline">给这个商品新建优惠</Button>} />}
        </div>
      </CardHeader>
      <CardContent>
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>名称</TableHead>
              <TableHead>优惠码</TableHead>
              <TableHead>已用 / 名额</TableHead>
              <TableHead>状态</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {data?.items.map((p) => (
              <TableRow key={p.id}>
                <TableCell>
                  <GuardedLink to="/billing/promotions/$id" params={{ id: p.id }} className="hover:underline">
                    {p.name}
                  </GuardedLink>
                </TableCell>
                <TableCell>{p.code || "自动适用"}</TableCell>
                <TableCell>{`${p.used} / ${p.total_limit || "不限"}`}</TableCell>
                <TableCell>
                  <EnumCell value={p.status} labels={billingPromotionStatusMeta.labels} />
                </TableCell>
              </TableRow>
            ))}
            {data?.items.length === 0 && (
              <TableRow>
                <TableCell colSpan={4} className="text-muted-foreground">
                  还没有适用这个商品的优惠。
                </TableCell>
              </TableRow>
            )}
          </TableBody>
        </Table>
        {data && data.total > data.items.length && (
          <GuardedLink to="/billing/promotions" search={{ product_id: productId }} className="mt-2 block text-sm hover:underline">
            查看全部 {data.total} 个优惠
          </GuardedLink>
        )}
      </CardContent>
    </Card>
  );
}

// ProductOrdersLink 跳到只看这个商品的订单列表。
export function ProductOrdersLink({ productId }: { productId: string }) {
  if (!useCan("billing_order:read")) return null;
  return (
    <GuardedLink to="/billing/orders" search={{ product_id: productId }} className="text-sm hover:underline">
      查看这个商品的订单
    </GuardedLink>
  );
}
