import { useQuery, useSuspenseQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { ArrowLeft } from "lucide-react";

import { DataTable, type DataTableColumn } from "@/components/data-table";
import { DateTimeCell } from "@/components/data-table/cells";
import { DescriptionItem, DescriptionList } from "@/components/overlay";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { useCan } from "@/lib/session";

import { MeterFormDialog, RateFormDialog } from "./form";
import { billingMeterQuery, billingMetersQuery, type Meter } from "../queries";

const columns: DataTableColumn<Meter>[] = [
  {
    header: "编码",
    cell: ({ row }) => (
      <Link to="/billing/meters/$code" params={{ code: row.original.code }} className="font-medium hover:underline">
        {row.original.code}
      </Link>
    ),
  },
  { header: "名称", cell: ({ row }) => row.original.name },
  { header: "单位", cell: ({ row }) => row.original.unit },
  { header: "额度 Key", cell: ({ row }) => row.original.quota_key },
  { header: "档位组", cell: ({ row }) => row.original.tier_group || "—" },
  { header: "更新时间", cell: ({ row }) => <DateTimeCell value={row.original.updated_at} /> },
];

export function MeterListPage() {
  const { data, isLoading } = useQuery(billingMetersQuery());
  const canWrite = useCan("billing_meter:write");
  return (
    <div className="flex flex-col gap-4">
      <div className="flex items-center justify-between">
        <h1 className="text-lg font-medium">计量项</h1>
        {canWrite && <MeterFormDialog />}
      </div>
      <DataTable columns={columns} data={data?.items} loading={isLoading} getRowId={(v) => v.code} empty="还没有计量项" />
    </div>
  );
}

export function MeterDetailPage({ code }: { code: string }) {
  const { data: v } = useSuspenseQuery(billingMeterQuery(code));
  const canWrite = useCan("billing_meter:write");
  return (
    <div className="flex flex-col gap-4">
      <Link to="/billing/meters" className="flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground">
        <ArrowLeft className="size-4" />
        计量项
      </Link>
      <Card>
        <CardHeader>
          <div className="flex items-center justify-between">
            <div>
              <CardTitle>{v.name}</CardTitle>
              <CardDescription>{v.code}</CardDescription>
            </div>
            {canWrite && <MeterFormDialog meter={v} />}
          </div>
        </CardHeader>
        <CardContent>
          <DescriptionList>
            <DescriptionItem label="单位">{v.unit}</DescriptionItem>
            <DescriptionItem label="额度 Key">{v.quota_key}</DescriptionItem>
            <DescriptionItem label="档位组">{v.tier_group || "—"}</DescriptionItem>
            <DescriptionItem label="更新时间">
              <DateTimeCell value={v.updated_at} />
            </DescriptionItem>
          </DescriptionList>
        </CardContent>
      </Card>
      <Card>
        <CardHeader>
          <div className="flex items-center justify-between">
            <div>
              <CardTitle>费率版本</CardTitle>
              <CardDescription>按生效时间倒序；费率只追加，不修改。</CardDescription>
            </div>
            {canWrite && <RateFormDialog code={code} />}
          </div>
        </CardHeader>
        <CardContent>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>档位级别</TableHead>
                <TableHead>扣减额度</TableHead>
                <TableHead>计价单位数</TableHead>
                <TableHead>生效时间</TableHead>
                <TableHead>创建时间</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {v.rates.map((r) => (
                <TableRow key={r.id}>
                  <TableCell>{r.tier_level ?? "通用"}</TableCell>
                  <TableCell>{r.credits}</TableCell>
                  <TableCell>{r.per_units}</TableCell>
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
                  <TableCell colSpan={5} className="text-muted-foreground">
                    还没有费率；未配置时用量的计价会等待配置。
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
