import { useQuery } from "@tanstack/react-query";
import { CircleAlert } from "lucide-react";

import { DateTimeCell } from "@/components/data-table/cells";
import { TitleWithTip } from "@/components/info-tip";
import { DescriptionItem, DescriptionList } from "@/components/overlay";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Card, CardContent } from "@/components/ui/card";
import { formatPeriod } from "@/lib/period";
import { useCan } from "@/lib/session";

import { billingTrialQuery } from "../queries";
import { conditionsText } from "../shared/conditions";
import { useDefinitions } from "../shared/definitions";
import { BillingPageHeader } from "../shared/guides";
import { TrialFormDrawer } from "./form";
import { trialTips as tips } from "./help";

// TrialPage 是免费试用的设置页：全项目一份，显示现在的设置和领取人数，有权限时可以编辑。
export function TrialPage() {
  const { data: trial } = useQuery(billingTrialQuery());
  const defs = useDefinitions();
  const canWrite = useCan("billing_catalog:write");
  return (
    <div className="flex flex-col gap-4">
      <BillingPageHeader page="trials">{canWrite && trial && <TrialFormDrawer trial={trial} />}</BillingPageHeader>
      {trial && !trial.enabled && (
        <Alert>
          <CircleAlert />
          <AlertDescription>
            {trial.version === 0
              ? "还没有设置免费试用，用户看不到试用入口。点“编辑设置”选好级别和时长并启用。"
              : "免费试用已停用，用户领不到；已经领到的照常有效。"}
          </AlertDescription>
        </Alert>
      )}
      {trial && (
        <Card>
          <CardContent>
            <DescriptionList>
              <DescriptionItem label={<TitleWithTip tip={tips.enabled}>状态</TitleWithTip>}>
                {trial.enabled ? "启用" : "停用"}
              </DescriptionItem>
              <DescriptionItem label={<TitleWithTip tip={tips.level}>会员级别</TitleWithTip>}>
                {trial.level > 0 ? defs.levelTitle(trial.level) : "未设置"}
              </DescriptionItem>
              <DescriptionItem label={<TitleWithTip tip={tips.duration}>试用时长</TitleWithTip>}>
                {formatPeriod(trial.duration) || "未设置"}
              </DescriptionItem>
              <DescriptionItem label={<TitleWithTip tip={tips.rules}>谁能领</TitleWithTip>}>
                {conditionsText(trial.conditions, defs, "没有会员、没有订阅、没领过的用户")}
              </DescriptionItem>
              <DescriptionItem label={<TitleWithTip tip={tips.claimed}>领取人数</TitleWithTip>}>{trial.claimed_count}</DescriptionItem>
              <DescriptionItem label="更新时间">
                <DateTimeCell value={trial.updated_at} />
              </DescriptionItem>
            </DescriptionList>
          </CardContent>
        </Card>
      )}
    </div>
  );
}
