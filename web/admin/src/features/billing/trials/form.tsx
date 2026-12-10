import { useQueryClient } from "@tanstack/react-query";
import type { ReactElement } from "react";
import { z } from "zod";

import { billingTrialStatusMeta, billingTrialUpdateRequestMeta } from "@/api/meta.gen";
import { useAppForm } from "@/components/form";
import { FormDrawer, useFormOpen } from "@/components/overlay";
import { Button } from "@/components/ui/button";
import { toast } from "@/components/ui/toast";
import { enumOptions } from "@/lib/enum-options";

import { refreshTrial, type Trial, useSaveTrial } from "../queries";
import { ConditionsField, conditionsValue } from "../shared/conditions";
import { type DefinitionsView, missing, only, useDefinitions } from "../shared/definitions";
import { trialContentSource } from "../shared/products";
import { trialTips as tips } from "./help";

// tier_group 不提交（服务端由内容商品推出），只用来筛选能选的商品；它也是管理员的输入，所以放在表单值里，
// 只改了它也算有修改。提交时用请求体的 schema 解析，去掉这个字段。
const request = billingTrialUpdateRequestMeta.form;
const schema = request.extend({ tier_group: z.string().min(1, "请选择会员") });
const fields = billingTrialUpdateRequestMeta.fields;
type FormValue = z.input<typeof schema>;

function defaults(defs: DefinitionsView, trial?: Trial): FormValue {
  return {
    tier_group: trial?.tier_group ?? only(defs.tierGroupOptions),
    product_id: trial?.product_id ?? "",
    duration: trial?.duration ?? "P3D",
    conditions: conditionsValue(trial?.conditions),
    status: trial?.status ?? "inactive",
    version: trial?.version ?? 1,
  };
}

// TrialFormDrawer 新建或编辑免费试用。会员（档位组）编辑时不能改。
export function TrialFormDrawer({ trial, trigger }: { trial?: Trial; trigger?: ReactElement }) {
  const drawer = useFormOpen();
  const save = useSaveTrial();
  const queryClient = useQueryClient();
  const defs = useDefinitions();
  const form = useAppForm({
    defaultValues: defaults(defs, trial),
    validators: { onSubmit: schema },
    onSubmit: async ({ value }) => {
      await save.mutateAsync({ id: trial?.id, body: request.parse(value) });
      drawer.close();
      toast.add({ title: trial ? "免费试用已保存" : "免费试用已新建，确认配置后再启用" });
    },
  });
  return (
    <FormDrawer
      trigger={trigger ?? <Button>新建免费试用</Button>}
      title={trial ? "编辑免费试用" : "新建免费试用"}
      description="新的试用默认停用，确认配置后再启用。停用后用户不能再领，已领取的照常有效。"
      submitText="保存"
      form={form}
      open={drawer.open}
      onOpenChange={drawer.onOpenChange}
      loading={!defs.loaded}
      onOpen={() => form.reset(defaults(defs, trial))}
      onConflict={
        trial
          ? async () => {
              form.reset(defaults(defs, await refreshTrial(queryClient, trial.id)));
            }
          : undefined
      }
    >
      {defs.loaded && defs.tierGroupOptions.length === 0 ? (
        <p className="text-sm text-muted-foreground">{missing("会员级别")}</p>
      ) : (
        <form.AppField name="tier_group">
          {(f) => (
            <f.SelectField
              label="会员"
              tip={tips.group}
              options={defs.tierGroupOptions}
              disabled={trial !== undefined}
              onChange={() => form.setFieldValue("product_id", "")}
            />
          )}
        </form.AppField>
      )}
      <form.Subscribe selector={(state) => state.values.tier_group}>
        {(group) =>
          group ? (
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
          )
        }
      </form.Subscribe>
      <form.AppField name="duration">
        {(f) => <f.PeriodField label={fields.duration.title} tip={tips.duration} defaultUnit="D" placeholder="3" />}
      </form.AppField>
      <form.AppField name="status">
        {(f) => <f.SelectField label={fields.status.title} tip={tips.status} options={enumOptions(billingTrialStatusMeta)} />}
      </form.AppField>
      <form.AppField name="conditions">{() => <ConditionsField label="谁能领" tip={tips.rules} parts={["rules"]} />}</form.AppField>
    </FormDrawer>
  );
}
