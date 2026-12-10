import { useQuery } from "@tanstack/react-query";

import { billingTrialStatusMeta } from "@/api/meta.gen";
import { DataTable, type DataTableColumn } from "@/components/data-table";
import { DateTimeCell, EnumCell } from "@/components/data-table/cells";
import { Button } from "@/components/ui/button";
import { formatPeriod } from "@/lib/period";
import { useCan } from "@/lib/session";

import { billingTrialsQuery, type Trial } from "../queries";
import { conditionsText } from "../shared/conditions";
import { type DefinitionsView, useDefinitions } from "../shared/definitions";
import { BillingPageHeader } from "../shared/guides";
import { ProductName } from "../shared/products";
import { TrialFormDrawer } from "./form";

// 内容商品的名称和状态随列表一起返回，不再按 ID 另查：试用不能删除，历史试用多了也只是一次请求。
const columns = (defs: DefinitionsView, canWrite: boolean): DataTableColumn<Trial>[] => [
  { header: "会员", cell: ({ row }) => defs.tierText(row.original.tier_group, row.original.level) },
  {
    header: "试用内容",
    cell: ({ row }) => (
      <span>
        <ProductName id={row.original.product_id} title={() => row.original.product_title} />
        {row.original.product_status === "archived" && <span className="ml-1 text-muted-foreground">（已停售）</span>}
      </span>
    ),
  },
  { header: "试用时长", cell: ({ row }) => formatPeriod(row.original.duration) },
  { header: "谁能领", cell: ({ row }) => conditionsText(row.original.conditions, defs, "没领过、级别低于试用的用户") },
  { header: "领取人数", cell: ({ row }) => row.original.claimed_count },
  {
    header: "状态",
    cell: ({ row }) => (
      <EnumCell
        value={row.original.status}
        labels={billingTrialStatusMeta.labels}
        variants={{ active: "default", inactive: "secondary" }}
      />
    ),
  },
  { header: "更新时间", cell: ({ row }) => <DateTimeCell value={row.original.updated_at} /> },
  {
    id: "actions",
    header: "",
    cell: ({ row }) =>
      canWrite && (
        <TrialFormDrawer
          trial={row.original}
          trigger={
            <Button variant="outline" size="sm">
              编辑
            </Button>
          }
        />
      ),
  },
];

export function TrialListPage() {
  const { data, isLoading } = useQuery(billingTrialsQuery());
  const defs = useDefinitions();
  const canWrite = useCan("billing_catalog:write");
  return (
    <div className="flex flex-col gap-4">
      <BillingPageHeader page="trials">{canWrite && <TrialFormDrawer />}</BillingPageHeader>
      <DataTable columns={columns(defs, canWrite)} data={data?.items} loading={isLoading} getRowId={(v) => v.id} empty="还没有免费试用" />
    </div>
  );
}
