import type { components } from "@/api/schema";
import { DateTimeCell } from "@/components/data-table/cells";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";

type ReclaimLog = components["schemas"]["BillingReclaimLog"];

const kindLabels: Record<string, string> = {
  segment_ended: "时段截断",
  segment_deleted: "时段删除",
  segment_moved: "时段前移",
  allowance_ended: "计划结束",
  allowance_deleted: "计划删除",
  bucket_reduced: "额度剩余扣减",
  bucket_revoked: "额度剩余作废",
  bucket_restored: "额度剩余恢复",
  allowance_restored: "计划恢复",
  segment_restored: "时段恢复",
};

export function ReclaimLogs({ logs, title = "收回记录" }: { logs: ReclaimLog[]; title?: string }) {
  return (
    <Card>
      <CardHeader>
        <CardTitle>{title}</CardTitle>
      </CardHeader>
      <CardContent className="space-y-4">
        {logs.map((log) => (
          <div key={log.id} className="space-y-2">
            <div className="text-sm text-muted-foreground">
              {log.cause_type} / {log.cause_id} · <DateTimeCell value={log.created_at} />
            </div>
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>变化</TableHead>
                  <TableHead>对象</TableHead>
                  <TableHead>开始</TableHead>
                  <TableHead>原结束</TableHead>
                  <TableHead>新结束</TableHead>
                  <TableHead>原剩余</TableHead>
                  <TableHead>变更后</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {log.items.map((item) => (
                  <TableRow key={`${item.id}-${item.replacement_id ?? ""}-${item.kind}`}>
                    <TableCell>{kindLabels[item.kind] ?? item.kind}</TableCell>
                    <TableCell className="font-mono text-xs">
                      {item.name || item.id}
                      {item.replacement_id ? ` → ${item.replacement_id}` : ""}
                    </TableCell>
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
        {logs.length === 0 && <div className="text-sm text-muted-foreground">没有收回记录</div>}
      </CardContent>
    </Card>
  );
}
