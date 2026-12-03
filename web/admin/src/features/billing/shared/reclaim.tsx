import type { components } from "@/api/schema";
import { DateTimeCell } from "@/components/data-table/cells";
import { TitleWithTip } from "@/components/info-tip";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";

import { CauseLink } from "./display";

type ReclaimLog = components["schemas"]["BillingReclaimLog"];

const kindLabels: Record<string, string> = {
  segment_ended: "有效期提前结束",
  segment_deleted: "还没开始的时段取消",
  segment_moved: "后面的时段往前挪",
  allowance_ended: "停止按周期发放",
  allowance_deleted: "取消按周期发放",
  bucket_reduced: "剩余额度扣减",
  bucket_revoked: "剩余额度作废",
  bucket_restored: "剩余额度恢复",
  allowance_restored: "恢复按周期发放",
  segment_restored: "时段恢复",
};

const tip =
  "退款、收回授予、作废额度等操作实际改了什么：档位和功能的有效期怎么变，额度剩余多少。已经用掉的额度不追回；被收回的月卡后面还没开始的月卡会往前挪，不留空档。";

export function ReclaimLogs({ logs, title = "收回记录", empty = "没有收回记录" }: { logs: ReclaimLog[]; title?: string; empty?: string }) {
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <TitleWithTip tip={tip}>{title}</TitleWithTip>
        </CardTitle>
      </CardHeader>
      <CardContent className="space-y-4">
        {logs.map((log) => (
          <div key={log.id} className="space-y-2">
            <div className="text-sm text-muted-foreground">
              原因：
              <CauseLink type={log.cause_type} id={log.cause_id} /> · <DateTimeCell value={log.created_at} />
            </div>
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>变化</TableHead>
                  <TableHead>档位、功能或额度</TableHead>
                  <TableHead>开始</TableHead>
                  <TableHead>原来结束</TableHead>
                  <TableHead>现在结束</TableHead>
                  <TableHead>原来剩余</TableHead>
                  <TableHead>现在剩余</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {log.items.map((item) => (
                  <TableRow key={`${item.id}-${item.replacement_id ?? ""}-${item.kind}`}>
                    <TableCell className="whitespace-nowrap">{kindLabels[item.kind] ?? item.kind}</TableCell>
                    <TableCell>{item.name || "—"}</TableCell>
                    <TableCell>
                      <DateTimeCell value={item.starts_at} />
                    </TableCell>
                    <TableCell>
                      <DateTimeCell value={item.previous_ends_at} />
                    </TableCell>
                    <TableCell>
                      <DateTimeCell value={item.ends_at} />
                    </TableCell>
                    <TableCell>{item.previous_remaining ?? "—"}</TableCell>
                    <TableCell>{item.remaining ?? "—"}</TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
        ))}
        {logs.length === 0 && <div className="text-sm text-muted-foreground">{empty}</div>}
      </CardContent>
    </Card>
  );
}
