import { useQueryClient } from "@tanstack/react-query";
import { type ReactElement, useState } from "react";
import type { z } from "zod";

import { billingTrialStatusMeta, billingTrialUpdateRequestMeta } from "@/api/meta.gen";
import { useAppForm } from "@/components/form";
import { FieldTitle } from "@/components/form/fields";
import { FormDialog, useDialog } from "@/components/overlay";
import { Button } from "@/components/ui/button";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { toast } from "@/components/ui/toast";
import { enumOptions } from "@/lib/enum-options";

import { billingTrialQuery, type Trial, useSaveTrial } from "../queries";
import { ConditionsField, conditionsValue } from "../shared/conditions";
import { missing, only, useDefinitions } from "../shared/definitions";
import { trialContentSource } from "../shared/products";
import { trialTips as tips } from "./help";

const schema = billingTrialUpdateRequestMeta.form;
const fields = billingTrialUpdateRequestMeta.fields;
type FormValue = z.input<typeof schema>;

function defaults(trial?: Trial): FormValue {
  return {
    product_id: trial?.product_id ?? "",
    duration: trial?.duration ?? "P3D",
    conditions: conditionsValue(trial?.conditions),
    status: trial?.status ?? "inactive",
    version: trial?.version ?? 1,
  };
}

// TrialFormDialog 新建或编辑免费试用。档位组不是提交的字段（由内容商品推出），只用来筛选能选的商品；编辑时不能改。
export function TrialFormDialog({ trial, trigger }: { trial?: Trial; trigger?: ReactElement }) {
  const dialog = useDialog();
  const save = useSaveTrial();
  const queryClient = useQueryClient();
  const defs = useDefinitions();
  const [group, setGroup] = useState(trial?.tier_group ?? "");
  const form = useAppForm({
    defaultValues: defaults(trial),
    validators: { onSubmit: schema },
    onSubmit: async ({ value }) => {
      await save.mutateAsync({ id: trial?.id, body: schema.parse(value) });
      dialog.close();
      toast.add({ title: trial ? "免费试用已保存" : "免费试用已新建，确认配置后再启用" });
    },
  });
  return (
    <FormDialog
      trigger={trigger ?? <Button>新建免费试用</Button>}
      title={trial ? "编辑免费试用" : "新建免费试用"}
      description="新的试用默认停用，确认配置后再启用。停用后用户不能再领，已领取的照常有效。"
      submitText="保存"
      form={form}
      open={dialog.open}
      onOpenChange={dialog.onOpenChange}
      onOpen={() => {
        form.reset(defaults(trial));
        setGroup(trial?.tier_group ?? only(defs.tierGroupOptions));
      }}
      onConflict={
        trial
          ? async () => {
              const latest = await queryClient.fetchQuery({ ...billingTrialQuery(trial.id), staleTime: 0 });
              form.reset(defaults(latest));
            }
          : undefined
      }
    >
      <div className="flex flex-col gap-2">
        <FieldTitle label="会员" tip={tips.group} htmlFor="trial-group" />
        {defs.loaded && defs.tierGroupOptions.length === 0 ? (
          <p className="text-sm text-muted-foreground">{missing("会员级别")}</p>
        ) : (
          <Select
            items={defs.tierGroupOptions}
            value={group || null}
            disabled={trial !== undefined}
            onValueChange={(v) => {
              setGroup(v ?? "");
              form.setFieldValue("product_id", "");
            }}
          >
            <SelectTrigger id="trial-group" className="w-full">
              <SelectValue placeholder="请选择" />
            </SelectTrigger>
            <SelectContent>
              {defs.tierGroupOptions.map((o) => (
                <SelectItem key={o.value} value={o.value}>
                  {o.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        )}
      </div>
      {group ? (
        <form.AppField name="product_id">
          {(f) => (
            <f.PickerField
              label="试用内容"
              tip={tips.product}
              useSource={trialContentSource(group)}
              empty="这种会员还没有已发布的订阅或月卡"
            />
          )}
        </form.AppField>
      ) : (
        <p className="text-sm text-muted-foreground">先选会员，再选试用内容。</p>
      )}
      <div className="grid gap-4 sm:grid-cols-2">
        <form.AppField name="duration">
          {(f) => <f.PeriodField label={fields.duration.title} tip={tips.duration} defaultUnit="D" placeholder="3" />}
        </form.AppField>
        <form.AppField name="status">
          {(f) => <f.SelectField label={fields.status.title} tip={tips.status} options={enumOptions(billingTrialStatusMeta)} />}
        </form.AppField>
      </div>
      <form.AppField name="conditions">{() => <ConditionsField label="谁能领" tip={tips.rules} parts={["rules"]} />}</form.AppField>
    </FormDialog>
  );
}
