import type { components } from "@/api/schema";
import { billingEntitlementTypeMeta, billingQuotaBucketKindMeta } from "@/api/meta.gen";
import { DateTimeCell, EnumCell } from "@/components/data-table/cells";
import { TitleWithTip } from "@/components/info-tip";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";

import { allowanceEnded, allowanceText, SourceLink } from "./display";

type Segment = components["schemas"]["BillingSegment"];
type Allowance = components["schemas"]["BillingAllowance"];
type Bucket = components["schemas"]["BillingBucket"];

const grantTips = {
  segments: "用户因为这笔购买或授予得到的档位和功能，以及各自的有效时间。同一档位组里同时有多段时，按级别最高的生效。",
  card: "这一段是升级补差价得到的，跟随原来那张月卡：原月卡被退款收回或往前挪时，这一段跟着一起变。",
  allowances: "按周期发放的额度：每到一个周期发一笔，周期结束时没用完的清零。",
  buckets: "每一笔实际发到用户账上的额度，用户使用时先扣快到期的。",
};

function segmentText(s: Segment): string {
  return s.type === "tier" ? `档位组 ${s.name}，第 ${s.level} 级` : `功能 ${s.name}`;
}

// SegmentsCard 列出档位和功能的有效时段。showSource 用于用户页这种来源混在一起的地方。
export function SegmentsCard({ segments, showSource = false }: { segments: Segment[]; showSource?: boolean }) {
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <TitleWithTip tip={grantTips.segments}>档位与功能</TitleWithTip>
        </CardTitle>
      </CardHeader>
      <CardContent>
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>类型</TableHead>
              <TableHead>内容</TableHead>
              <TableHead>开始</TableHead>
              <TableHead>结束</TableHead>
              {showSource && <TableHead>来源</TableHead>}
            </TableRow>
          </TableHeader>
          <TableBody>
            {segments.map((s) => (
              <TableRow key={s.id}>
                <TableCell>
                  <EnumCell value={s.type} labels={billingEntitlementTypeMeta.labels} />
                </TableCell>
                <TableCell>
                  {s.card_id ? <TitleWithTip tip={grantTips.card}>{`${segmentText(s)}（升级）`}</TitleWithTip> : segmentText(s)}
                </TableCell>
                <TableCell>
                  <DateTimeCell value={s.starts_at} />
                </TableCell>
                <TableCell>
                  <DateTimeCell value={s.ends_at} />
                </TableCell>
                {showSource && (
                  <TableCell>
                    <SourceLink type={s.source_type} id={s.source_id} />
                  </TableCell>
                )}
              </TableRow>
            ))}
            {segments.length === 0 && (
              <TableRow>
                <TableCell colSpan={showSource ? 5 : 4} className="text-muted-foreground">
                  没有档位或功能
                </TableCell>
              </TableRow>
            )}
          </TableBody>
        </Table>
      </CardContent>
    </Card>
  );
}

// QuotaCard 列出一次购买的额度：按周期发放的计划，以及实际发出的每一笔额度。
export function QuotaCard({ allowances, buckets }: { allowances: Allowance[]; buckets: Bucket[] }) {
  return (
    <Card>
      <CardHeader>
        <CardTitle>额度</CardTitle>
        <CardDescription>这次购买发了哪些额度、还剩多少。</CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        {allowances.length > 0 && (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>
                  <TitleWithTip tip={grantTips.allowances}>按周期发放</TitleWithTip>
                </TableHead>
                <TableHead>发放规则</TableHead>
                <TableHead>下次发放</TableHead>
                <TableHead>停止发放</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {allowances.map((a) => (
                <TableRow key={a.id}>
                  <TableCell>{a.card_id ? <TitleWithTip tip={grantTips.card}>{`${a.key}（升级补差）`}</TitleWithTip> : a.key}</TableCell>
                  <TableCell>{allowanceText(a)}</TableCell>
                  <TableCell>{allowanceEnded(a) ? "已停止" : <DateTimeCell value={a.next_at} />}</TableCell>
                  <TableCell>{a.ends_at ? <DateTimeCell value={a.ends_at} /> : "一直发放"}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>
                <TitleWithTip tip={grantTips.buckets}>额度</TitleWithTip>
              </TableHead>
              <TableHead>种类</TableHead>
              <TableHead>发放 / 剩余</TableHead>
              <TableHead>生效</TableHead>
              <TableHead>到期</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {buckets.map((b) => (
              <TableRow key={b.id}>
                <TableCell>{b.key}</TableCell>
                <TableCell>
                  <EnumCell value={b.kind} labels={billingQuotaBucketKindMeta.labels} />
                </TableCell>
                <TableCell className="whitespace-nowrap">
                  {b.granted} / {b.remaining}
                  {b.revoked_at ? <span className="text-muted-foreground">（已作废）</span> : null}
                  {b.frozen_at && !b.revoked_at ? <span className="text-muted-foreground">（已冻结）</span> : null}
                </TableCell>
                <TableCell>
                  <DateTimeCell value={b.starts_at} />
                </TableCell>
                <TableCell>{b.expires_at ? <DateTimeCell value={b.expires_at} /> : "永不过期"}</TableCell>
              </TableRow>
            ))}
            {buckets.length === 0 && (
              <TableRow>
                <TableCell colSpan={5} className="text-muted-foreground">
                  没有发放额度
                </TableCell>
              </TableRow>
            )}
          </TableBody>
        </Table>
      </CardContent>
    </Card>
  );
}
